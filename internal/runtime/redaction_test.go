package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
)

func assertNoKey(t *testing.T, label string, value any, key string) {
	t.Helper()
	switch typed := value.(type) {
	case string:
		if strings.Contains(typed, key) {
			t.Fatalf("%s leaked %q: %s", label, key, typed)
		}
	case []byte:
		if strings.Contains(string(typed), key) {
			t.Fatalf("%s leaked %q: %s", label, key, string(typed))
		}
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", label, err)
		}
		if strings.Contains(string(raw), key) {
			t.Fatalf("%s leaked %q: %s", label, key, string(raw))
		}
	}
}

func TestPersistedHistoryRecordsAndCompactionRedactConfiguredSecrets(t *testing.T) {
	const key = "k7x"
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = key
	cfg.Providers["p"] = pcfg
	cfg.Agent.Compaction.ReserveTokens = 1
	cfg.Agent.Compaction.KeepRecentTokens = 1
	p := &scriptedProvider{}
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	leakPath := filepath.Join(h.workdir, key+".txt")
	if err := os.WriteFile(leakPath, []byte("tool output "+key), 0o600); err != nil {
		t.Fatal(err)
	}
	p.setQueue(
		toolReply("tc1", "read", `{"path":"`+key+`.txt"}`, llm.Usage{}),
		toolReply("tc2", "read", `{"path":"`+key+`-missing.txt"}`, llm.Usage{}),
		reply{text: "answer " + key, usage: llm.Usage{}},
	)
	detail := h.createSession(t, "local")

	sub, err := h.rt.SubscribeSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if _, err := h.rt.StartChat(detail.ID, "hello "+key); err != nil {
		t.Fatal(err)
	}
	var agentEvents []Event
	var recordEvents []SessionEvent
	for ev := range sub.Events() {
		evCopy := ev
		assertNoKey(t, "session event", evCopy, key)
		if ev.Type == "agent" && ev.Event != nil {
			agentEvents = append(agentEvents, *ev.Event)
		}
		if ev.Type == "record" {
			recordEvents = append(recordEvents, ev)
		}
		if ev.Type == "run" && ev.Run == nil {
			break
		}
	}
	if err := terminalErrorFromSession(h.rt, detail.ID); err != nil {
		t.Fatalf("chat failed: %v", err)
	}
	if len(agentEvents) == 0 || len(recordEvents) == 0 {
		t.Fatalf("expected agent and records events, got agent=%d records=%d", len(agentEvents), len(recordEvents))
	}
	for i, req := range p.requests {
		if i == 0 {
			continue
		}
		for _, msg := range req.Messages {
			assertNoKey(t, "provider request history", msg, key)
		}
	}
	detailAfter, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "GetSession", detailAfter, key)
	persisted, err := loadStoredSession(h.st, detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "loaded session", persisted, key)
	transcriptPath := h.sessionPath(detail.ID)
	transcript, err := os.ReadFile(transcriptPath)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "session JSONL", transcript, key)

	p.setHandler(func(ctx context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "summary " + key}}, nil
		}
		return respond(ctx, textReply("plain", llm.Usage{}), onDelta)
	})
	compaction, err := compactSession(h, detail.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "compaction result", compaction, key)
	assertNoKey(t, "compaction event", agent.Event{Type: agent.EventCompactionEnd, Compaction: &compaction}, key)
	detailCompacted, err := h.rt.GetSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "GetSession compaction", detailCompacted, key)
	transcript, err = os.ReadFile(transcriptPath)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "compaction JSONL", transcript, key)
}

func TestSubagentTitleRedactedInPersistedSessionAndList(t *testing.T) {
	const key = "k7x"
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = key
	cfg.Providers["p"] = pcfg
	p := &scriptedProvider{}
	p.setQueue(reply{text: "done", usage: llm.Usage{}})
	h := newSubagentHarness(t, cfg, map[string]*scriptedProvider{"p": p})
	parent, err := h.rt.CreateSession(context.Background(), "local")
	if err != nil {
		t.Fatal(err)
	}
	childID := scheduleSubagent(t, h, parent.ID, "summarize "+key, "child work")
	child, err := h.rt.GetSession(childID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "subagent GetSession", child, key)
	assertNoKey(t, "subagent ListSessions", h.rt.ListSessions(), key)
	persisted, err := loadStoredSession(h.st, childID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "subagent persisted session", persisted, key)
}

func TestRedactionCoversDefaultModelAndInactiveProviderSecrets(t *testing.T) {
	const sessionID = "0011223344556677"
	cfg := testConfig()
	cfg.Providers["p"] = store.ProviderConfig{Type: "openai", BaseURL: "http://p/v1", APIKey: "active-key"}
	cfg.Providers["q"] = store.ProviderConfig{Type: "openai", BaseURL: "http://q/v1", APIKey: "inactive-key"}
	cfg.Agent.DefaultModel = "local"
	p := &scriptedProvider{}
	q := &scriptedProvider{}
	deps := buildDependencies(t, "", "", map[string]*scriptedProvider{"p": p, "q": q})
	deps.writeConfig(t, cfg)
	now := time.Now().UTC()
	if err := deps.store.CreateSession(store.SessionMeta{ID: sessionID, Workdir: deps.workdir, Shell: "auto", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	h := startHarness(t, deps, map[string]*scriptedProvider{"p": p, "q": q})
	p.setQueue(textReply("active-key and inactive-key leaked", llm.Usage{}))
	res := h.chatRun(t, sessionID, "hello")
	if res.err != nil {
		t.Fatal(res.err)
	}
	assertNoKey(t, "default-model events", res.events, "active-key")
	assertNoKey(t, "default-model events", res.events, "inactive-key")
	detail, err := h.rt.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "default-model GetSession", detail, "active-key")
	assertNoKey(t, "default-model GetSession", detail, "inactive-key")
	persisted, err := loadStoredSession(h.st, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoKey(t, "default-model loaded", persisted, "active-key")
	assertNoKey(t, "default-model loaded", persisted, "inactive-key")
	if q.requestCount() != 0 {
		t.Fatalf("inactive provider must not be called, got %d requests", q.requestCount())
	}
	var lastModel string
	for _, rec := range detail.Records {
		if rec.Kind == "model" && rec.Model != nil {
			lastModel = rec.Model.Text
		}
	}
	if !strings.Contains(lastModel, "***") {
		t.Fatalf("redacted assistant content must use mask, got %q", lastModel)
	}
}
