//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTier1_Sessions_CreateWithDefaultAndExplicitModel(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["alt"] = ModelConfigSpec{Provider: "mock", Model: "mock-alt", Name: "Alt Model"}
	ts := startServer(t, ServerOptions{Config: cfg})

	hex16 := regexp.MustCompile(`^[0-9a-f]{16}$`)

	s1, _ := ts.CreateSession(t, "")
	if !hex16.MatchString(s1.ID) {
		t.Fatalf("expected 16 lowercase hex ID, got %q", s1.ID)
	}
	if s1.Model != "primary" {
		t.Fatalf("expected default model primary, got %q", s1.Model)
	}
	if s1.Workdir != ts.Workdir || s1.CreatedAt == "" || s1.UpdatedAt == "" {
		t.Fatalf("unexpected created session fields: %+v", s1)
	}
	if s1.Messages == nil || len(s1.Messages) != 0 {
		t.Fatalf("expected empty messages slice on new session, got %+v", s1.Messages)
	}

	s2, _ := ts.CreateSession(t, "alt")
	if !hex16.MatchString(s2.ID) || s2.ID == s1.ID {
		t.Fatalf("unexpected second session ID: %q", s2.ID)
	}
	if s2.Model != "alt" {
		t.Fatalf("expected explicit model alt, got %q", s2.Model)
	}

	for _, id := range []string{s1.ID, s2.ID} {
		jsonlPath := filepath.Join(ts.GoruHome, "sessions", id+".jsonl")
		info, err := os.Stat(jsonlPath)
		if err != nil {
			t.Fatalf("expected session JSONL at %s: %v", jsonlPath, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected JSONL mode 0600, got %o", info.Mode().Perm())
		}
	}
}

func TestTier1_Sessions_ListSortedByUpdatedAtDesc(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("updated oldest", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}))
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	s1, _ := ts.CreateSession(t, "")
	time.Sleep(10 * time.Millisecond)
	s2, _ := ts.CreateSession(t, "")
	time.Sleep(10 * time.Millisecond)
	s3, _ := ts.CreateSession(t, "")
	time.Sleep(10 * time.Millisecond)

	ChatStreamMustSucceed(t, ts, s1.ID, "bump oldest session")

	list, _ := ts.ListSessions(t)
	if len(list) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(list))
	}
	if list[0].ID != s1.ID {
		t.Fatalf("expected bumped session %s first, got order [%s, %s, %s]", s1.ID, list[0].ID, list[1].ID, list[2].ID)
	}
	if chatted, _ := ts.GetSession(t, s1.ID); len(chatted.Messages) != 2 {
		t.Fatalf("expected 2 messages on the chatted session, got %+v", chatted.Messages)
	}
	if list[1].ID != s3.ID || list[2].ID != s2.ID {
		t.Fatalf("expected remaining order [%s, %s], got [%s, %s]", s3.ID, s2.ID, list[1].ID, list[2].ID)
	}
}

func TestTier1_Sessions_GetDetailReturnsMessagesAndContextWindow(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(MockResponse{
		ReasoningChunks: []string{"plan step"},
		ContentChunks:   []string{"final answer"},
		Usage:           &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
	})
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["primary"] = ModelConfigSpec{Provider: "mock", Model: "mock-primary", ContextWindow: 32000}
	ts := startServer(t, ServerOptions{Config: cfg})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "inspect detail")

	detail, _ := ts.GetSession(t, sess.ID)
	if detail.Workdir != ts.Workdir {
		t.Fatalf("expected workdir %q, got %q", ts.Workdir, detail.Workdir)
	}
	if detail.ContextWindow != 32000 || detail.ContextWindowDefault {
		t.Fatalf("expected context_window 32000 (non-default), got %d default=%v", detail.ContextWindow, detail.ContextWindowDefault)
	}
	if detail.Compactions == nil || len(detail.Compactions) != 0 {
		t.Fatalf("expected empty compactions slice, got %+v", detail.Compactions)
	}
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}
	if detail.Messages[0].Role != "user" || detail.Messages[0].Content != "inspect detail" {
		t.Fatalf("unexpected user message: %+v", detail.Messages[0])
	}
	if detail.Messages[1].Role != "assistant" || detail.Messages[1].Content != "final answer" || detail.Messages[1].Reasoning != "plan step" {
		t.Fatalf("unexpected assistant message: %+v", detail.Messages[1])
	}
}

func TestTier1_Sessions_PatchTitleAndModelPersists(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	cfg := defaultMockConfig(mock.BaseURL())
	cfg.Models["alt"] = ModelConfigSpec{Provider: "mock", Model: "mock-alt"}
	ts := startServer(t, ServerOptions{Config: cfg})

	sess, _ := ts.CreateSession(t, "primary")
	patched, _ := ts.PatchSession(t, sess.ID, map[string]any{
		"title": "Custom Title",
		"model": "alt",
	})
	if patched.Title != "Custom Title" || patched.Model != "alt" {
		t.Fatalf("unexpected patch response: %+v", patched)
	}

	detail, _ := ts.GetSession(t, sess.ID)
	if detail.Title != "Custom Title" || detail.Model != "alt" {
		t.Fatalf("expected updated detail, got %+v", detail)
	}

	list, _ := ts.ListSessions(t)
	if len(list) != 1 || list[0].Title != "Custom Title" || list[0].Model != "alt" {
		t.Fatalf("expected updated session in list, got %+v", list)
	}
}

func TestTier1_Sessions_DeleteRemovesFromMemoryAndDisk(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	jsonlPath := filepath.Join(ts.GoruHome, "sessions", sess.ID+".jsonl")
	if _, err := os.Stat(jsonlPath); err != nil {
		t.Fatalf("expected JSONL before delete: %v", err)
	}

	ts.DeleteSession(t, sess.ID)

	if _, err := os.Stat(jsonlPath); !os.IsNotExist(err) {
		t.Fatalf("expected JSONL deleted from disk, stat err=%v", err)
	}
	status, _, _ := ts.DoRequest(t, http.MethodGet, "/api/sessions/"+sess.ID, nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", status)
	}
}

func TestTier1_Sessions_JSONLPersistenceSurvivesServerRestart(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(mockTextResp("persisted reply", &UsageDTO{PromptTokens: 12, CompletionTokens: 8, TotalTokens: 20}))
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "remember this across restart")
	_, _ = ts.PatchSession(t, sess.ID, map[string]any{"title": "Restarted Session"})

	ts2 := ts.Restart(t)
	list, _ := ts2.ListSessions(t)
	if len(list) != 1 || list[0].ID != sess.ID || list[0].Title != "Restarted Session" {
		t.Fatalf("unexpected session list after restart: %+v", list)
	}

	detail, _ := ts2.GetSession(t, sess.ID)
	if detail.Title != "Restarted Session" || len(detail.Messages) != 2 {
		t.Fatalf("unexpected session detail after restart: %+v", detail)
	}
	if detail.Messages[0].Content != "remember this across restart" || detail.Messages[1].Content != "persisted reply" {
		t.Fatalf("unexpected restored messages: %+v", detail.Messages)
	}
}

func TestTier1_Chat_StreamsFullSSELifecycleAndUsage(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(MockResponse{
		ReasoningChunks: []string{"think-1 ", "think-2"},
		ContentChunks:   []string{"hello ", "world"},
		Usage:           &UsageDTO{PromptTokens: 40, CompletionTokens: 15, TotalTokens: 55},
	})
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "stream test")

	if !hasEventType(events, "step_start") {
		t.Fatalf("missing step_start event")
	}
	if got := collectEventText(events, "reasoning_delta"); got != "think-1 think-2" {
		t.Fatalf("unexpected reasoning_delta text: %q", got)
	}
	if got := collectEventText(events, "assistant_delta"); got != "hello world" {
		t.Fatalf("unexpected assistant_delta text: %q", got)
	}
	usageEvents := findEventsByType(events, "usage")
	if len(usageEvents) == 0 {
		t.Fatalf("expected usage event in SSE stream")
	}
	lastUsage := usageEvents[len(usageEvents)-1]
	if lastUsage.ContextTokens != 55 || lastUsage.ContextWindow != 128000 {
		t.Fatalf("unexpected usage event: %+v", lastUsage)
	}
	if events[len(events)-1].Type != "done" {
		t.Fatalf("expected final event done, got %+v", events[len(events)-1])
	}

	detail, _ := ts.GetSession(t, sess.ID)
	if len(detail.Messages) != 2 || detail.Messages[1].Reasoning != "think-1 think-2" || detail.Messages[1].Content != "hello world" {
		t.Fatalf("unexpected persisted messages: %+v", detail.Messages)
	}
}

func TestTier1_Chat_AutoDerivesTitleFromFirstMessage(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockTextResp("first reply", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
		mockTextResp("second reply", &UsageDTO{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25}),
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "   Fix   build   script\nnow   ")

	afterFirst, _ := ts.GetSession(t, sess.ID)
	if afterFirst.Title != "Fix build script now" {
		t.Fatalf("expected whitespace-collapsed title, got %q", afterFirst.Title)
	}

	ChatStreamMustSucceed(t, ts, sess.ID, "Second completely different prompt")
	afterSecond, _ := ts.GetSession(t, sess.ID)
	if afterSecond.Title != "Fix build script now" {
		t.Fatalf("expected title preserved on second turn, got %q", afterSecond.Title)
	}
}

func TestTier1_Chat_MultiTurnPreservesHistoryOrder(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		mockTextResp("assistant-1", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
		mockTextResp("assistant-2", &UsageDTO{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25}),
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ChatStreamMustSucceed(t, ts, sess.ID, "user-1")
	ChatStreamMustSucceed(t, ts, sess.ID, "user-2")

	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 upstream requests, got %d", len(reqs))
	}
	msgs := reqs[1].Messages
	if len(msgs) != 4 {
		t.Fatalf("expected [system, user1, assistant1, user2], got %d messages: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "system" || msgs[1].Role != "user" || msgs[1].Content != "user-1" ||
		msgs[2].Role != "assistant" || msgs[2].Content != "assistant-1" ||
		msgs[3].Role != "user" || msgs[3].Content != "user-2" {
		t.Fatalf("unexpected history order on turn 2: %+v", msgs)
	}
}

func TestTier1_Chat_MultiStepReActToolLoop(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	mock.Enqueue(
		MockResponse{
			ToolCalls: []MockToolCall{
				{
					ID:        "call_read_1",
					Name:      "read",
					ArgChunks: []string{`{"pa`, `th":"note.txt"}`},
				},
			},
			Usage: &UsageDTO{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
		},
		mockTextResp("Read confirmed", &UsageDTO{PromptTokens: 35, CompletionTokens: 8, TotalTokens: 43}),
	)

	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "note.txt"), []byte("hello react\n"), 0o600); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}
	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	events := ChatStreamMustSucceed(t, ts, sess.ID, "read note.txt")

	toolCalls := findEventsByType(events, "tool_call")
	toolResults := findEventsByType(events, "tool_result")
	if len(toolCalls) != 1 || toolCalls[0].ToolCallID != "call_read_1" || toolCalls[0].ToolName != "read" {
		t.Fatalf("unexpected tool_call events: %+v", toolCalls)
	}
	if len(toolResults) != 1 || toolResults[0].ToolCallID != "call_read_1" || toolResults[0].IsError || !strings.Contains(toolResults[0].Output, "hello react") {
		t.Fatalf("unexpected tool_result events: %+v", toolResults)
	}
	if got := collectEventText(events, "assistant_delta"); got != "Read confirmed" {
		t.Fatalf("unexpected final text: %q", got)
	}

	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 LLM requests in ReAct loop, got %d", len(reqs))
	}
	foundToolMsg := false
	for _, m := range reqs[1].Messages {
		if m.Role == "tool" && m.ToolCallID == "call_read_1" && strings.Contains(m.Content, "hello react") {
			foundToolMsg = true
		}
	}
	if !foundToolMsg {
		t.Fatalf("expected tool result message on step 2, got %+v", reqs[1].Messages)
	}
}

func TestTier1_Chat_CancelInFlightStreamReleasesLock(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	started := make(chan struct{})
	mock.Enqueue(
		MockResponse{
			ContentChunks:      []string{"partial..."},
			StartedCh:          started,
			BlockUntilCanceled: true,
		},
		mockTextResp("recovered after cancel", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}),
	)
	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})

	sess, _ := ts.CreateSession(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "long running turn")

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for in-flight stream to start")
	}

	cancelResp := ts.CancelSession(t, sess.ID)
	if !cancelResp.Cancelled {
		t.Fatalf("expected cancelled=true while streaming")
	}

	res := <-stream.Done
	if res.Err != nil {
		t.Fatalf("cancelled stream returned transport error: %v", res.Err)
	}
	if res.Status != http.StatusOK || !hasEventType(res.Events, "error") {
		t.Fatalf("expected SSE error event after cancel, status=%d events=%+v", res.Status, res.Events)
	}

	followUp := ChatStreamMustSucceed(t, ts, sess.ID, "next message after cancel")
	if got := collectEventText(followUp, "assistant_delta"); got != "recovered after cancel" {
		t.Fatalf("unexpected follow-up response: %q", got)
	}
}

func TestTier1_Chat_IndependentSessionsRunConcurrently(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	mock.SetHandler(func(r RecordedChatRequest) MockResponse {
		for _, m := range r.Messages {
			if m.Role == "user" && m.Content == "slow-session-A" {
				return MockResponse{
					ContentChunks: []string{"done-A"},
					StartedCh:     startedA,
					ReleaseCh:     releaseA,
					Usage:         &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
				}
			}
		}
		return mockTextResp("fast-B", &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
	})

	ts := startServer(t, ServerOptions{Config: defaultMockConfig(mock.BaseURL())})
	sessA, _ := ts.CreateSession(t, "")
	sessB, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	streamA := StartChatStreamAsync(ctx, ts, sessA.ID, "slow-session-A")

	select {
	case <-startedA:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for session A to start")
	}

	eventsB := ChatStreamMustSucceed(t, ts, sessB.ID, "fast-session-B")
	if got := collectEventText(eventsB, "assistant_delta"); got != "fast-B" {
		t.Fatalf("expected fast-B while session A blocked, got %q", got)
	}

	close(releaseA)
	resA := <-streamA.Done
	if resA.Err != nil || resA.Status != http.StatusOK || !hasEventType(resA.Events, "done") {
		t.Fatalf("session A failed: err=%v status=%d events=%+v", resA.Err, resA.Status, resA.Events)
	}
	if got := collectEventText(resA.Events, "assistant_delta"); got != "done-A" {
		t.Fatalf("expected done-A, got %q", got)
	}
}
