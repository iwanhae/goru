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

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for marker file %s", path)
}

func TestTier2_Chat_EmptyOrWhitespaceMessageAndBadJSONReturn400(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	for _, msg := range []string{"", "   \n\t  "} {
		status, ct, _, body := ChatStream(t, ts, sess.ID, msg)
		if status != http.StatusBadRequest {
			t.Fatalf("expected 400 for blank message %q, got %d body=%s", msg, status, string(body))
		}
		if strings.Contains(ct, "text/event-stream") {
			t.Fatalf("expected non-SSE error response for blank message, got %q", ct)
		}
	}

	sBad, hdrBad, bodyBad := ts.DoRequest(t, http.MethodPost, "/api/sessions/"+sess.ID+"/chat", strings.NewReader("{bad"), "application/json")
	ctBad := hdrBad.Get("Content-Type")
	if sBad != http.StatusBadRequest || strings.Contains(ctBad, "text/event-stream") || strings.TrimSpace(string(bodyBad)) == "" {
		t.Fatalf("expected 400 plain-text error for bad JSON, got %d %q %q", sBad, ctBad, string(bodyBad))
	}
}

func TestTier2_Chat_ConcurrentChatOnSameSessionReturns409(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	release := make(chan struct{})
	mock.Enqueue(MockResponse{
		ContentChunks: []string{"first-turn-done"},
		StartedCh:     started,
		ReleaseCh:     release,
		Usage:         &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	})
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := StartChatStreamAsync(ctx, ts, sess.ID, "turn in flight")

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for first chat to start")
	}

	status2, ct2, _, body2 := ChatStream(t, ts, sess.ID, "conflicting chat")
	if status2 != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for concurrent chat, got %d body=%s", status2, string(body2))
	}
	if strings.Contains(ct2, "text/event-stream") {
		t.Fatalf("expected non-SSE 409 response, got %q", ct2)
	}

	close(release)
	res1 := <-first.Done
	if res1.Err != nil || res1.Status != http.StatusOK || !hasEventType(res1.Events, "done") {
		t.Fatalf("first chat failed: err=%v status=%d events=%+v", res1.Err, res1.Status, res1.Events)
	}
}

func TestTier2_Chat_CancelIdleSessionReturnsCancelledFalse(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	out := ts.CancelSession(t, sess.ID)
	if out.Cancelled {
		t.Fatalf("expected cancelled=false on idle session")
	}
}

func TestTier2_Chat_MaxStepsCapHaltsLoopCleanly(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if len(r.Tools) == 0 {
			return mockTextResp("final text without tools", &UsageDTO{PromptTokens: 20, CompletionTokens: 8, TotalTokens: 28})
		}
		return mockToolResp("call_loop", "read", `{"path":"a.txt"}`, &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23})
	})

	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "a.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.MaxSteps = 2
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: cfg})

	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "keep calling tools")

	steps := findEventsByType(events, "step_start")
	if len(steps) != 2 {
		t.Fatalf("expected exactly 2 steps with max_steps=2, got %d", len(steps))
	}
	reqs := mock.Requests()
	if len(reqs) != 2 || len(reqs[1].Tools) != 0 {
		t.Fatalf("expected 2 requests with tools omitted on final step, got count=%d step2Tools=%d", len(reqs), len(reqs[1].Tools))
	}
}

func TestTier2_Chat_UpstreamHTTPError500EmitsSSEErrorEvent(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		MockResponse{StatusCode: http.StatusInternalServerError, ErrorBody: `{"error":{"message":"backend exploded"}}`},
		mockTextResp("recovered turn", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	status, ct, events, _ := ChatStream(t, ts, sess.ID, "trigger 500")
	if status != http.StatusOK || !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected 200 SSE carrying error event, got %d %q", status, ct)
	}
	errEvents := findEventsByType(events, "error")
	if len(errEvents) == 0 || !strings.Contains(errEvents[0].Error, "500") {
		t.Fatalf("expected SSE error mentioning 500, got %+v", events)
	}

	ev2 := ChatStreamMustSucceed(t, ts, sess.ID, "follow up after 500")
	if got := collectEventText(ev2, "assistant_delta"); got != "recovered turn" {
		t.Fatalf("expected recovered turn after lock release, got %q", got)
	}
}

func TestTier2_Chat_DeleteWhileRunningCancelsAndRemoves(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	mock.Enqueue(MockResponse{
		ContentChunks:      []string{"working..."},
		StartedCh:          started,
		BlockUntilCanceled: true,
	})
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "delete while running")

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for running chat")
	}

	ts.DeleteSession(t, sess.ID)
	<-stream.Done

	status, _, _ := ts.DoRequest(t, http.MethodGet, "/api/sessions/"+sess.ID, nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 after deleting running session, got %d", status)
	}
	jsonlPath := filepath.Join(ts.GoruHome, "sessions", sess.ID+".jsonl")
	if _, err := os.Stat(jsonlPath); !os.IsNotExist(err) {
		t.Fatalf("expected deleted running session JSONL removed, err=%v", err)
	}
}

func TestTier2_Tools_ReadMissingFileAndBadArgsReturnToolError(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockToolResp("r_miss", "read", `{"path":"does_not_exist.txt"}`, &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23}),
		mockToolResp("r_empty", "read", `{"path":""}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 8, TotalTokens: 28}),
		mockTextResp("handled read errors", &UsageDTO{PromptTokens: 25, CompletionTokens: 8, TotalTokens: 33}),
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	events := ChatStreamMustSucceed(t, ts, sess.ID, "read bad paths")
	results := findEventsByType(events, "tool_result")
	if len(results) != 2 || !results[0].IsError || !results[1].IsError {
		t.Fatalf("expected 2 is_error=true tool_result events, got %+v", results)
	}
}

func TestTier2_Tools_EditNotFoundAndAmbiguousMatchReturnToolError(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockToolResp("e_miss", "edit", `{"path":"dup.txt","old_text":"absent","new_text":"x"}`, &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23}),
		mockToolResp("e_amb", "edit", `{"path":"dup.txt","old_text":"repeat","new_text":"x","replace_all":false}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 8, TotalTokens: 28}),
		mockTextResp("handled edit errors", &UsageDTO{PromptTokens: 25, CompletionTokens: 8, TotalTokens: 33}),
	)

	workdir := t.TempDir()
	orig := "repeat one\nrepeat two\n"
	target := filepath.Join(workdir, "dup.txt")
	if err := os.WriteFile(target, []byte(orig), 0o600); err != nil {
		t.Fatalf("write dup.txt: %v", err)
	}
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	events := ChatStreamMustSucceed(t, ts, sess.ID, "try bad edits")
	results := findEventsByType(events, "tool_result")
	if len(results) != 2 || !results[0].IsError || !results[1].IsError {
		t.Fatalf("expected 2 edit errors, got %+v", results)
	}
	after, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read dup.txt: %v", err)
	}
	if string(after) != orig {
		t.Fatalf("failed edit modified file: got %q", string(after))
	}
}

func TestTier2_Tools_BashTimeoutAndCancelKillProcessGroup(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	workdir := t.TempDir()
	marker := filepath.Join(workdir, "bash_cancel_ready")

	mock.Enqueue(
		mockToolResp("b_timeout", "bash", `{"command":"echo $$ > bash_timeout_shell.pid; sleep 30 & echo $! > bash_timeout.pid; wait","timeout":1}`, &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23}),
		mockTextResp("timeout handled", &UsageDTO{PromptTokens: 25, CompletionTokens: 8, TotalTokens: 33}),
		mockToolResp("b_cancel", "bash", `{"command":"sleep 30 & echo $! > bash_cancel.pid; echo $$ > bash_cancel_shell.pid; touch bash_cancel_ready; wait","timeout":30}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 8, TotalTokens: 38}),
		mockTextResp("after bash cancel", &UsageDTO{PromptTokens: 35, CompletionTokens: 8, TotalTokens: 43}),
	)

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	t0 := time.Now()
	events1 := ChatStreamMustSucceed(t, ts, sess.ID, "run timed out bash")
	if time.Since(t0) > 10*time.Second {
		t.Fatalf("bash timeout=1 took too long: %v", time.Since(t0))
	}
	res1 := findEventsByType(events1, "tool_result")
	if len(res1) != 1 || !res1[0].IsError || !strings.Contains(strings.ToLower(res1[0].Output), "timed out") {
		t.Fatalf("expected bash timeout tool_result error, got %+v", res1)
	}
	timeoutShellPID := waitForPIDFile(t, filepath.Join(workdir, "bash_timeout_shell.pid"), time.Second)
	timeoutChildPID := waitForPIDFile(t, filepath.Join(workdir, "bash_timeout.pid"), time.Second)
	waitForProcessGone(t, "timed-out bash shell", timeoutShellPID, 5*time.Second)
	waitForProcessGone(t, "timed-out bash child", timeoutChildPID, 5*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream2 := StartChatStreamAsync(ctx, ts, sess.ID, "run cancellable bash")
	waitForFile(t, marker, 5*time.Second)
	cancelShellPID := waitForPIDFile(t, filepath.Join(workdir, "bash_cancel_shell.pid"), time.Second)
	cancelChildPID := waitForPIDFile(t, filepath.Join(workdir, "bash_cancel.pid"), time.Second)

	c0 := time.Now()
	cancelResp := ts.CancelSession(t, sess.ID)
	if !cancelResp.Cancelled {
		t.Fatalf("expected cancelled=true during bash execution")
	}
	<-stream2.Done
	if time.Since(c0) > 5*time.Second {
		t.Fatalf("cancelling bash tool took too long: %v", time.Since(c0))
	}
	waitForProcessGone(t, "cancelled bash shell", cancelShellPID, 5*time.Second)
	waitForProcessGone(t, "cancelled bash child", cancelChildPID, 5*time.Second)
}

func TestTier2_Tools_BashLargeOutputSpillsAndTruncates(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cmdStr := `i=1; while [ $i -le 2600 ]; do echo \"line-$i-0123456789abcdefghijklmnopqrstuvwxyz0123456789\"; i=$((i+1)); done`
	mock.Enqueue(
		mockToolResp("b_big", "bash", `{"command":"`+cmdStr+`","timeout":30}`, &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23}),
		mockTextResp("big output handled", &UsageDTO{PromptTokens: 25, CompletionTokens: 8, TotalTokens: 33}),
	)

	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "generate large output")

	results := findEventsByType(events, "tool_result")
	if len(results) != 1 || results[0].IsError {
		t.Fatalf("expected 1 non-error bash result, got %+v", results)
	}
	if !strings.Contains(results[0].Output, "Output truncated") || !strings.Contains(results[0].Output, "Full output saved to") {
		t.Fatalf("expected spill truncation header in tool_result, got prefix:\n%.300s", results[0].Output)
	}

	matches, err := filepath.Glob(filepath.Join(ts.GoruHome, "tmp", "bash", "goru-bash-*.log"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("expected bash spill log under GORU_HOME/tmp/bash, glob err=%v matches=%v", err, matches)
	}
}

func TestTier2_Tools_UnknownToolCallReturnsErrorWithoutCrash(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockToolResp("u1", "nonexistent_tool", `{"x":1}`, &UsageDTO{PromptTokens: 15, CompletionTokens: 8, TotalTokens: 23}),
		mockTextResp("recovered from unknown tool", &UsageDTO{PromptTokens: 25, CompletionTokens: 8, TotalTokens: 33}),
	)

	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "call unknown tool")

	results := findEventsByType(events, "tool_result")
	if len(results) != 1 || !results[0].IsError || !strings.Contains(results[0].Output, "unknown tool") {
		t.Fatalf("expected unknown tool error result, got %+v", results)
	}
	if got := collectEventText(events, "assistant_delta"); got != "recovered from unknown tool" {
		t.Fatalf("expected clean completion after unknown tool, got %q", got)
	}
}

func TestTier2_Tools_RGNotRegisteredWhenAbsentFromPATH(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	emptyPathDir := t.TempDir()
	ts := startServer(t, ServerOptions{
		Config:       defaultMockConfig(mock.BaseURL()),
		OverridePATH: emptyPathDir,
	})

	cfg, _ := ts.GetConfig(t, "")
	toolSet := make(map[string]bool, len(cfg.Tools))
	for _, name := range cfg.Tools {
		toolSet[name] = true
	}
	if toolSet["rg"] {
		t.Fatalf("expected rg omitted when absent from PATH, got tools=%v", cfg.Tools)
	}
	for _, req := range []string{"read", "write", "edit", "bash"} {
		if !toolSet[req] {
			t.Fatalf("expected core tool %q registered, got tools=%v", req, cfg.Tools)
		}
	}
}

func TestTier2_Compaction_EmptySessionReturns400NothingToCompact(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	status, _, body := ts.DoJSON(t, http.MethodPost, "/api/sessions/"+sess.ID+"/compact", nil)
	if status != http.StatusBadRequest || strings.TrimSpace(string(body)) == "" {
		t.Fatalf("expected 400 on compacting empty session, got %d %q", status, string(body))
	}
}

func TestTier2_Compaction_CompactWhileChatRunningReturns409(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	release := make(chan struct{})
	mock.Enqueue(
		mockTextResp("turn 1 "+strings.Repeat("x", 120), &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		MockResponse{
			ContentChunks: []string{"turn 2 running"},
			StartedCh:     started,
			ReleaseCh:     release,
			Usage:         &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40},
		},
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("a", 120))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	running := StartChatStreamAsync(ctx, ts, sess.ID, "turn 2")

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for running chat")
	}

	status, _, body := ts.DoJSON(t, http.MethodPost, "/api/sessions/"+sess.ID+"/compact", nil)
	if status != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on /compact during active chat, got %d body=%s", status, string(body))
	}

	close(release)
	res := <-running.Done
	if res.Err != nil || !hasEventType(res.Events, "done") {
		t.Fatalf("running chat did not complete cleanly: %+v", res)
	}
}

func TestTier2_Compaction_MalformedJSONBodyReturns400(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("ok", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}))
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "seed message")

	status, _, body := ts.DoRequest(t, http.MethodPost, "/api/sessions/"+sess.ID+"/compact", strings.NewReader("{bad"), "application/json")
	if status != http.StatusBadRequest || strings.TrimSpace(string(body)) == "" {
		t.Fatalf("expected 400 for malformed compact JSON, got %d %q", status, string(body))
	}
}

func TestTier2_Compaction_RateLimit429NotMisclassifiedAsOverflow(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	callNum := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("UNEXPECTED_COMPACTION", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
		}
		callNum++
		if callNum == 1 {
			return mockTextResp("turn 1 "+strings.Repeat("a", 150), &UsageDTO{PromptTokens: 30, CompletionTokens: 15, TotalTokens: 45})
		}
		return MockResponse{
			StatusCode: http.StatusTooManyRequests,
			ErrorBody:  `{"error":{"message":"rate limit exceeded: context length quota"}}`,
		}
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 20
	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("u", 150))

	status, _, events, _ := ChatStream(t, ts, sess.ID, "turn 2 hits 429")
	if status != http.StatusOK {
		t.Fatalf("expected 200 SSE stream, got %d", status)
	}
	if hasEventType(events, "compaction_start") || hasEventType(events, "compaction_end") {
		t.Fatalf("429 rate limit was misclassified as context overflow: %+v", events)
	}
	if !hasEventType(events, "error") {
		t.Fatalf("expected SSE error event on 429, got %+v", events)
	}
}

func TestTier2_Compaction_DisabledSkipsAutoCompaction(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("SHOULD_NOT_HAPPEN", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
		}
		return mockTextResp("reply "+strings.Repeat("r", 300), &UsageDTO{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850})
	})

	disabled := false
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["primary"] = ModelConfigSpec{Provider: "mock", Model: "mock-primary", ContextWindow: 1000}
	cfg.Agent.Compaction = &CompactionConfigSpec{
		Enabled:          &disabled,
		ReserveTokens:    200,
		KeepRecentTokens: 50,
	}

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn1 "+strings.Repeat("u", 300))
	events2 := ChatStreamMustSucceed(t, ts, sess.ID, "turn2 "+strings.Repeat("v", 300))

	if hasEventType(events2, "compaction_start") || hasEventType(events2, "compaction_end") {
		t.Fatalf("expected no auto-compaction when disabled, got %+v", events2)
	}
	detail, _ := ts.GetSession(t, sess.ID)
	if len(detail.Compactions) != 0 {
		t.Fatalf("expected 0 compactions when disabled, got %+v", detail.Compactions)
	}
}

func TestTier2_Compaction_DisabledOverflowFailsTheTurnWithoutRecovery(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	chatCalls := 0
	compactionCalls := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			compactionCalls++
			return mockTextResp("MANUAL_SUMMARY_WHILE_DISABLED", &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		}
		chatCalls++
		if chatCalls == 2 {
			return MockResponse{
				StatusCode: http.StatusBadRequest,
				ErrorBody:  `{"error":{"message":"This model's maximum context length is 4096 tokens","code":"context_length_exceeded"}}`,
			}
		}
		return mockTextResp("reply "+strings.Repeat("r", 300), &UsageDTO{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850})
	})

	disabled := false
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["primary"] = ModelConfigSpec{Provider: "mock", Model: "mock-primary", ContextWindow: 1000}
	cfg.Agent.Compaction = &CompactionConfigSpec{
		Enabled:          &disabled,
		ReserveTokens:    200,
		KeepRecentTokens: 50,
	}

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn1 "+strings.Repeat("u", 300))

	status, _, events, _ := ChatStream(t, ts, sess.ID, "turn2 overflows "+strings.Repeat("v", 300))
	if status != http.StatusOK {
		t.Fatalf("expected 200 SSE stream, got %d", status)
	}
	if hasEventType(events, "compaction_start") || hasEventType(events, "compaction_end") {
		t.Fatalf("overflow recovery must not run while compaction is disabled, got %+v", events)
	}
	errEvents := findEventsByType(events, "error")
	if len(errEvents) != 1 || !strings.Contains(errEvents[0].Error, "context_length_exceeded") || hasEventType(events, "done") {
		t.Fatalf("the overflow error must end the turn, got %+v", events)
	}
	if got, want := eventTypeNames(events), "step_start,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if compactionCalls != 0 || chatCalls != 2 {
		t.Fatalf("a disabled compaction must neither summarize nor retry, got %d compaction and %d chat calls", compactionCalls, chatCalls)
	}

	entry, _ := ts.CompactSession(t, sess.ID, "")
	if entry.Trigger != "manual" || !strings.Contains(entry.Summary, "MANUAL_SUMMARY_WHILE_DISABLED") {
		t.Fatalf("a manual compaction must keep working while disabled, got %+v", entry)
	}
	if compactionCalls != 1 {
		t.Fatalf("expected exactly the manual summarization call, got %d", compactionCalls)
	}

	after := ChatStreamMustSucceed(t, ts, sess.ID, "turn3 after the manual compaction")
	if hasEventType(after, "compaction_start") {
		t.Fatalf("auto compaction must stay disabled, got %+v", after)
	}
	detail, _ := ts.GetSession(t, sess.ID)
	if len(detail.Compactions) != 1 || detail.Compactions[0].Trigger != "manual" {
		t.Fatalf("expected only the manual compaction on disk, got %+v", detail.Compactions)
	}
}

func TestTier2_Compaction_IterativeCompactionMergesPreviousSummary(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	compactCalls := 0
	var secondCompactUserPrompt string
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			compactCalls++
			if compactCalls == 1 {
				return mockTextResp("ITER_SUMMARY_ONE", &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
			}
			if len(r.Messages) > 1 {
				secondCompactUserPrompt = r.Messages[1].Content
			}
			return mockTextResp("ITER_SUMMARY_TWO", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		}
		return mockTextResp("reply "+strings.Repeat("r", 150), &UsageDTO{PromptTokens: 40, CompletionTokens: 20, TotalTokens: 60})
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 20
	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "")

	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("a", 150))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 "+strings.Repeat("b", 150))
	c1, _ := ts.CompactSession(t, sess.ID, "")
	if !strings.Contains(c1.Summary, "ITER_SUMMARY_ONE") {
		t.Fatalf("unexpected first compaction summary: %q", c1.Summary)
	}

	ChatStreamMustSucceed(t, ts, sess.ID, "turn 3 "+strings.Repeat("c", 150))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 4 "+strings.Repeat("d", 150))
	c2, _ := ts.CompactSession(t, sess.ID, "")
	if !strings.Contains(c2.Summary, "ITER_SUMMARY_TWO") {
		t.Fatalf("unexpected second compaction summary: %q", c2.Summary)
	}
	if !strings.Contains(secondCompactUserPrompt, "<previous-summary>") || !strings.Contains(secondCompactUserPrompt, "ITER_SUMMARY_ONE") {
		t.Fatalf("expected previous summary passed into iterative compaction, got:\n%s", secondCompactUserPrompt)
	}

	detail, _ := ts.GetSession(t, sess.ID)
	if len(detail.Compactions) != 2 {
		t.Fatalf("expected 2 stored compaction entries, got %d", len(detail.Compactions))
	}
}
