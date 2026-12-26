//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier3_HotReloadPlusMultiProviderChat(t *testing.T) {
	t.Parallel()
	mockA := newMockOpenAI(t)
	mockB := newMockOpenAI(t)
	mockA.Enqueue(mockTextResp("turn1-from-A", &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23}))
	mockB.Enqueue(mockTextResp("turn2-from-B", &UsageDTO{PromptTokens: 30, CompletionTokens: 8, TotalTokens: 38}))

	cfg := defaultMockConfig(mockA.BaseURL())
	ts := startServer(t, ServerOptions{Config: cfg})

	sess, _ := ts.CreateSession(t, "primary")
	ChatStreamMustSucceed(t, ts, sess.ID, "first turn on A")

	updated := *cfg
	updated.Providers = map[string]ProviderConfigSpec{
		"mock":      cfg.Providers["mock"],
		"providerB": {Type: "openai", BaseURL: mockB.BaseURL()},
	}
	updated.Models = map[string]ModelConfigSpec{
		"primary": cfg.Models["primary"],
		"model-b": {Provider: "providerB", Model: "remote-model-b"},
	}
	ts.WriteConfigSpec(t, updated)

	_, _ = ts.PatchSession(t, sess.ID, map[string]any{"model": "model-b"})
	ev2 := ChatStreamMustSucceed(t, ts, sess.ID, "second turn on B")
	if got := collectEventText(ev2, "assistant_delta"); got != "turn2-from-B" {
		t.Fatalf("expected turn2-from-B, got %q", got)
	}

	reqsB := mockB.Requests()
	if len(reqsB) != 1 || reqsB[0].Model != "remote-model-b" {
		t.Fatalf("expected 1 request to mockB with remote-model-b, got %+v", reqsB)
	}
	foundTurn1 := false
	for _, m := range reqsB[0].Messages {
		if m.Role == "assistant" && m.Content == "turn1-from-A" {
			foundTurn1 = true
		}
	}
	if !foundTurn1 {
		t.Fatalf("expected turn 1 history carried over to providerB: %+v", reqsB[0].Messages)
	}
}

func TestTier3_PatchContextWindowPlusAutoCompaction(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("PATCHED_WINDOW_AUTO_SUMMARY", &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		}
		return mockTextResp("reply "+strings.Repeat("r", 300), &UsageDTO{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850})
	})

	enabled := true
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction = &CompactionConfigSpec{
		Enabled:          &enabled,
		ReserveTokens:    200,
		KeepRecentTokens: 50,
	}
	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "primary")

	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("u", 300))

	status, _, raw := ts.DoJSON(t, http.MethodPatch, "/api/config/models", map[string]any{
		"model":          "primary",
		"context_window": 1000,
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH context_window failed: %d %s", status, string(raw))
	}

	events2 := ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 "+strings.Repeat("v", 300))
	ends := findEventsByType(events2, "compaction_end")
	if len(ends) != 1 || ends[0].Trigger != "auto" || ends[0].Compaction == nil || !strings.Contains(ends[0].Compaction.Summary, "PATCHED_WINDOW_AUTO_SUMMARY") {
		t.Fatalf("expected auto compaction triggered by shrunk context_window, got %+v", ends)
	}
}

func TestTier3_AutoDiscoveryPlusCreateSessionAndChat(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetModels([]string{"dyn-model-1"})
	mock.Enqueue(mockTextResp("dynamic reply", &UsageDTO{PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20}))

	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.AutoDiscover = true
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{Config: cfg})
	gotCfg, _ := ts.GetConfig(t, "?refresh=1")
	foundDyn := false
	for _, m := range gotCfg.Models {
		if m.ID == "mock/dyn-model-1" && m.Discovered {
			foundDyn = true
		}
	}
	if !foundDyn {
		t.Fatalf("expected mock/dyn-model-1 discovered in %+v", gotCfg.Models)
	}

	sess, _ := ts.CreateSession(t, "mock/dyn-model-1")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "chat on discovered model")
	if got := collectEventText(events, "assistant_delta"); got != "dynamic reply" {
		t.Fatalf("expected dynamic reply, got %q", got)
	}
	reqs := mock.Requests()
	if len(reqs) != 1 || reqs[0].Model != "dyn-model-1" {
		t.Fatalf("expected upstream model dyn-model-1, got %+v", reqs)
	}
}

func TestTier3_ToolCallsPlusManualCompactionPlusRestart(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	step := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("TOOLS_RESTART_CHECKPOINT", &UsageDTO{PromptTokens: 35, CompletionTokens: 10, TotalTokens: 45})
		}
		step++
		switch step {
		case 1:
			return mockToolResp("t1", "write", `{"path":"work.txt","content":"alpha\n"}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
		case 2:
			return mockToolResp("t2", "read", `{"path":"work.txt"}`, &UsageDTO{PromptTokens: 25, CompletionTokens: 10, TotalTokens: 35})
		case 3:
			return mockToolResp("t3", "edit", `{"path":"work.txt","old_text":"alpha","new_text":"omega"}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		case 4:
			return mockToolResp("t4", "bash", `{"command":"cat work.txt","timeout":10}`, &UsageDTO{PromptTokens: 35, CompletionTokens: 10, TotalTokens: 45})
		default:
			return mockTextResp("tools finished "+strings.Repeat("x", 120), &UsageDTO{PromptTokens: 40, CompletionTokens: 15, TotalTokens: 55})
		}
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 10
	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "")

	ChatStreamMustSucceed(t, ts, sess.ID, "write read edit and cat work.txt")
	ChatStreamMustSucceed(t, ts, sess.ID, "verify everything "+strings.Repeat("z", 120))

	entry, _ := ts.CompactSession(t, sess.ID, "")
	if !strings.Contains(strings.Join(entry.ModifiedFiles, ","), "work.txt") || strings.Contains(strings.Join(entry.ReadFiles, ","), "work.txt") {
		t.Fatalf("expected work.txt tracked in modified_files only because edited files are not re-listed as read: read=%v mod=%v", entry.ReadFiles, entry.ModifiedFiles)
	}

	ts2 := ts.Restart(t)
	mock.ResetRequests()
	ChatStreamMustSucceed(t, ts2, sess.ID, "continue after restart")
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 post-restart chat request, got %d", len(reqs))
	}
	found := false
	for _, m := range reqs[0].Messages {
		if m.Role == "user" && strings.Contains(m.Content, "TOOLS_RESTART_CHECKPOINT") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected persisted checkpoint after restart: %+v", reqs[0].Messages)
	}
}

func TestTier3_CancelDuringBashToolPlusFollowUpChat(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	workdir := t.TempDir()
	marker := filepath.Join(workdir, "running_bash_marker")

	mock.Enqueue(
		mockToolResp("b_slow", "bash", `{"command":"touch running_bash_marker && sleep 30","timeout":30}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		mockTextResp("clean follow up", &UsageDTO{PromptTokens: 25, CompletionTokens: 8, TotalTokens: 33}),
	)

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "start slow bash")
	waitForFile(t, marker, 5*time.Second)

	cancelResp := ts.CancelSession(t, sess.ID)
	if !cancelResp.Cancelled {
		t.Fatalf("expected cancelled=true while bash running")
	}
	<-stream.Done

	ev2 := ChatStreamMustSucceed(t, ts, sess.ID, "follow up after bash cancel")
	if got := collectEventText(ev2, "assistant_delta"); got != "clean follow up" {
		t.Fatalf("expected clean follow up, got %q", got)
	}
}

func TestTier3_OverflowCompactionPlusDedicatedCompactionModel(t *testing.T) {
	t.Parallel()
	mockMain := newMockOpenAI(t)
	mockCompact := newMockOpenAI(t)

	mainCalls := 0
	mockMain.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return MockResponse{StatusCode: http.StatusInternalServerError, ErrorBody: `{"error":{"message":"wrong provider for compaction"}}`}
		}
		mainCalls++
		switch mainCalls {
		case 1:
			return mockTextResp("turn 1 "+strings.Repeat("a", 200), &UsageDTO{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150})
		case 2:
			return MockResponse{
				StatusCode: http.StatusBadRequest,
				ErrorBody:  `{"error":{"message":"maximum context length exceeded","code":"context_length_exceeded"}}`,
			}
		default:
			return mockTextResp("retried successfully on main", &UsageDTO{PromptTokens: 70, CompletionTokens: 20, TotalTokens: 90})
		}
	})
	mockCompact.SetHandler(func(r RecordedChatRequest) MockResponse {
		return mockTextResp("DEDICATED_OVERFLOW_SUMMARY", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
	})

	cfg := defaultMockConfig(mockMain.BaseURL())
	cfg.Providers["cmp"] = ProviderConfigSpec{Type: "openai", BaseURL: mockCompact.BaseURL()}
	cfg.Models["cmp-model"] = ModelConfigSpec{Provider: "cmp", Model: "small-summarizer"}
	cfg.Agent.Compaction.Model = "cmp-model"
	cfg.Agent.Compaction.KeepRecentTokens = 20

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "primary")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("u", 200))

	events := ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 overflows "+strings.Repeat("v", 200))
	if got := collectEventText(events, "assistant_delta"); got != "retried successfully on main" {
		t.Fatalf("expected retry success on main, got %q", got)
	}
	if len(mockCompact.Requests()) != 1 || mockCompact.Requests()[0].Model != "small-summarizer" {
		t.Fatalf("expected overflow compaction routed to mockCompact, got %+v", mockCompact.Requests())
	}
	mainReqs := mockMain.Requests()
	if len(mainReqs) != 3 {
		t.Fatalf("expected 3 calls to mockMain (turn1, overflow400, retry), got %d", len(mainReqs))
	}
	foundSummary := false
	for _, m := range mainReqs[2].Messages {
		if m.Role == "user" && strings.Contains(m.Content, "DEDICATED_OVERFLOW_SUMMARY") {
			foundSummary = true
		}
	}
	if !foundSummary {
		t.Fatalf("expected retry on mockMain to carry DEDICATED_OVERFLOW_SUMMARY: %+v", mainReqs[2].Messages)
	}
}

func TestTier3_ConfigHotReloadAPIKeyEnvSwapPlusChat(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockTextResp("with key one", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
		mockTextResp("with key two", &UsageDTO{PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20}),
	)

	tok1 := "goru-e2e-swap-token-one"
	tok2 := "goru-e2e-swap-token-two"
	cfg := defaultMockConfig(mock.BaseURL())
	p := cfg.Providers["mock"]
	p.APIKey = "$GORU_E2E_KEY_ONE"
	cfg.Providers["mock"] = p

	ts := startServer(t, ServerOptions{
		Config: cfg,
		ExtraEnv: []string{
			"GORU_E2E_KEY_ONE=" + tok1,
			"GORU_E2E_KEY_TWO=" + tok2,
		},
	})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "first with key one")

	swapped := *cfg
	swapped.Providers = map[string]ProviderConfigSpec{
		"mock": {
			Type:    "openai",
			BaseURL: mock.BaseURL(),
			APIKey:  envRef("GORU_E2E_KEY_TWO"),
		},
	}
	ts.WriteConfigSpec(t, swapped)
	_, rawCfg := ts.GetConfig(t, "")
	assertNoSecretLeak(t, "hot-reloaded /api/config", rawCfg, tok1, tok2)

	ChatStreamMustSucceed(t, ts, sess.ID, "second with key two")
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	if reqs[0].AuthHeader != "Bearer "+tok1 || reqs[1].AuthHeader != "Bearer "+tok2 {
		t.Fatalf("expected swapped auth headers [%q, %q], got [%q, %q]", "Bearer "+tok1, "Bearer "+tok2, reqs[0].AuthHeader, reqs[1].AuthHeader)
	}
}

func TestTier3_PatchModelPlusManualCompactUsesUpdatedModel(t *testing.T) {
	t.Parallel()
	mockA := newMockOpenAI(t)
	mockB := newMockOpenAI(t)
	mockA.SetHandler(func(r RecordedChatRequest) MockResponse {
		return mockTextResp("reply from A "+strings.Repeat("a", 150), &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
	})
	mockB.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("COMPACTED_BY_MODEL_B", &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		}
		return mockTextResp("reply from B", &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
	})

	cfg := defaultMockConfig(mockA.BaseURL())
	cfg.Providers["provb"] = ProviderConfigSpec{Type: "openai", BaseURL: mockB.BaseURL()}
	cfg.Models["model-b"] = ModelConfigSpec{Provider: "provb", Model: "b-compact-target"}
	cfg.Agent.Compaction.KeepRecentTokens = 20

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "primary")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("x", 150))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 "+strings.Repeat("y", 150))

	_, _ = ts.PatchSession(t, sess.ID, map[string]any{"model": "model-b"})
	entry, _ := ts.CompactSession(t, sess.ID, "")
	if !strings.Contains(entry.Summary, "COMPACTED_BY_MODEL_B") {
		t.Fatalf("expected compaction via model-b, got %q", entry.Summary)
	}
	if len(mockB.Requests()) != 1 || mockB.Requests()[0].Model != "b-compact-target" {
		t.Fatalf("expected manual compact routed to mockB, got %+v", mockB.Requests())
	}
}

func TestTier3_ConcurrentMultiSessionChatAndCompaction(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("CONCURRENT_B_SUMMARY", &UsageDTO{PromptTokens: 25, CompletionTokens: 10, TotalTokens: 35})
		}
		for _, m := range r.Messages {
			if m.Role == "user" && m.Content == "hold-session-A" {
				return MockResponse{
					ContentChunks: []string{"finished-session-A"},
					StartedCh:     startedA,
					ReleaseCh:     releaseA,
					Usage:         &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23},
				}
			}
		}
		return mockTextResp("seed-B "+strings.Repeat("b", 150), &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 20
	ts := startServer(t, ServerOptions{Config: cfg})

	sessA, _ := ts.CreateSession(t, "")
	sessB, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sessB.ID, "turn 1 B "+strings.Repeat("x", 150))
	ChatStreamMustSucceed(t, ts, sessB.ID, "turn 2 B "+strings.Repeat("y", 150))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	streamA := StartChatStreamAsync(ctx, ts, sessA.ID, "hold-session-A")
	select {
	case <-startedA:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for session A stream")
	}

	entryB, _ := ts.CompactSession(t, sessB.ID, "")
	if !strings.Contains(entryB.Summary, "CONCURRENT_B_SUMMARY") {
		t.Fatalf("unexpected concurrent compaction on B: %+v", entryB)
	}

	close(releaseA)
	resA := <-streamA.Done
	if resA.Err != nil || !hasEventType(resA.Events, "done") {
		t.Fatalf("session A failed during concurrent compaction on B: %+v", resA)
	}

	detailA, _ := ts.GetSession(t, sessA.ID)
	detailB, _ := ts.GetSession(t, sessB.ID)
	if len(detailA.Compactions) != 0 || len(detailB.Compactions) != 1 {
		t.Fatalf("unexpected cross-session state: A compactions=%d B compactions=%d", len(detailA.Compactions), len(detailB.Compactions))
	}
}

func TestTier3_SystemPromptHotReloadPlusProjectAgentsMD(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockTextResp("turn 1", &UsageDTO{PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20}),
		mockTextResp("turn 2", &UsageDTO{PromptTokens: 25, CompletionTokens: 5, TotalTokens: 30}),
	)

	workdir := t.TempDir()
	agentsFile := filepath.Join(workdir, "AGENTS.md")
	if err := os.WriteFile(agentsFile, []byte("AGENTS_V1_RULE\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md v1: %v", err)
	}
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.AppendSystemPrompt = "APPEND_V1_RULE"

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: cfg})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 prompt")

	if err := os.WriteFile(agentsFile, []byte("AGENTS_V2_RULE\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md v2: %v", err)
	}
	updated := *cfg
	updated.Agent.AppendSystemPrompt = "APPEND_V2_RULE"
	ts.WriteConfigSpec(t, updated)

	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 prompt")
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	sys1 := reqs[0].SystemPrompt()
	sys2 := reqs[1].SystemPrompt()
	if !strings.Contains(sys1, "AGENTS_V1_RULE") || !strings.Contains(sys1, "APPEND_V1_RULE") {
		t.Fatalf("turn 1 missing v1 rules:\n%s", sys1)
	}
	if !strings.Contains(sys2, "AGENTS_V2_RULE") || !strings.Contains(sys2, "APPEND_V2_RULE") {
		t.Fatalf("turn 2 missing updated v2 rules without restart:\n%s", sys2)
	}
}

func TestTier3_NonStreamingJSONProviderPlusToolLoopAndPersistence(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		MockResponse{
			NonStreaming:    true,
			ReasoningChunks: []string{"json reasoning"},
			ToolCalls:       []MockToolCall{{ID: "json_tc_1", Name: "write", Arguments: `{"path":"json_out.txt","content":"non-stream\n"}`}},
			Usage:           &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
		},
		MockResponse{
			NonStreaming:  true,
			ContentChunks: []string{"json final response"},
			Usage:         &UsageDTO{PromptTokens: 35, CompletionTokens: 8, TotalTokens: 43},
		},
	)

	workdir := t.TempDir()
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "run non-streaming tool loop")

	if got := collectEventText(events, "assistant_delta"); got != "json final response" {
		t.Fatalf("expected json final response over SSE, got %q", got)
	}
	if len(findEventsByType(events, "tool_result")) != 1 {
		t.Fatalf("expected 1 tool_result event in SSE stream")
	}

	rawFile, err := os.ReadFile(filepath.Join(workdir, "json_out.txt"))
	if err != nil || string(rawFile) != "non-stream\n" {
		t.Fatalf("expected json_out.txt written, err=%v content=%q", err, string(rawFile))
	}

	ts2 := ts.Restart(t)
	detail, _ := ts2.GetSession(t, sess.ID)
	if len(detail.Messages) < 4 {
		t.Fatalf("expected full multi-step tool history persisted across restart, got %d messages", len(detail.Messages))
	}
}

func TestTier3_FullQualityPipelineBuildLintAndWebTests(t *testing.T) {
	repoRoot := findRepoRoot(t)
	goModRaw, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if strings.Contains(string(goModRaw), "require ") || strings.Contains(string(goModRaw), "require(") {
		t.Fatalf("expected zero external deps in go.mod, got:\n%s", string(goModRaw))
	}

	lintRes := runCmd(t, repoRoot, nil, "", 4*time.Minute, "make", "lint")
	if lintRes.ExitCode != 0 {
		t.Fatalf("make lint failed (exit %d):\n%s", lintRes.ExitCode, lintRes.Combined)
	}

	webTestRes := runCmd(t, filepath.Join(repoRoot, "web"), nil, "", 2*time.Minute, "npm", "test")
	if webTestRes.ExitCode != 0 {
		t.Fatalf("web npm test failed (exit %d):\n%s", webTestRes.ExitCode, webTestRes.Combined)
	}

	goTestRes := runCmd(t, repoRoot, nil, "", 4*time.Minute, "go", "test", "-race", "./...")
	if goTestRes.ExitCode != 0 {
		t.Fatalf("go test -race ./... failed (exit %d):\n%s", goTestRes.ExitCode, goTestRes.Combined)
	}
}
