//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTier1_Tools_WriteAndReadFileAndDirectory(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockToolResp("call_w1", "write", `{"path":"nested/dir/hello.txt","content":"alpha\nbeta\ngamma\ndelta\n"}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		mockToolResp("call_r1", "read", `{"path":"nested/dir/hello.txt","offset":2,"limit":2}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40}),
		mockToolResp("call_r2", "read", `{"path":"nested"}`, &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50}),
		mockTextResp("write and read done", &UsageDTO{PromptTokens: 50, CompletionTokens: 8, TotalTokens: 58}),
	)

	workdir := t.TempDir()
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "write and inspect files")

	results := findEventsByType(events, "tool_result")
	if len(results) != 3 {
		t.Fatalf("expected 3 tool_result events, got %d: %+v", len(results), results)
	}
	if results[0].IsError || !strings.Contains(results[0].Output, "Wrote") {
		t.Fatalf("unexpected write result: %+v", results[0])
	}
	if results[1].IsError || !strings.Contains(results[1].Output, "2: beta") || !strings.Contains(results[1].Output, "3: gamma") {
		t.Fatalf("unexpected file read slice result: %+v", results[1])
	}
	if results[2].IsError || !strings.Contains(results[2].Output, "dir/") {
		t.Fatalf("unexpected directory read result: %+v", results[2])
	}

	diskContent, err := os.ReadFile(filepath.Join(workdir, "nested", "dir", "hello.txt"))
	if err != nil {
		t.Fatalf("read written file from disk: %v", err)
	}
	if string(diskContent) != "alpha\nbeta\ngamma\ndelta\n" {
		t.Fatalf("unexpected disk content: %q", string(diskContent))
	}
}

func TestTier1_Tools_EditSingleAndReplaceAll(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockToolResp("call_e1", "edit", `{"path":"code.txt","old_text":"unique_old","new_text":"unique_new"}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		mockToolResp("call_e2", "edit", `{"path":"code.txt","old_text":"dup","new_text":"replaced","replace_all":true}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40}),
		mockTextResp("edits complete", &UsageDTO{PromptTokens: 40, CompletionTokens: 6, TotalTokens: 46}),
	)

	workdir := t.TempDir()
	target := filepath.Join(workdir, "code.txt")
	if err := os.WriteFile(target, []byte("unique_old\ndup one\ndup two\n"), 0o600); err != nil {
		t.Fatalf("write code.txt: %v", err)
	}

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "edit code.txt")

	results := findEventsByType(events, "tool_result")
	if len(results) != 2 || results[0].IsError || results[1].IsError {
		t.Fatalf("expected 2 non-error edit results, got %+v", results)
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read edited file: %v", err)
	}
	want := "unique_new\nreplaced one\nreplaced two\n"
	if string(raw) != want {
		t.Fatalf("expected %q, got %q", want, string(raw))
	}
}

func TestTier1_Tools_BashExecutesAndStreamsOutputDelta(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	workdir := t.TempDir()
	gate := filepath.Join(workdir, "continue-second-chunk")
	command := `echo chunk-one; i=0; while [ ! -f continue-second-chunk ] && [ "$i" -lt 100 ]; do sleep 0.05; i=$((i+1)); done; if [ "$i" -ge 100 ]; then touch stream_timed_out; fi; echo chunk-two`
	args, err := json.Marshal(map[string]any{"command": command, "timeout": 10})
	if err != nil {
		t.Fatalf("marshal bash args: %v", err)
	}
	mock.Enqueue(
		mockToolResp("call_b1", "bash", string(args), &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		mockTextResp("bash completed", &UsageDTO{PromptTokens: 35, CompletionTokens: 8, TotalTokens: 43}),
	)

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.BaseURL+"/api/sessions/"+sess.ID+"/chat", strings.NewReader(`{"message":"run streaming bash"}`))
	if err != nil {
		t.Fatalf("create chat request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := ts.Client.Do(req)
	if err != nil {
		t.Fatalf("execute chat request: %v", err)
	}
	defer closeQuietly(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 SSE chat, got %d", resp.StatusCode)
	}
	var events []AgentEventDTO
	gateWritten := false
	deltaBeforeCompletion := false
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev AgentEventDTO
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("decode SSE event %q: %v", line, err)
		}
		if !gateWritten && ev.Type == "tool_output_delta" && strings.Contains(ev.Output, "chunk-one") {
			if !hasEventType(events, "tool_result") && !hasEventType(events, "done") {
				deltaBeforeCompletion = true
			}
			gateWritten = true
			if err := os.WriteFile(gate, []byte("continue"), 0o600); err != nil {
				t.Fatalf("write stream gate: %v", err)
			}
		}
		events = append(events, ev)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan SSE stream: %v", err)
	}
	if !gateWritten || !deltaBeforeCompletion {
		t.Fatalf("expected chunk-one tool_output_delta before the command could finish, got gateWritten=%v beforeCompletion=%v events=%+v", gateWritten, deltaBeforeCompletion, events)
	}
	if _, err := os.Stat(filepath.Join(workdir, "stream_timed_out")); !os.IsNotExist(err) {
		t.Fatalf("the first delta arrived only after the command's wait timed out, stat err=%v", err)
	}
	if !hasEventType(events, "done") {
		t.Fatalf("expected done event in stream, got events=%+v", events)
	}

	deltas := findEventsByType(events, "tool_output_delta")
	if len(deltas) == 0 {
		t.Fatalf("expected at least one tool_output_delta event from bash")
	}
	var deltaOut strings.Builder
	for _, d := range deltas {
		deltaOut.WriteString(d.Output)
	}
	if !strings.Contains(deltaOut.String(), "chunk-one") || !strings.Contains(deltaOut.String(), "chunk-two") {
		t.Fatalf("expected both chunks in tool_output_delta, got %q", deltaOut.String())
	}

	results := findEventsByType(events, "tool_result")
	if len(results) != 1 || results[0].IsError || !strings.Contains(results[0].Output, "chunk-two") {
		t.Fatalf("unexpected bash tool_result: %+v", results)
	}
}

func TestTier1_Tools_MissingProviderToolCallIDGetsGeneratedID(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		MockResponse{
			ToolCalls: []MockToolCall{{Name: "write", Arguments: `{"path":"no_id.txt","content":"from omitted id"}`, OmitID: true}},
			Usage:     &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
		},
		mockTextResp("omitted id handled", &UsageDTO{PromptTokens: 35, CompletionTokens: 8, TotalTokens: 43}),
	)
	workdir := t.TempDir()
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	events := ChatStreamMustSucceed(t, ts, sess.ID, "run a tool call without an id")
	calls := findEventsByType(events, "tool_call")
	if len(calls) != 1 || calls[0].ToolCallID != "call_1_1" {
		t.Fatalf("expected the missing tool call id to be filled as call_1_1, got %+v", calls)
	}
	results := findEventsByType(events, "tool_result")
	if len(results) != 1 || results[0].IsError || results[0].ToolCallID != "call_1_1" || results[0].ToolName != "write" {
		t.Fatalf("expected the tool result to pair with call_1_1, got %+v", results)
	}
	if data, err := os.ReadFile(filepath.Join(workdir, "no_id.txt")); err != nil || string(data) != "from omitted id" {
		t.Fatalf("expected the tool call to run despite the omitted id, got %q err=%v", data, err)
	}
	detail, _ := ts.GetSession(t, sess.ID)
	assertToolRecordsPaired(t, detail)
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected two provider requests, got %d", len(reqs))
	}
	replayCall := false
	replayResult := false
	for _, m := range reqs[1].Messages {
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && m.ToolCalls[0].ID == "call_1_1" {
			replayCall = true
		}
		if m.Role == "tool" && m.ToolCallID == "call_1_1" {
			replayResult = true
		}
	}
	if !replayCall || !replayResult {
		t.Fatalf("expected the replay request to carry the generated id on call and result, got %+v", reqs[1].Messages)
	}
}

func assertToolRecordsPaired(t *testing.T, detail SessionDetailResponse) {
	t.Helper()
	var callIDs []string
	for _, m := range detail.Messages {
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				if tc.ID == "" {
					t.Fatalf("persisted tool call has an empty id: %+v", m)
				}
				callIDs = append(callIDs, tc.ID)
			}
		}
		if m.Role == "tool" {
			matched := false
			for _, id := range callIDs {
				if id == m.ToolCallID {
					matched = true
				}
			}
			if !matched {
				t.Fatalf("persisted tool result %q pairs with no call in %+v", m.ToolCallID, detail.Messages)
			}
		}
	}
	if len(callIDs) != 1 {
		t.Fatalf("expected exactly one persisted tool call, got %v", callIDs)
	}
}

func TestTier1_Tools_RipgrepSearchesWorkdir(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockToolResp("call_rg1", "rg", `{"pattern":"NEEDLE_TOKEN","glob":"*.go"}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30}),
		mockTextResp("found match", &UsageDTO{PromptTokens: 35, CompletionTokens: 8, TotalTokens: 43}),
	)

	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "match.go"), []byte("package demo\nconst Key = \"NEEDLE_TOKEN\"\n"), 0o600); err != nil {
		t.Fatalf("write match.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workdir, "ignore.txt"), []byte("NEEDLE_TOKEN\n"), 0o600); err != nil {
		t.Fatalf("write ignore.txt: %v", err)
	}

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "search for needle")

	results := findEventsByType(events, "tool_result")
	if len(results) != 1 || results[0].IsError {
		t.Fatalf("unexpected rg result: %+v", results)
	}
	if !strings.Contains(results[0].Output, "match.go") || !strings.Contains(results[0].Output, "NEEDLE_TOKEN") {
		t.Fatalf("expected match.go hit in rg output, got %q", results[0].Output)
	}
	if strings.Contains(results[0].Output, "ignore.txt") {
		t.Fatalf("expected *.go glob to exclude ignore.txt, got %q", results[0].Output)
	}
}

func TestTier1_Tools_SystemPromptInjectsGlobalAndProjectAgentsMD(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("ack", &UsageDTO{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25}))

	goruHome := t.TempDir()
	repoDir := t.TempDir()
	subDir := filepath.Join(repoDir, "services", "api")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o750); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.MkdirAll(subDir, 0o750); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(goruHome, "AGENTS.md"), []byte("GLOBAL_GUIDE_MARKER\n"), 0o600); err != nil {
		t.Fatalf("write global AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "AGENTS.md"), []byte("ROOT_REPO_MARKER\n"), 0o600); err != nil {
		t.Fatalf("write root AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("SUBDIR_API_MARKER\n"), 0o600); err != nil {
		t.Fatalf("write subdir AGENTS.md: %v", err)
	}

	ts := startServer(t, ServerOptions{
		GoruHome: goruHome,
		Workdir:  subDir,
		Config:   defaultMockConfig(mock.BaseURL()),
	})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "hello prompt")

	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	sys := reqs[0].SystemPrompt()
	idxGlobal := strings.Index(sys, "GLOBAL_GUIDE_MARKER")
	idxRoot := strings.Index(sys, "ROOT_REPO_MARKER")
	idxSub := strings.Index(sys, "SUBDIR_API_MARKER")
	if idxGlobal < 0 || idxRoot < 0 || idxSub < 0 {
		t.Fatalf("expected all AGENTS.md markers in system prompt, got:\n%s", sys)
	}
	if idxGlobal >= idxRoot || idxRoot >= idxSub {
		t.Fatalf("expected global -> root -> subdir ordering, indices=%d,%d,%d", idxGlobal, idxRoot, idxSub)
	}
	if !strings.Contains(sys, "<project_context>") || !strings.Contains(sys, "<environment>") || !strings.Contains(sys, "Git repository: yes") {
		t.Fatalf("expected project_context and git environment metadata in system prompt:\n%s", sys)
	}
}

func TestTier1_Tools_SystemPromptOverridesAndAddendum(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("ok", &UsageDTO{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25}))

	goruHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(goruHome, "SYSTEM.md"), []byte("CUSTOM_SYSTEM_BASE_PROMPT"), 0o600); err != nil {
		t.Fatalf("write SYSTEM.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(goruHome, "APPEND_SYSTEM.md"), []byte("FILE_ADDENDUM_RULE"), 0o600); err != nil {
		t.Fatalf("write APPEND_SYSTEM.md: %v", err)
	}

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.AppendSystemPrompt = "CONFIG_ADDENDUM_RULE"

	ts := startServer(t, ServerOptions{GoruHome: goruHome, Config: cfg})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "check prompt")

	sys := mock.Requests()[0].SystemPrompt()
	if !strings.Contains(sys, "CUSTOM_SYSTEM_BASE_PROMPT") {
		t.Fatalf("expected SYSTEM.md base prompt override, got:\n%s", sys)
	}
	if !strings.Contains(sys, "<addendum>") || !strings.Contains(sys, "FILE_ADDENDUM_RULE") || !strings.Contains(sys, "CONFIG_ADDENDUM_RULE") {
		t.Fatalf("expected both addendum rules in system prompt:\n%s", sys)
	}
}

func TestTier1_Compaction_ManualCompactAndCheckpointActiveHistory(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	var seenCompactPrompt string
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			if len(r.Messages) > 1 {
				seenCompactPrompt = r.Messages[1].Content
			}
			return mockTextResp("SUMMARY_CHECKPOINT_AUTH_V1", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		}
		return mockTextResp("turn reply "+strings.Repeat("x", 80), &UsageDTO{PromptTokens: 50, CompletionTokens: 25, TotalTokens: 75})
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 20
	ts := startServer(t, ServerOptions{Config: cfg})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 auth middleware discussion "+strings.Repeat("a", 120))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 token validation details "+strings.Repeat("b", 120))

	entry, _ := ts.CompactSession(t, sess.ID, "focus on auth")
	if entry.Trigger != "manual" {
		t.Fatalf("expected trigger manual, got %q", entry.Trigger)
	}
	if !strings.Contains(entry.Summary, "SUMMARY_CHECKPOINT_AUTH_V1") {
		t.Fatalf("unexpected compaction summary: %q", entry.Summary)
	}
	if !strings.Contains(seenCompactPrompt, "focus on auth") {
		t.Fatalf("expected custom instructions forwarded to compaction LLM, got:\n%s", seenCompactPrompt)
	}

	detail, _ := ts.GetSession(t, sess.ID)
	if len(detail.Messages) != 4 {
		t.Fatalf("expected non-destructive raw messages (4), got %d", len(detail.Messages))
	}
	if len(detail.Compactions) != 1 || detail.Compactions[0].ID != entry.ID {
		t.Fatalf("expected 1 persisted compaction entry, got %+v", detail.Compactions)
	}

	mock.ResetRequests()
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 3 after compaction")
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 chat request after manual compact, got %d", len(reqs))
	}
	foundCheckpoint := false
	for _, m := range reqs[0].Messages {
		if m.Role == "user" && strings.Contains(m.Content, "SUMMARY_CHECKPOINT_AUTH_V1") {
			foundCheckpoint = true
		}
	}
	if !foundCheckpoint {
		t.Fatalf("expected compacted summary checkpoint injected into active history: %+v", reqs[0].Messages)
	}
}

func TestTier1_Compaction_AutoTriggeredAtReserveThreshold(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("AUTO_SUMMARY_V1", &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		}
		return mockTextResp("reply "+strings.Repeat("r", 300), &UsageDTO{PromptTokens: 500, CompletionTokens: 350, TotalTokens: 850})
	})

	enabled := true
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["primary"] = ModelConfigSpec{Provider: "mock", Model: "mock-primary", ContextWindow: 1000}
	cfg.Agent.Compaction = &CompactionConfigSpec{
		Enabled:          &enabled,
		ReserveTokens:    200,
		KeepRecentTokens: 50,
	}

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn1 "+strings.Repeat("u", 300))

	events2 := ChatStreamMustSucceed(t, ts, sess.ID, "turn2 "+strings.Repeat("v", 300))
	starts := findEventsByType(events2, "compaction_start")
	ends := findEventsByType(events2, "compaction_end")
	if len(starts) != 1 || starts[0].Trigger != "auto" {
		t.Fatalf("expected 1 auto compaction_start, got %+v", starts)
	}
	if len(ends) != 1 || ends[0].Trigger != "auto" || ends[0].Compaction == nil || !strings.Contains(ends[0].Compaction.Summary, "AUTO_SUMMARY_V1") {
		t.Fatalf("expected 1 auto compaction_end with summary, got %+v", ends)
	}

	detail, _ := ts.GetSession(t, sess.ID)
	if len(detail.Compactions) != 1 || detail.Compactions[0].Trigger != "auto" {
		t.Fatalf("expected persisted auto compaction, got %+v", detail.Compactions)
	}
}

func TestTier1_Compaction_OverflowRecoveryRetriesAndSucceeds(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	chatCount := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("OVERFLOW_RECOVERY_SUMMARY", &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		}
		chatCount++
		switch chatCount {
		case 1:
			return mockTextResp("turn1 answer "+strings.Repeat("a", 200), &UsageDTO{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150})
		case 2:
			return MockResponse{
				StatusCode: http.StatusBadRequest,
				ErrorBody:  `{"error":{"message":"This model's maximum context length is 4096 tokens","code":"context_length_exceeded"}}`,
			}
		default:
			return mockTextResp("recovered after overflow", &UsageDTO{PromptTokens: 80, CompletionTokens: 20, TotalTokens: 100})
		}
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 20
	ts := startServer(t, ServerOptions{Config: cfg})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "first turn "+strings.Repeat("x", 200))

	events := ChatStreamMustSucceed(t, ts, sess.ID, "second turn triggers overflow "+strings.Repeat("y", 200))
	starts := findEventsByType(events, "compaction_start")
	ends := findEventsByType(events, "compaction_end")
	if len(starts) != 1 || starts[0].Trigger != "overflow" {
		t.Fatalf("expected overflow compaction_start, got %+v", starts)
	}
	if len(ends) != 1 || ends[0].Trigger != "overflow" || ends[0].Compaction == nil {
		t.Fatalf("expected overflow compaction_end, got %+v", ends)
	}
	if got := collectEventText(events, "assistant_delta"); got != "recovered after overflow" {
		t.Fatalf("expected recovered reply, got %q", got)
	}
}

func TestTier1_Compaction_DedicatedCompactionModelRouting(t *testing.T) {
	t.Parallel()
	mockChat := newMockOpenAI(t)
	mockCompact := newMockOpenAI(t)
	mockChat.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return MockResponse{StatusCode: http.StatusInternalServerError, ErrorBody: `{"error":{"message":"chat provider must not handle compaction"}}`}
		}
		return mockTextResp("chat reply "+strings.Repeat("c", 120), &UsageDTO{PromptTokens: 30, CompletionTokens: 20, TotalTokens: 50})
	})
	mockCompact.SetHandler(func(r RecordedChatRequest) MockResponse {
		return mockTextResp("DEDICATED_COMPACT_SUMMARY", &UsageDTO{PromptTokens: 25, CompletionTokens: 10, TotalTokens: 35})
	})

	cfg := defaultMockConfig(mockChat.BaseURL())
	cfg.Providers["compactor"] = ProviderConfigSpec{Type: "openai", BaseURL: mockCompact.BaseURL()}
	cfg.Models["compact-alias"] = ModelConfigSpec{Provider: "compactor", Model: "compact-small"}
	cfg.Agent.Compaction.Model = "compact-alias"
	cfg.Agent.Compaction.KeepRecentTokens = 20

	ts := startServer(t, ServerOptions{Config: cfg})
	sess, _ := ts.CreateSession(t, "primary")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("p", 150))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 "+strings.Repeat("q", 150))

	entry, _ := ts.CompactSession(t, sess.ID, "")
	if !strings.Contains(entry.Summary, "DEDICATED_COMPACT_SUMMARY") {
		t.Fatalf("expected dedicated compactor summary, got %q", entry.Summary)
	}
	cReqs := mockCompact.Requests()
	if len(cReqs) != 1 || cReqs[0].Model != "compact-small" {
		t.Fatalf("expected dedicated compaction request on mockCompact, got %+v", cReqs)
	}
	for _, r := range mockChat.Requests() {
		if r.IsCompactionRequest() {
			t.Fatalf("chat provider unexpectedly received compaction request")
		}
	}
}

func TestTier1_Compaction_TracksReadAndModifiedFiles(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	step := 0
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("FILE_TRACKING_SUMMARY", &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		}
		step++
		switch step {
		case 1:
			return mockToolResp("c1", "read", `{"path":"input.txt"}`, &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30})
		case 2:
			return mockToolResp("c2", "write", `{"path":"created.txt","content":"new file\n"}`, &UsageDTO{PromptTokens: 30, CompletionTokens: 10, TotalTokens: 40})
		case 3:
			return mockToolResp("c3", "edit", `{"path":"created.txt","old_text":"new file","new_text":"edited file"}`, &UsageDTO{PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50})
		default:
			return mockTextResp("all file ops complete "+strings.Repeat("z", 120), &UsageDTO{PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70})
		}
	})

	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "input.txt"), []byte("seed data\n"), 0o600); err != nil {
		t.Fatalf("write input.txt: %v", err)
	}
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 10
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: cfg})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "read input.txt and create/edit created.txt")
	ChatStreamMustSucceed(t, ts, sess.ID, "confirm status "+strings.Repeat("m", 120))

	entry, _ := ts.CompactSession(t, sess.ID, "")
	joinedRead := strings.Join(entry.ReadFiles, ",")
	joinedMod := strings.Join(entry.ModifiedFiles, ",")
	if !strings.Contains(joinedRead, "input.txt") {
		t.Fatalf("expected input.txt in read_files, got %v", entry.ReadFiles)
	}
	if !strings.Contains(joinedMod, "created.txt") {
		t.Fatalf("expected created.txt in modified_files, got %v", entry.ModifiedFiles)
	}
}

func TestTier1_Compaction_PersistsAcrossServerRestart(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		if r.IsCompactionRequest() {
			return mockTextResp("PERSISTED_CHECKPOINT_999", &UsageDTO{PromptTokens: 25, CompletionTokens: 10, TotalTokens: 35})
		}
		return mockTextResp("ok "+strings.Repeat("k", 120), &UsageDTO{PromptTokens: 30, CompletionTokens: 15, TotalTokens: 45})
	})

	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Agent.Compaction.KeepRecentTokens = 20
	ts := startServer(t, ServerOptions{Config: cfg})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 1 "+strings.Repeat("a", 120))
	ChatStreamMustSucceed(t, ts, sess.ID, "turn 2 "+strings.Repeat("b", 120))
	entry, _ := ts.CompactSession(t, sess.ID, "")

	ts2 := ts.Restart(t)
	detail, _ := ts2.GetSession(t, sess.ID)
	if len(detail.Compactions) != 1 || detail.Compactions[0].ID != entry.ID || !strings.Contains(detail.Compactions[0].Summary, "PERSISTED_CHECKPOINT_999") {
		t.Fatalf("expected persisted compaction after restart, got %+v", detail.Compactions)
	}

	mock.ResetRequests()
	ChatStreamMustSucceed(t, ts2, sess.ID, "post restart turn")
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request post-restart, got %d", len(reqs))
	}
	found := false
	for _, m := range reqs[0].Messages {
		if m.Role == "user" && strings.Contains(m.Content, "PERSISTED_CHECKPOINT_999") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected persisted checkpoint injected post-restart: %+v", reqs[0].Messages)
	}
}
