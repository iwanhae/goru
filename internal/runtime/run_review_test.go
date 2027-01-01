package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/record"
)

func hasRecordKind(records []record.Record, kind record.Kind) bool {
	for _, rec := range records {
		if rec.Kind == kind {
			return true
		}
	}
	return false
}

func TestQueuedInputsAreVolatileAndLostOnRestart(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	started := make(chan struct{})
	var once sync.Once
	h.providers["p"].setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	})
	detail := h.createSession(t, "local")
	first, err := h.rt.StartChat(detail.ID, "committed first")
	if err != nil || first.State != InputStateRunning {
		t.Fatalf("first input = %+v err=%v", first, err)
	}
	awaitSignal(t, started)
	queuedChat, err := h.rt.StartChat(detail.ID, "queued chat")
	if err != nil || queuedChat.State != InputStateQueued {
		t.Fatalf("queued chat = %+v err=%v", queuedChat, err)
	}
	queuedCompact, err := h.rt.StartCompact(detail.ID, "queued compact")
	if err != nil || queuedCompact.State != InputStateQueued {
		t.Fatalf("queued compact = %+v err=%v", queuedCompact, err)
	}
	snap := mustSession(t, h, detail.ID)
	if len(snap.QueuedInputs) != 2 ||
		snap.QueuedInputs[0].ID != queuedChat.ID || snap.QueuedInputs[0].Kind != InputKindChat || snap.QueuedInputs[0].Text != "queued chat" ||
		snap.QueuedInputs[1].ID != queuedCompact.ID || snap.QueuedInputs[1].Kind != InputKindCompact || snap.QueuedInputs[1].Text != "queued compact" {
		t.Fatalf("unexpected queued inputs before crash: %+v", snap.QueuedInputs)
	}
	if users := userTexts(snap.Records); len(users) != 1 || users[0] != "committed first" {
		t.Fatalf("queued chat must not be appended before running: %v", users)
	}
	if hasSystemVariant(snap.Records, record.SystemCompactRequest) || hasSystemVariant(snap.Records, record.SystemInterrupted) {
		t.Fatalf("queued compact must not be appended before running: %s", recordRoles(snap.Records))
	}
	rawFile, err := os.ReadFile(h.sessionPath(detail.ID))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(rawFile), "\n"); lines != 2 {
		t.Fatalf("expected only meta and committed user records on disk, got %d lines", lines)
	}
	h.rt.Close()
	restarted := h.restart(t)
	t.Cleanup(restarted.rt.Close)
	after := mustSession(t, restarted, detail.ID)
	if after.Status != SessionStatusIdle || len(after.QueuedInputs) != 0 || after.ActiveRun != nil {
		t.Fatalf("queued inputs must be lost after restart: %+v", after)
	}
	if users := userTexts(after.Records); len(users) != 1 || users[0] != "committed first" {
		t.Fatalf("committed records must remain and queued chat must vanish: %v", users)
	}
	if hasSystemVariant(after.Records, record.SystemCompactRequest) || hasRecordKind(after.Records, record.KindCompaction) {
		t.Fatalf("queued compact must not survive restart: %s", recordRoles(after.Records))
	}
	if !hasSystemVariant(after.Records, record.SystemInterrupted) || after.Records[len(after.Records)-1].System.Message != "run interrupted by restart" {
		t.Fatalf("open committed run must recover as interrupted: %+v", after.Records)
	}
	raw, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	for _, lost := range []string{"queued chat", "queued compact"} {
		if strings.Contains(string(raw), lost) {
			t.Fatalf("lost volatile queued input %q survived restart: %s", lost, raw)
		}
	}
	if restarted.providers["p"].requestCount() != 1 {
		t.Fatalf("restart must not start queued work, requests=%d", restarted.providers["p"].requestCount())
	}
}

func TestCompactInstructionsRedactedBeforeProviderAndPersistence(t *testing.T) {
	const key = "k7x"
	cfg := testConfig()
	pcfg := cfg.Providers["p"]
	pcfg.APIKey = key
	cfg.Providers["p"] = pcfg
	h := newHarness(t, cfg, map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	gate := newReleaseGate(t)
	var once sync.Once
	var mu sync.Mutex
	var compactRequests []llm.ChatRequest
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			mu.Lock()
			compactRequests = append(compactRequests, req)
			mu.Unlock()
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "summary " + key}}, nil
		}
		if lastUserContent(req) == "first" {
			once.Do(func() { close(started) })
			gate.wait()
		}
		return respond(ctx, textReply("reply", llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	if accepted, err := h.rt.StartChat(detail.ID, "first"); err != nil || accepted.State != InputStateRunning {
		t.Fatalf("first chat = %+v err=%v", accepted, err)
	}
	awaitSignal(t, started)
	accepted, err := h.rt.StartCompact(detail.ID, "focus "+key)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.State != InputStateQueued || accepted.Kind != InputKindCompact || strings.Contains(accepted.Text, key) || !strings.Contains(accepted.Text, "***") {
		t.Fatalf("accepted compact must be queued and redacted: %+v", accepted)
	}
	snap := mustSession(t, h, detail.ID)
	if len(snap.QueuedInputs) != 1 || snap.QueuedInputs[0].Kind != InputKindCompact || strings.Contains(snap.QueuedInputs[0].Text, key) || !strings.Contains(snap.QueuedInputs[0].Text, "***") {
		t.Fatalf("queued compact UI must be redacted: %+v", snap.QueuedInputs)
	}
	gate.release()
	waitForCondition(t, "queued compact to finish", func() bool {
		d, err := h.rt.GetSession(detail.ID)
		if err != nil || d.Status != SessionStatusIdle || len(d.QueuedInputs) != 0 {
			return false
		}
		return len(d.Records) > 0 && d.Records[len(d.Records)-1].Kind == record.KindCompaction
	})
	after := mustSession(t, h, detail.ID)
	foundRequest := false
	foundCompaction := false
	for _, rec := range after.Records {
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemCompactRequest {
			if strings.Contains(rec.System.Instructions, key) || !strings.Contains(rec.System.Instructions, "***") {
				t.Fatalf("persisted compact_request leaked or lost redaction: %q", rec.System.Instructions)
			}
			if rec.System.Instructions != accepted.Text {
				t.Fatalf("persisted instructions %q != accepted %q", rec.System.Instructions, accepted.Text)
			}
			foundRequest = true
		}
		if rec.Kind == record.KindCompaction && rec.Compaction != nil {
			if strings.Contains(rec.Compaction.Summary, key) || !strings.Contains(rec.Compaction.Summary, "***") {
				t.Fatalf("persisted compaction summary leaked or lost redaction: %q", rec.Compaction.Summary)
			}
			foundCompaction = true
		}
	}
	if !foundRequest || !foundCompaction {
		t.Fatalf("missing compact_request or compaction records: %s", recordRoles(after.Records))
	}
	raw, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), key) {
		t.Fatalf("session detail leaked secret after compaction: %s", raw)
	}
	persisted, err := loadStoredSession(h.st, detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	persistedRaw, err := json.Marshal(persisted)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(persistedRaw), key) {
		t.Fatalf("persisted session log leaked secret after compaction: %s", persistedRaw)
	}
	mu.Lock()
	requests := append([]llm.ChatRequest(nil), compactRequests...)
	mu.Unlock()
	if len(requests) == 0 {
		t.Fatal("compaction provider was not called")
	}
	for _, req := range requests {
		var joined strings.Builder
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, key) {
				t.Fatalf("compaction provider prompt leaked secret: %+v", msg)
			}
			joined.WriteString(msg.Content)
		}
		text := joined.String()
		if !strings.Contains(text, "focus") || !strings.Contains(text, "***") {
			t.Fatalf("compaction provider prompt missing redacted custom instructions: %s", text)
		}
	}
}

func TestCancelActiveManualCompactionAppendsCanceledWithoutCompaction(t *testing.T) {
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	p := h.providers["p"]
	started := make(chan struct{})
	var once sync.Once
	p.setHandler(func(ctx context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if isCompactionRequest(req) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return llm.ChatResponse{}, ctx.Err()
		}
		return respond(ctx, textReply("reply", llm.Usage{}), onDelta)
	})
	detail := h.createSession(t, "local")
	h.chat(t, detail.ID, "turn one")
	h.chat(t, detail.ID, "turn two")
	done := make(chan error, 1)
	go func() {
		_, err := compactSession(h, detail.ID, "focus")
		done <- err
	}()
	awaitSignal(t, started)
	queued, err := h.rt.StartChat(detail.ID, "queued while compact")
	if err != nil || queued.State != InputStateQueued {
		t.Fatalf("queued chat while compacting = %+v err=%v", queued, err)
	}
	cancelled, err := h.rt.CancelSession(detail.ID)
	if err != nil || !cancelled {
		t.Fatalf("cancel active compaction = %v err=%v", cancelled, err)
	}
	if runErr := await(t, "cancelled compaction", done); !errors.Is(runErr, context.Canceled) {
		t.Fatalf("cancelled compaction error = %v, want context.Canceled", runErr)
	}
	waitForCondition(t, "compaction cancel terminal", func() bool {
		d, err := h.rt.GetSession(detail.ID)
		if err != nil || d.Status != SessionStatusIdle || len(d.QueuedInputs) != 0 {
			return false
		}
		return hasSystemVariant(d.Records, record.SystemCanceled)
	})
	after := mustSession(t, h, detail.ID)
	if hasRecordKind(after.Records, record.KindCompaction) {
		t.Fatalf("canceled compaction must not persist a compaction record: %s", recordRoles(after.Records))
	}
	if users := userTexts(after.Records); len(users) != 2 || users[0] != "turn one" || users[1] != "turn two" {
		t.Fatalf("queued chat must be dropped on cancel: %v", users)
	}
	foundRequest := false
	barrierIndex := -1
	for i, rec := range after.Records {
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemCompactRequest {
			foundRequest = true
		}
		if rec.Kind == record.KindSystem && rec.System != nil && rec.System.Variant == record.SystemCanceled && rec.System.Message == "canceled" {
			barrierIndex = i
		}
	}
	if !foundRequest || barrierIndex <= 0 {
		t.Fatalf("missing compact_request or canceled terminal: %s", recordRoles(after.Records))
	}
	last := after.Records[len(after.Records)-1]
	if last.Kind != record.KindSystem || last.System == nil || last.System.Variant != record.SystemCanceled || last.System.Message != "canceled" {
		t.Fatalf("terminal record = %+v, want canceled", last)
	}
	if open, _ := analyzeRuns(after.Records); open != "" {
		t.Fatalf("canceled compaction run must be closed, open=%q", open)
	}
}

func TestChatPersistenceFailureUnlocksSessionAndKeepsDurableRecords(t *testing.T) {
	requireUnprivileged(t)
	h := newHarness(t, testConfig(), map[string]*scriptedProvider{"p": {}})
	detail := h.createSession(t, "local")
	transcript := h.sessionPath(detail.ID)
	t.Cleanup(func() { _ = os.Chmod(transcript, 0o600) })
	p := h.providers["p"]
	p.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if err := os.Chmod(transcript, 0o400); err != nil {
			return llm.ChatResponse{}, err
		}
		return respond(ctx, textReply("cannot persist", llm.Usage{}), onDelta)
	})
	sub, err := h.rt.SubscribeSession(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if accepted, err := h.rt.StartChat(detail.ID, "hello"); err != nil || accepted.State != InputStateRunning {
		t.Fatalf("start chat = %+v err=%v", accepted, err)
	}
	var events []Event
	runErr := waitForRunEnd(h, detail.ID, sub, &events, nil)
	sub.Close()
	if runErr == nil {
		t.Fatal("expected chat to fail when model persistence fails")
	}
	if !hasEventType(events, agent.EventError) {
		t.Fatalf("expected agent error event, got %v", eventTypes(events))
	}
	for _, ev := range events {
		if ev.Type == agent.EventError && !strings.Contains(ev.Error, "persist step messages") {
			t.Fatalf("error event should report persistence failure: %+v", ev)
		}
	}
	after := mustSession(t, h, detail.ID)
	if after.Status != SessionStatusIdle || after.ActiveRun != nil || len(after.Records) != 2 || after.Title != "hello" {
		t.Fatalf("failed run must unlock with only durable records: %+v", after)
	}
	if got := recordRoles(after.Records); got != "user" {
		t.Fatalf("unexpected durable roles after persistence failure: %s", got)
	}
	if err := os.Chmod(transcript, 0o600); err != nil {
		t.Fatal(err)
	}
	persisted, err := loadStoredSession(h.st, detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := recordRoles(persisted.Records); got != "user" {
		t.Fatalf("disk must match durable memory after failure: %s", got)
	}
	p.setQueue(textReply("ok", llm.Usage{}))
	events = h.chat(t, detail.ID, "after")
	if !hasEventType(events, agent.EventDone) {
		t.Fatalf("session must work after restoring persistence: %v", eventTypes(events))
	}
	final := mustSession(t, h, detail.ID)
	if got := recordRoles(final.Records); got != "user,user,assistant" || final.Status != SessionStatusIdle {
		t.Fatalf("unexpected records after recovery chat: %s status=%s", got, final.Status)
	}
}
