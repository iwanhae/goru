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

func unansweredToolCallIDs(messages []RecordedChatMessage) []string {
	var unanswered []string
	for i := 0; i < len(messages); {
		calls := messages[i].ToolCalls
		i++
		if len(calls) == 0 {
			continue
		}
		answered := make(map[string]bool, len(calls))
		for i < len(messages) && messages[i].Role == "tool" {
			answered[messages[i].ToolCallID] = true
			i++
		}
		for _, call := range calls {
			if !answered[call.ID] {
				unanswered = append(unanswered, call.ID)
			}
		}
	}
	return unanswered
}

func rejectUnansweredToolCalls(next func(RecordedChatRequest) MockResponse) func(RecordedChatRequest) MockResponse {
	return func(r RecordedChatRequest) MockResponse {
		if dangling := unansweredToolCallIDs(r.Messages); len(dangling) > 0 {
			return MockResponse{
				StatusCode: http.StatusBadRequest,
				ErrorBody:  `{"error":{"message":"assistant message carries tool_calls without a result: ` + strings.Join(dangling, ",") + `"}}`,
			}
		}
		return next(r)
	}
}

func recordedRoles(messages []RecordedChatMessage) string {
	roles := make([]string, len(messages))
	for i, m := range messages {
		roles[i] = m.Role
	}
	return strings.Join(roles, ",")
}

func eventTypeNames(events []AgentEventDTO) string {
	names := make([]string, len(events))
	for i, ev := range events {
		names[i] = ev.Type
	}
	return strings.Join(names, ",")
}

func TestTier2_Chat_CancelDuringParallelToolCallsKeepsTheSessionUsable(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	workdir := t.TempDir()
	marker := filepath.Join(workdir, "parallel_cancel_marker")
	chatCalls := 0
	mock.SetHandler(rejectUnansweredToolCalls(func(r RecordedChatRequest) MockResponse {
		chatCalls++
		if chatCalls == 1 {
			return MockResponse{ToolCalls: []MockToolCall{
				{ID: "call_block", Name: "bash", Arguments: `{"command":"touch parallel_cancel_marker && sleep 30","timeout":30}`},
				{ID: "call_skipped", Name: "write", Arguments: `{"path":"skipped.txt","content":"must not be written"}`},
			}}
		}
		return mockTextResp(fmt.Sprintf("answer %d", chatCalls), &UsageDTO{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15})
	}))

	ts := startServer(t, ServerOptions{Workdir: workdir, Config: defaultMockConfig(mock.BaseURL())})
	sess, _ := ts.CreateSession(t, "")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream := StartChatStreamAsync(ctx, ts, sess.ID, "run two tools")
	waitForFile(t, marker, 5*time.Second)

	cancelResp := ts.CancelSession(t, sess.ID)
	if !cancelResp.Cancelled {
		t.Fatalf("expected cancelled=true while the first tool was running")
	}
	res := <-stream.Done
	if res.Err != nil || res.Status != http.StatusOK {
		t.Fatalf("cancelled stream failed: err=%v status=%d", res.Err, res.Status)
	}
	results := findEventsByType(res.Events, "tool_result")
	if len(results) != 2 {
		t.Fatalf("both tool calls must report a result, got %+v", findEventsByType(res.Events, "tool_call"))
	}
	if results[0].ToolCallID != "call_block" || !results[0].IsError {
		t.Fatalf("the interrupted tool must report its own result: %+v", results[0])
	}
	if results[1].ToolCallID != "call_skipped" || !results[1].IsError || !strings.Contains(results[1].Output, "cancelled before it ran") {
		t.Fatalf("the tool that never started must be reported as interrupted: %+v", results[1])
	}
	if last := res.Events[len(res.Events)-1]; last.Type != "error" || !strings.Contains(last.Error, "context canceled") {
		t.Fatalf("expected the stream to end with the cancellation, got %+v", last)
	}
	if _, err := os.Stat(filepath.Join(workdir, "skipped.txt")); !os.IsNotExist(err) {
		t.Fatalf("the second tool must not run after the cancel, stat err=%v", err)
	}

	followUp := ChatStreamMustSucceed(t, ts, sess.ID, "chat again after the cancel")
	if got := collectEventText(followUp, "assistant_delta"); got != "answer 2" {
		t.Fatalf("expected a normal answer on the interrupted transcript, got %q events=%+v", got, followUp)
	}
	requests := mock.Requests()
	if len(requests) != 2 {
		t.Fatalf("expected 2 upstream requests, got %d", len(requests))
	}
	if got, want := recordedRoles(requests[1].Messages), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("the follow-up request must carry the completed step, got roles %s want %s", got, want)
	}
	if dangling := unansweredToolCallIDs(requests[1].Messages); len(dangling) != 0 {
		t.Fatalf("the follow-up request still carries unanswered tool_calls %v", dangling)
	}

	ts2 := ts.Restart(t)
	detail, _ := ts2.GetSession(t, sess.ID)
	if len(detail.Messages) != 6 {
		t.Fatalf("expected the interrupted turn and the follow-up to survive the restart, got %+v", detail.Messages)
	}
	if detail.Messages[1].Role != "assistant" || len(detail.Messages[1].ToolCalls) != 2 {
		t.Fatalf("expected the assistant tool call message on disk: %+v", detail.Messages[1])
	}
	if skipped := detail.Messages[3]; skipped.Role != "tool" || skipped.ToolCallID != "call_skipped" || !skipped.IsError || !strings.Contains(skipped.Content, "cancelled before it ran") {
		t.Fatalf("expected the unanswered call to be persisted as an error result: %+v", skipped)
	}
	reloaded := ChatStreamMustSucceed(t, ts2, sess.ID, "chat after the reload")
	if got := collectEventText(reloaded, "assistant_delta"); got != "answer 3" {
		t.Fatalf("expected a normal answer on the reloaded transcript, got %q", got)
	}
	requests = mock.Requests()
	if got, want := recordedRoles(requests[2].Messages), "system,user,assistant,tool,tool,user,assistant,user"; got != want {
		t.Fatalf("unexpected request after the reload, got roles %s want %s", got, want)
	}
}
