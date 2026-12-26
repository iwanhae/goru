//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier4_Scenario_FullCodingAgentWorkflowWithRestart(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	step := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		step++
		switch step {
		case 1:
			return mockToolResp("sc_rg", "rg", `{"pattern":"TODO_CALC","glob":"*.txt"}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		case 2:
			return mockToolResp("sc_read", "read", `{"path":"app.txt"}`, &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		case 3:
			return mockTextResp("Discovered TODO_CALC in app.txt", &UsageDTO{PromptTokens: 55, CompletionTokens: 12, TotalTokens: 67})
		case 4:
			return mockToolResp("sc_write", "write", `{"path":"lib/helper.txt","content":"helper=v1\n"}`, &UsageDTO{PromptTokens: 70, CompletionTokens: 12, TotalTokens: 82})
		case 5:
			return mockToolResp("sc_edit", "edit", `{"path":"app.txt","old_text":"TODO_CALC","new_text":"CALC_DONE"}`, &UsageDTO{PromptTokens: 85, CompletionTokens: 12, TotalTokens: 97})
		case 6:
			return mockTextResp("Created helper and updated app.txt", &UsageDTO{PromptTokens: 100, CompletionTokens: 12, TotalTokens: 112})
		case 7:
			return mockToolResp("sc_bash", "bash", `{"command":"echo VERIFY_START; cat app.txt; sleep 0.2; cat lib/helper.txt; echo VERIFY_OK","timeout":10}`, &UsageDTO{PromptTokens: 115, CompletionTokens: 12, TotalTokens: 127})
		case 8:
			return mockTextResp("Verification passed", &UsageDTO{PromptTokens: 135, CompletionTokens: 10, TotalTokens: 145})
		default:
			return mockTextResp("Post-restart continuation complete", &UsageDTO{PromptTokens: 150, CompletionTokens: 10, TotalTokens: 160})
		}
	})

	workdir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workdir, ".git"), 0o750); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "AGENTS.md"), []byte("WORKFLOW_PROJECT_RULE_42\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "app.txt"), []byte("status=TODO_CALC\n"), 0o600); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ChatStreamMustSucceed(t, ts, sess.ID, "Find TODO_CALC and inspect app.txt")
	ChatStreamMustSucceed(t, ts, sess.ID, "Add lib/helper.txt and update app.txt")
	ev3 := ChatStreamMustSucceed(t, ts, sess.ID, "Run verification script")

	if len(findEventsByType(ev3, "tool_output_delta")) == 0 {
		t.Fatalf("expected live tool_output_delta during verification bash")
	}

	appBytes, err := os.ReadFile(filepath.Join(workdir, "app.txt"))
	if err != nil || string(appBytes) != "status=CALC_DONE\n" {
		t.Fatalf("unexpected app.txt on disk: err=%v content=%q", err, string(appBytes))
	}
	helperBytes, err := os.ReadFile(filepath.Join(workdir, "lib", "helper.txt"))
	if err != nil || string(helperBytes) != "helper=v1\n" {
		t.Fatalf("unexpected lib/helper.txt on disk: err=%v content=%q", err, string(helperBytes))
	}

	detailBefore, _ := ts.GetSession(t, sess.ID)
	if detailBefore.Title != "Find TODO_CALC and inspect app.txt" {
		t.Fatalf("unexpected auto-derived title: %q", detailBefore.Title)
	}
	if !strings.Contains(mock.Requests()[0].SystemPrompt(), "WORKFLOW_PROJECT_RULE_42") {
		t.Fatalf("AGENTS.md rule missing from system prompt")
	}

	ts2 := ts.Restart(t)
	detailAfter, _ := ts2.GetSession(t, sess.ID)
	if len(detailAfter.Messages) != len(detailBefore.Messages) {
		t.Fatalf("message count mismatch after restart: before=%d after=%d", len(detailBefore.Messages), len(detailAfter.Messages))
	}

	ev4 := ChatStreamMustSucceed(t, ts2, sess.ID, "Summarize what changed")
	if got := collectEventText(ev4, "assistant_delta"); got != "Post-restart continuation complete" {
		t.Fatalf("unexpected turn 4 response: %q", got)
	}
}

func TestTier4_Scenario_LongSessionMultiCompactionAndOverflowRecovery(t *testing.T) {
	t.Parallel()
	mockMain := newMockOpenAI(t)
	mockCompact := newMockOpenAI(t)

	compactCount := 0
	var manualCompactPrompt string
	mockCompact.SetHandler(func(r RecordedChatRequest) MockResponse {
		compactCount++
		switch compactCount {
		case 1:
			return mockTextResp("SCENARIO_SUMMARY_1_AUTO", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		case 2:
			return mockTextResp("SCENARIO_SUMMARY_2_OVERFLOW", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		default:
			if len(r.Messages) > 1 {
				manualCompactPrompt = r.Messages[1].Content
			}
			return mockTextResp("SCENARIO_SUMMARY_3_MANUAL", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		}
	})

	mainCalls := 0
	mockMain.SetHandler(func(r RecordedChatRequest) MockResponse {
		mainCalls++
		switch mainCalls {
		case 1:
			return mockTextResp("turn1 "+strings.Repeat("a", 300), &UsageDTO{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850})
		case 2:
			return mockTextResp("turn2 "+strings.Repeat("b", 300), &UsageDTO{PromptTokens: 120, CompletionTokens: 80, TotalTokens: 200})
		case 3:
			return MockResponse{
				StatusCode: http.StatusBadRequest,
				ErrorBody:  `{"error":{"message":"This model's maximum context length exceeded","code":"context_length_exceeded"}}`,
			}
		case 4:
			return mockTextResp("turn3-recovered "+strings.Repeat("c", 300), &UsageDTO{PromptTokens: 120, CompletionTokens: 80, TotalTokens: 200})
		case 5:
			return mockTextResp("turn4 "+strings.Repeat("d", 300), &UsageDTO{PromptTokens: 120, CompletionTokens: 80, TotalTokens: 200})
		default:
			return mockTextResp("turn5-post-restart", &UsageDTO{PromptTokens: 90, CompletionTokens: 20, TotalTokens: 110})
		}
	})

	enabled := true
	cfg := defaultMockConfig(mockMain.BaseURL())
	cfg.Providers["cmp"] = ProviderConfigSpec{Type: "openai", BaseURL: mockCompact.BaseURL()}
	cfg.Models["primary"] = ModelConfigSpec{Provider: "mock", Model: "main-m", ContextWindow: 1000}
	cfg.Models["cmp-alias"] = ModelConfigSpec{Provider: "cmp", Model: "cmp-m"}
	cfg.Agent.Compaction = &CompactionConfigSpec{
		Enabled:          &enabled,
		ReserveTokens:    200,
		KeepRecentTokens: 50,
		Model:            "cmp-alias",
	}

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "primary")

	ChatStreamMustSucceed(t, ts, sess.ID, "turn1 "+strings.Repeat("u", 300))

	ev2 := ChatStreamMustSucceed(t, ts, sess.ID, "turn2 "+strings.Repeat("v", 300))
	autoEnds := findEventsByType(ev2, "compaction_end")
	if len(autoEnds) != 1 || autoEnds[0].Trigger != "auto" {
		t.Fatalf("expected auto compaction on turn 2, got %+v", autoEnds)
	}

	ev3 := ChatStreamMustSucceed(t, ts, sess.ID, "turn3 "+strings.Repeat("w", 300))
	overflowEnds := findEventsByType(ev3, "compaction_end")
	if len(overflowEnds) != 1 || overflowEnds[0].Trigger != "overflow" {
		t.Fatalf("expected overflow compaction on turn 3, got %+v", overflowEnds)
	}

	ChatStreamMustSucceed(t, ts, sess.ID, "turn4 "+strings.Repeat("x", 300))
	manualEntry, _ := ts.CompactSession(t, sess.ID, "preserve deployment checklist")
	if manualEntry.Trigger != "manual" || !strings.Contains(manualEntry.Summary, "SCENARIO_SUMMARY_3_MANUAL") {
		t.Fatalf("unexpected manual compaction entry: %+v", manualEntry)
	}
	if !strings.Contains(manualCompactPrompt, "preserve deployment checklist") || !strings.Contains(manualCompactPrompt, "SCENARIO_SUMMARY_2_OVERFLOW") {
		t.Fatalf("manual compaction missing instructions or previous summary:\n%s", manualCompactPrompt)
	}

	ts2 := ts.Restart(t)
	detail, _ := ts2.GetSession(t, sess.ID)
	if len(detail.Compactions) != 3 {
		t.Fatalf("expected 3 persisted compactions, got %d: %+v", len(detail.Compactions), detail.Compactions)
	}
	if detail.Compactions[0].Trigger != "auto" || detail.Compactions[1].Trigger != "overflow" || detail.Compactions[2].Trigger != "manual" {
		t.Fatalf("unexpected compaction trigger sequence: %+v", detail.Compactions)
	}
	if len(detail.Messages) != 8 {
		t.Fatalf("expected all 8 raw messages preserved non-destructively, got %d", len(detail.Messages))
	}

	mockMain.ResetRequests()
	ev5 := ChatStreamMustSucceed(t, ts2, sess.ID, "turn 5 post restart")
	if got := collectEventText(ev5, "assistant_delta"); got != "turn5-post-restart" {
		t.Fatalf("unexpected turn 5 reply: %q", got)
	}
	foundLatest := false
	for _, m := range mockMain.Requests()[0].Messages {
		if m.Role == "user" && strings.Contains(m.Content, "SCENARIO_SUMMARY_3_MANUAL") {
			foundLatest = true
		}
	}
	if !foundLatest {
		t.Fatalf("expected latest checkpoint SCENARIO_SUMMARY_3_MANUAL injected after restart")
	}
}

func TestTier4_Scenario_MultiProviderWorkspaceWithDynamicDiscoveryAndHotReload(t *testing.T) {
	t.Parallel()
	mockLocal := newMockOpenAI(t)
	mockCloud := newMockOpenAI(t)
	mockLocal.SetModels([]string{"local-v1"})

	cloudVal := "goru-e2e-cloud-val-8421"
	startedLocal := make(chan struct{})
	releaseLocal := make(chan struct{})
	mockLocal.SetHandler(func(r RecordedChatRequest) MockResponse {
		return MockResponse{
			ContentChunks: []string{"local-concurrent-reply"},
			StartedCh:     startedLocal,
			ReleaseCh:     releaseLocal,
			Usage:         &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23},
		}
	})
	mockCloud.SetHandler(func(r RecordedChatRequest) MockResponse {
		return mockTextResp("cloud-concurrent-reply", &UsageDTO{PromptTokens: 20, CompletionTokens: 8, TotalTokens: 28})
	})

	cfg := &ConfigSpec{
		Version: 1,
		Agent: AgentConfigSpec{
			DefaultModel: "cloud-default",
			MaxSteps:     6,
		},
		Providers: map[string]ProviderConfigSpec{
			"local": {
				Type:         "openai",
				BaseURL:      mockLocal.BaseURL(),
				AutoDiscover: true,
			},
			"cloud": {
				Type:    "openai",
				BaseURL: mockCloud.BaseURL(),
				APIKey:  envRef("GORU_E2E_CLOUD_VAL"),
			},
		},
		Models: map[string]ModelConfigSpec{
			"cloud-default": {Provider: "cloud", Model: "cloud-pro"},
		},
	}

	ts := startServer(t, ServerOptions{
		Config:   cfg,
		ExtraEnv: []string{"GORU_E2E_CLOUD_VAL=" + cloudVal},
	})

	_, rawCfg := ts.GetConfig(t, "")
	assertNoSecretLeak(t, "initial /api/config", rawCfg, cloudVal)

	mockLocal.SetModels([]string{"local-v1", "local-v2"})
	refreshed, rawRefreshed := ts.GetConfig(t, "?refresh=1")
	assertNoSecretLeak(t, "refreshed /api/config", rawRefreshed, cloudVal)
	foundV2 := false
	for _, m := range refreshed.Models {
		if m.ID == "local/local-v2" && m.Discovered {
			foundV2 = true
		}
	}
	if !foundV2 {
		t.Fatalf("expected local/local-v2 discovered via ?refresh=1, got %+v", refreshed.Models)
	}

	pStatus, _, pBody := ts.DoJSON(t, http.MethodPatch, "/api/config/models", map[string]any{
		"model":          "local/local-v2",
		"context_window": 48000,
	})
	if pStatus != http.StatusOK {
		t.Fatalf("PATCH local/local-v2 failed: %d %s", pStatus, string(pBody))
	}

	ts.WriteConfigRaw(t, "{broken hot reload json")
	stillGood, _ := ts.GetConfig(t, "")
	if stillGood.DefaultModel != "cloud-default" || stillGood.MaxSteps != 6 {
		t.Fatalf("expected invalid hot-reload retained prior config, got %+v", stillGood)
	}

	validReload := *cfg
	validReload.Agent.MaxSteps = 10
	validReload.Models = map[string]ModelConfigSpec{
		"cloud-default":  {Provider: "cloud", Model: "cloud-pro"},
		"local/local-v2": {Provider: "local", Model: "local-v2", ContextWindow: 48000},
	}
	ts.WriteConfigSpec(t, validReload)
	reloaded, _ := ts.GetConfig(t, "")
	if reloaded.MaxSteps != 10 {
		t.Fatalf("expected hot-reloaded max_steps 10, got %d", reloaded.MaxSteps)
	}

	sessLocal, _ := ts.CreateSession(t, "local/local-v2")
	sessCloud, _ := ts.CreateSession(t, "cloud-default")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	streamLocal := StartChatStreamAsync(ctx, ts, sessLocal.ID, "hello local")
	select {
	case <-startedLocal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for local provider chat")
	}

	evCloud := ChatStreamMustSucceed(t, ts, sessCloud.ID, "hello cloud")
	if got := collectEventText(evCloud, "assistant_delta"); got != "cloud-concurrent-reply" {
		t.Fatalf("unexpected cloud reply: %q", got)
	}

	close(releaseLocal)
	resLocal := <-streamLocal.Done
	if resLocal.Err != nil || !hasEventType(resLocal.Events, "done") {
		t.Fatalf("local stream failed: %+v", resLocal)
	}

	if gotAuth := mockCloud.Requests()[0].AuthHeader; gotAuth != "Bearer "+cloudVal {
		t.Fatalf("expected cloud auth header Bearer %s, got %q", cloudVal, gotAuth)
	}

	ts2 := ts.Restart(t)
	cfgAfter, rawAfter := ts2.GetConfig(t, "")
	assertNoSecretLeak(t, "post-restart /api/config", rawAfter, cloudVal)
	if cfgAfter.MaxSteps != 10 {
		t.Fatalf("expected persisted max_steps 10 after restart, got %d", cfgAfter.MaxSteps)
	}
	detailLocal, _ := ts2.GetSession(t, sessLocal.ID)
	if detailLocal.ContextWindow != 48000 || len(detailLocal.Messages) != 2 {
		t.Fatalf("unexpected restored local session: %+v", detailLocal)
	}
}

func TestTier4_Scenario_InterruptedLongBashJobRecoveryAndCleanup(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	workdir := t.TempDir()
	marker := filepath.Join(workdir, "long_job_started")
	bigCmd := `i=1; while [ $i -le 2600 ]; do echo \"spill-line-$i-0123456789abcdefghijklmnopqrstuvwxyz0123456789\"; i=$((i+1)); done`

	mock.Enqueue(
		mockToolResp("job_1", "bash", `{"command":"touch long_job_started && sleep 30","timeout":30}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		mockToolResp("job_2", "bash", `{"command":"`+bigCmd+`","timeout":30}`, &UsageDTO{PromptTokens: 25, CompletionTokens: 10, TotalTokens: 35}),
		mockTextResp("spill recovery complete", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50}),
	)

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Tools = &ToolsConfigSpec{
		Bash: BashToolConfigSpec{
			DefaultTimeoutSec:  120,
			MaxTimeoutSec:      600,
			SpillRetentionDays: 7,
		},
	}
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: cfg})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream1 := StartChatStreamAsync(ctx, ts, sess.ID, "start long bash job")
	waitForFile(t, marker, 5*time.Second)

	chatStatus, _, _, _ := ChatStream(t, ts, sess.ID, "rejected concurrent chat")
	if chatStatus != http.StatusConflict {
		t.Fatalf("expected 409 on concurrent chat during bash, got %d", chatStatus)
	}
	compactStatus, _, _ := ts.DoJSON(t, http.MethodPost, "/api/sessions/"+sess.ID+"/compact", nil)
	if compactStatus != http.StatusConflict {
		t.Fatalf("expected 409 on concurrent compact during bash, got %d", compactStatus)
	}

	cancelResp := ts.CancelSession(t, sess.ID)
	if !cancelResp.Cancelled {
		t.Fatalf("expected cancelled=true for running bash job")
	}
	<-stream1.Done

	ev2 := ChatStreamMustSucceed(t, ts, sess.ID, "run big bash output")
	results := findEventsByType(ev2, "tool_result")
	if len(results) != 1 || !strings.Contains(results[0].Output, "Output truncated") {
		t.Fatalf("expected truncated bash spill result, got %+v", results)
	}
	spillFiles, err := filepath.Glob(filepath.Join(ts.GoruHome, "tmp", "bash", "goru-bash-*.log"))
	if err != nil || len(spillFiles) == 0 {
		t.Fatalf("expected bash spill log created, err=%v files=%v", err, spillFiles)
	}

	ts.DeleteSession(t, sess.ID)

	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	for _, sf := range spillFiles {
		if err := os.Chtimes(sf, oldTime, oldTime); err != nil {
			t.Fatalf("backdate spill file %s: %v", sf, err)
		}
	}

	ts2 := ts.Restart(t)
	getStatus, _, _ := ts2.DoRequest(t, http.MethodGet, "/api/sessions/"+sess.ID, nil, "")
	if getStatus != http.StatusNotFound {
		t.Fatalf("expected deleted session to remain 404 after restart, got %d", getStatus)
	}
	remainingSpills, _ := filepath.Glob(filepath.Join(ts2.GoruHome, "tmp", "bash", "goru-bash-*.log"))
	if len(remainingSpills) != 0 {
		t.Fatalf("expected aged spill logs pruned on restart, remaining=%v", remainingSpills)
	}
}

func TestTier4_Scenario_SessionLifecycleManagementAtScale(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	startedActive := make(chan struct{})
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		for _, m := range r.Messages {
			if m.Role == "user" && m.Content == "stream-until-deleted" {
				return MockResponse{
					ContentChunks:      []string{"holding..."},
					StartedCh:          startedActive,
					BlockUntilCanceled: true,
				}
			}
		}
		return mockTextResp("ok reply", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["alt"] = ModelConfigSpec{Provider: "mock", Model: "mock-alt"}
	ts := startServer(t, ServerOptions{Config: cfg})

	sessions := make([]SessionDetailResponse, 5)
	for i := 0; i < 5; i++ {
		model := "primary"
		if i%2 == 1 {
			model = "alt"
		}
		s, _ := ts.CreateSession(t, model)
		sessions[i] = s
		time.Sleep(10 * time.Millisecond)
	}

	ChatStreamMustSucceed(t, ts, sessions[0].ID, "first session chat")
	time.Sleep(10 * time.Millisecond)
	ChatStreamMustSucceed(t, ts, sessions[2].ID, "third session chat")
	time.Sleep(10 * time.Millisecond)
	ChatStreamMustSucceed(t, ts, sessions[1].ID, "second session chat")

	listBefore, _ := ts.ListSessions(t)
	if len(listBefore) != 5 {
		t.Fatalf("expected 5 sessions, got %d", len(listBefore))
	}
	if listBefore[0].ID != sessions[1].ID || listBefore[1].ID != sessions[2].ID || listBefore[2].ID != sessions[0].ID {
		t.Fatalf("expected updated_at desc top-3 [%s, %s, %s], got [%s, %s, %s]",
			sessions[1].ID, sessions[2].ID, sessions[0].ID,
			listBefore[0].ID, listBefore[1].ID, listBefore[2].ID)
	}

	_, _ = ts.PatchSession(t, sessions[0].ID, map[string]any{"title": "Alpha Renamed", "model": "alt"})
	_, _ = ts.PatchSession(t, sessions[2].ID, map[string]any{"title": "Gamma Renamed", "model": "primary"})

	ts.DeleteSession(t, sessions[3].ID)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	activeStream := StartChatStreamAsync(ctx, ts, sessions[4].ID, "stream-until-deleted")
	select {
	case <-startedActive:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for active stream on session 4")
	}
	ts.DeleteSession(t, sessions[4].ID)
	<-activeStream.Done

	ts2 := ts.Restart(t)
	surviving, _ := ts2.ListSessions(t)
	if len(surviving) != 3 {
		t.Fatalf("expected exactly 3 surviving sessions after restart, got %d: %+v", len(surviving), surviving)
	}

	byID := make(map[string]SessionSummaryResponse, len(surviving))
	for _, s := range surviving {
		byID[s.ID] = s
	}
	if byID[sessions[0].ID].Title != "Alpha Renamed" || byID[sessions[0].ID].Model != "alt" || byID[sessions[0].ID].MessageCount != 2 {
		t.Fatalf("unexpected surviving session 0: %+v", byID[sessions[0].ID])
	}
	if byID[sessions[1].ID].MessageCount != 2 || byID[sessions[1].ID].Model != "alt" {
		t.Fatalf("unexpected surviving session 1: %+v", byID[sessions[1].ID])
	}
	if byID[sessions[2].ID].Title != "Gamma Renamed" || byID[sessions[2].ID].Model != "primary" || byID[sessions[2].ID].MessageCount != 2 {
		t.Fatalf("unexpected surviving session 2: %+v", byID[sessions[2].ID])
	}

	jsonlFiles, err := filepath.Glob(filepath.Join(ts2.GoruHome, "sessions", "*.jsonl"))
	if err != nil || len(jsonlFiles) != 3 {
		t.Fatalf("expected 3 JSONL files on disk matching surviving sessions, err=%v files=%v", err, jsonlFiles)
	}
}

func TestTier4_Scenario_AgentFriendlyGuardrailEndToEndVerification(t *testing.T) {
	repoRoot := findRepoRoot(t)

	for _, target := range []string{"build", "test", "lint"} {
		res := runCmd(t, repoRoot, nil, "", 5*time.Minute, "make", target)
		if res.ExitCode != 0 {
			t.Fatalf("make %s failed (exit %d):\n%s", target, res.ExitCode, res.Combined)
		}
	}

	gorulintRes := runGorulintFixture(t, map[string]string{
		"internal/store/s.go":  "package store\n\nconst X = 1\n",
		"internal/server/s.go": "package server\n\n// bad comment\nimport \"goru/internal/store\"\n\ntype Bad struct {\n\tKey string `json:\"api_key\"`\n}\n\nvar _ = store.X\n",
	})
	assertGorulintRejects(t, "multi_rule_layer", gorulintRes, "arch/layer-imports")
	assertGorulintRejects(t, "multi_rule_comment", gorulintRes, "style/no-comments")
	assertGorulintRejects(t, "multi_rule_apikey", gorulintRes, "security/no-apikey-json-leak")

	goStaticDir := t.TempDir()
	writeFixtureFiles(t, goStaticDir, map[string]string{
		"go.mod": "module goruprobe\n\ngo 1.26\n",
		"probe/bug.go": `package probe

import "errors"

func fail() error { return errors.New("boom") }

func Run() { fail() }
`,
	})
	golangciRes := runCmd(t, goStaticDir, nil, "", 2*time.Minute, "golangci-lint", "run", "--config", filepath.Join(repoRoot, ".golangci.yml"), "./...")
	if golangciRes.ExitCode != 1 || !strings.Contains(golangciRes.Combined, "errcheck") {
		t.Fatalf("expected golangci-lint errcheck failure, exit=%d output:\n%s", golangciRes.ExitCode, golangciRes.Combined)
	}

	var iface, params, refs []string
	for i := 1; i <= 13; i++ {
		iface = append(iface, fmt.Sprintf("  p%d: string;", i))
		params = append(params, fmt.Sprintf("p%d", i))
		refs = append(refs, fmt.Sprintf("p%d", i))
	}
	badTSX := fmt.Sprintf(
		"// eslint-disable-next-line goru/no-direct-fetch\nimport { fetchConfig } from '../api/client';\ninterface P {\n%s\n}\nexport function Bad({ %s }: P) {\n  void fetchConfig;\n  void fetch('/api/config');\n  return <div>{[%s].join(',')}</div>;\n}\n",
		strings.Join(iface, "\n"),
		strings.Join(params, ", "),
		strings.Join(refs, ", "),
	)
	esRes, esParsed := runESLintStdin(t, "src/components/Bad.tsx", badTSX)
	assertESLintHasRules(
		t,
		"multi_rule_eslint",
		esRes,
		esParsed,
		"goru/no-comments",
		"goru/layer-boundaries",
		"goru/no-direct-fetch",
		"goru/max-component-props",
	)

	badCSS := ".probe-card {\n  /* stylelint-disable-next-line goru/no-raw-colors */\n  color: #112233;\n}\n"
	cssRes := runStylelintStdin(t, "src/styles/chat.css", badCSS)
	assertStylelintHasRules(t, "multi_rule_stylelint", cssRes, "goru/no-comments", "goru/no-raw-colors")
}
