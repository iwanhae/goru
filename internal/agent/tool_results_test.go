package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/tool"
)

type blockingTool struct {
	started chan struct{}
	once    sync.Once
}

func (*blockingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "block", Description: "waits until the run is cancelled", Parameters: map[string]any{"type": "object"}}
}

func (b *blockingTool) Execute(ctx context.Context, _ json.RawMessage) tool.Result {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return tool.Result{Output: "[Command cancelled]", IsError: true}
}

func twoCallStep() []llm.ToolCall {
	return []llm.ToolCall{
		{ID: "c1", Name: "block", Arguments: "{}"},
		{ID: "c2", Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
	}
}

func TestRunCancelDuringFirstOfTwoToolCallsAnswersEveryCall(t *testing.T) {
	writeDir := t.TempDir()
	block := &blockingTool{started: make(chan struct{})}
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call != 1 {
				return llm.ChatResponse{}, errors.New("a cancelled run must not call the provider again")
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: twoCallStep()}}, nil
		},
	}
	reg := tool.NewRegistry(block, tool.NewWriteTool(writeDir))
	ag := mustNewAgent(t, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-block.started
		cancel()
	}()

	var events []Event
	steps := &stepRecorder{}
	_, err := ag.Run(ctx, RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "run two tools"}),
		OnMessage: steps.onMessage,
	}, func(ev Event) { events = append(events, ev) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(writeDir, "never.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the second tool must never run after a cancel, stat err=%v", statErr)
	}

	if len(steps.records) != 3 {
		t.Fatalf("the interrupted step must persist the assistant call and two tool results, got %+v", steps.records)
	}
	if steps.records[0].Message.Role != llm.RoleAssistant || len(steps.records[0].Message.ToolCalls) != 2 {
		t.Fatalf("the first record must be the assistant tool call message: %+v", steps.records[0])
	}
	if steps.records[1].Message.ToolCallID != "c1" || !steps.records[1].IsError || steps.records[1].Message.Content != "[Command cancelled]" {
		t.Fatalf("the real result of the first call must come second: %+v", steps.records[1])
	}
	if steps.records[2].Message.Role != llm.RoleTool || steps.records[2].Message.ToolCallID != "c2" || steps.records[2].Message.ToolName != "write" || !steps.records[2].IsError || steps.records[2].Message.Content != record.CancelledToolResult {
		t.Fatalf("the unanswered call must be answered after it: %+v", steps.records[2])
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("the persisted transcript must answer every tool call, got %v unanswered", got)
	}

	if got, want := strings.Join(eventTypes(events), ","), strings.Join([]string{
		EventStepStart, EventToolCall, EventToolResult, EventToolCall, EventToolResult, EventError,
	}, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if interrupted := events[4]; interrupted.ToolCallID != "c2" || !interrupted.IsError || interrupted.Output != record.CancelledToolResult {
		t.Fatalf("the unanswered call must be reported as an interrupted result: %+v", interrupted)
	}
	if events[5].Error != context.Canceled.Error() {
		t.Fatalf("the run must still end with the cancellation: %+v", events[5])
	}

	replay := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if got := unansweredToolCalls(req.Messages); len(got) != 0 {
				t.Fatalf("the request builder must never emit a dangling tool_call, got %v unanswered: %+v", got, req.Messages)
			}
			if strings.Contains(messageText(req.Messages), "[not run") {
				t.Fatalf("an answered transcript must reach the provider as recorded, got %+v", req.Messages)
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "next turn"}}, nil
		},
	}
	next := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:  replay,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(steps.messages()...),
		OnMessage: next.onMessage,
	}, nil); err != nil {
		t.Fatalf("replaying the interrupted transcript: %v", err)
	}
	if replay.calls != 1 || len(next.records) != 1 {
		t.Fatalf("the next turn must complete on the persisted transcript, got calls=%d records=%+v", replay.calls, next.records)
	}
}

func TestRunPersistsTheUnansweredCallsWhenTheProviderCancelsTheRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &mockProvider{
		fn: func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
			cancel()
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: twoCallStep()}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	var events []Event
	_, err := ag.Run(ctx, RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "cancel while answering"}),
		OnMessage: steps.onMessage,
	}, func(ev Event) { events = append(events, ev) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}

	if len(steps.records) != 3 {
		t.Fatalf("the cancelled run must persist the assistant record and one result per call, got %+v", steps.records)
	}
	if steps.records[0].Message.Role != llm.RoleAssistant || len(steps.records[0].Message.ToolCalls) != 2 {
		t.Fatalf("the first record must be the assistant tool-call record: %+v", steps.records[0])
	}
	for i, call := range twoCallStep() {
		result := steps.records[i+1]
		if result.Message.Role != llm.RoleTool || result.Message.ToolCallID != call.ID || result.Message.ToolName != call.Name {
			t.Fatalf("call %s must be answered in the recorded transcript, got %+v", call.ID, result)
		}
		if !result.IsError || result.Message.Content != record.CancelledToolResult {
			t.Fatalf("call %s never ran, so its recorded result must say so, got %+v", call.ID, result)
		}
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("the recorded transcript must answer every tool call, got %v unanswered", got)
	}
	if got, want := strings.Join(eventTypes(events), ","), strings.Join([]string{
		EventStepStart, EventToolCall, EventToolResult, EventToolCall, EventToolResult, EventError,
	}, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if last := events[len(events)-1]; last.Error != context.Canceled.Error() {
		t.Fatalf("the run must end with the cancellation itself, got %+v", last)
	}
}

func TestRunReportsAnExpiredDeadlineAsNotRunInsteadOfCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	p := &mockProvider{
		fn: func(callCtx context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			<-callCtx.Done()
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: twoCallStep()}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	_, err := ag.Run(ctx, RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "outlive the deadline"}),
		OnMessage: steps.onMessage,
	}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
	}

	want := record.NotRunToolContent(context.DeadlineExceeded.Error())
	if len(steps.records) != 3 {
		t.Fatalf("the expired run must persist the assistant record and one result per call, got %+v", steps.records)
	}
	for i, call := range twoCallStep() {
		result := steps.records[i+1]
		if result.Message.Role != llm.RoleTool || result.Message.ToolCallID != call.ID || result.Message.ToolName != call.Name {
			t.Fatalf("call %s must be answered in the recorded transcript, got %+v", call.ID, result)
		}
		if !result.IsError || result.Message.Content != want {
			t.Fatalf("a deadline is not a cancellation, so the recorded result must name the cause, got %+v want content %q", result, want)
		}
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("the recorded transcript must answer every tool call, got %v unanswered", got)
	}
}

func TestRunReportsThePersistenceFailureWhenClosingAnInterruptedStep(t *testing.T) {
	block := &blockingTool{started: make(chan struct{})}
	writeDir := t.TempDir()
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: twoCallStep()}}, nil
		},
	}
	reg := tool.NewRegistry(block, tool.NewWriteTool(writeDir))
	ag := mustNewAgent(t, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-block.started
		cancel()
	}()

	var events []Event
	var persisted [][]MessageRecord
	_, err := ag.Run(ctx, RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "run two tools"}),
		OnMessage: func(record MessageRecord) error {
			persisted = append(persisted, []MessageRecord{record})
			if len(persisted) < 3 {
				return nil
			}
			return errors.New("disk full")
		},
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "persist step messages: disk full") {
		t.Fatalf("a failed write of the interrupted step must fail the run, got %v", err)
	}
	if len(persisted) != 3 || len(persisted[0]) != 1 || len(persisted[1]) != 1 || len(persisted[2]) != 1 {
		t.Fatalf("assistant, real tool result, and synthetic result must be persisted separately, got %+v", persisted)
	}
	if got, want := strings.Join(eventTypes(events), ","), strings.Join([]string{
		EventStepStart, EventToolCall, EventToolResult, EventToolCall, EventToolResult, EventError,
	}, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if last := events[len(events)-1]; !strings.Contains(last.Error, "disk full") {
		t.Fatalf("the persistence failure must be the terminal error, got %+v", last)
	}
}

func TestRunFillsInMissingToolCallIDsBeforeRecordingAStep(t *testing.T) {
	writeDir := t.TempDir()
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
					{Name: "write", Arguments: `{"path":"a.txt","content":"a"}`},
					{Name: "write", Arguments: `{"path":"b.txt","content":"b"}`},
				}}}, nil
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
		},
	}
	reg := tool.NewRegistry(tool.NewWriteTool(writeDir))
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
		OnMessage: steps.onMessage,
	}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if steps.records[0].Message.ToolCalls[0].ID != "call_1_1" || steps.records[0].Message.ToolCalls[1].ID != "call_1_2" {
		t.Fatalf("generated ids must be written back into the recorded assistant message: %+v", steps.records[0].Message.ToolCalls)
	}
	if steps.records[1].Message.ToolCallID != "call_1_1" || steps.records[2].Message.ToolCallID != "call_1_2" {
		t.Fatalf("results must reference the generated ids: %+v", steps.records[1:])
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("got %v unanswered", got)
	}
}

func TestRunProjectsValidToolHistory(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: twoCallStep()},
		{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "block", Content: "c1 ran"},
		{Role: llm.RoleTool, ToolCallID: "c2", ToolName: "write", Content: "c2 ran"},
		{Role: llm.RoleUser, Content: "next turn"},
	}
	originalJSON, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	var request []llm.Message
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			request = req.Messages
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
		},
	}
	steps := &stepRecorder{}
	if _, err := mustNewAgent(t, Config{}).Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  tool.NewRegistry(),
		History:   messagesHistory(history...),
		OnMessage: steps.onMessage,
	}, nil); err != nil {
		t.Fatalf("valid tool history must project: %v", err)
	}
	if got, want := strings.Join(roles(request), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("roles = %s, want %s: %+v", got, want, request)
	}
	if got, want := toolCallIDs(request[2]), "c1,c2"; got != want {
		t.Fatalf("tool call ids = %q, want %q", got, want)
	}
	if got, want := toolResultIDs(request[3:5]), "c1,c2"; got != want {
		t.Fatalf("tool result ids = %q, want %q", got, want)
	}
	if request[3].Content != "c1 ran" || request[4].Content != "c2 ran" || request[5].Content != "next turn" {
		t.Fatalf("recorded messages must project unchanged: %+v", request)
	}
	afterJSON, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterJSON) != string(originalJSON) {
		t.Fatalf("the request builder must not rewrite the caller's history: %s", afterJSON)
	}
	if len(steps.records) != 1 || steps.records[0].Message.Role != llm.RoleAssistant {
		t.Fatalf("only the final answer may be persisted: %+v", steps.records)
	}
}

func TestRunRejectsInvalidStoredToolHistory(t *testing.T) {
	cases := []struct {
		name    string
		history []llm.Message
		want    string
	}{
		{
			name: "missing tool result",
			history: []llm.Message{
				{Role: llm.RoleUser, Content: "run two tools"},
				{Role: llm.RoleAssistant, ToolCalls: twoCallStep()},
				{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "block", Content: "c1 ran"},
			},
			want: "has no matching tool result",
		},
		{
			name: "stored call without id",
			history: []llm.Message{
				{Role: llm.RoleUser, Content: "run one tool"},
				{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{Name: "write", Arguments: "{}"}}},
				{Role: llm.RoleTool, ToolCallID: "call_1", ToolName: "write", Content: "ran"},
			},
			want: "has no id",
		},
		{
			name: "tool result without tool_call_id",
			history: []llm.Message{
				{Role: llm.RoleUser, Content: "run one tool"},
				{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c1", Name: "write", Arguments: "{}"}}},
				{Role: llm.RoleTool, ToolName: "write", Content: "ran"},
			},
			want: "has no tool_call_id",
		},
		{
			name: "unmatched tool result",
			history: []llm.Message{
				{Role: llm.RoleUser, Content: "run one tool"},
				{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c1", Name: "write", Arguments: "{}"}}},
				{Role: llm.RoleTool, ToolCallID: "c2", ToolName: "write", Content: "ran"},
			},
			want: "does not match any assistant tool call",
		},
		{
			name: "orphan tool result",
			history: []llm.Message{
				{Role: llm.RoleUser, Content: "continue"},
				{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "write", Content: "ran"},
			},
			want: "has no preceding assistant tool call",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &mockProvider{
				fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
					return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "must not run"}}, nil
				},
			}
			steps := &stepRecorder{}
			var events []Event
			_, err := mustNewAgent(t, Config{}).Run(context.Background(), RunRequest{
				Provider:  p,
				Model:     "test",
				Registry:  tool.NewRegistry(),
				History:   messagesHistory(tc.history...),
				OnMessage: steps.onMessage,
			}, func(ev Event) { events = append(events, ev) })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("invalid history must fail with %q, got %v", tc.want, err)
			}
			if p.calls != 0 {
				t.Fatalf("invalid history must fail before calling the provider, got %d calls", p.calls)
			}
			if len(steps.records) != 0 {
				t.Fatalf("invalid history must not persist messages: %+v", steps.records)
			}
			if got, want := strings.Join(eventTypes(events), ","), "error"; got != want {
				t.Fatalf("events = %s, want %s", got, want)
			}
			if events[0].Error != err.Error() {
				t.Fatalf("error event = %q, want %q", events[0].Error, err.Error())
			}
		})
	}
}

func TestRunReplaysAnIDlessProviderStepWithTheIDsItRecorded(t *testing.T) {
	writeDir := t.TempDir()
	var replay []llm.Message
	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
					{Name: "write", Arguments: `{"path":"a.txt","content":"a"}`},
					{Name: "write", Arguments: `{"path":"b.txt","content":"b"}`},
				}}}, nil
			}
			replay = req.Messages
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
		},
	}
	reg := tool.NewRegistry(tool.NewWriteTool(writeDir))
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
		OnMessage: steps.onMessage,
	}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.calls != 2 {
		t.Fatalf("expected the tool step and one replay, got %d provider calls", p.calls)
	}
	if got, want := strings.Join(roles(replay), ","), "system,user,assistant,tool,tool"; got != want {
		t.Fatalf("a recorded id-less step must replay as recorded, got roles %s want %s: %+v", got, want, replay)
	}
	if got, want := toolCallIDs(replay[2]), "call_1_1,call_1_2"; got != want {
		t.Fatalf("the ids written into the recorded assistant message must reach the provider, got %q want %q", got, want)
	}
	if got, want := toolResultIDs(replay[3:]), "call_1_1,call_1_2"; got != want {
		t.Fatalf("the recorded results must reference those ids, got %q want %q", got, want)
	}
	if strings.Contains(messageText(replay), "[not run") {
		t.Fatalf("a fully recorded step must not be completed again: %+v", replay)
	}
	assertToolPairing(t, replay)
	assertToolPairing(t, steps.messages())
}

func TestRunFillsInAnIDThatNoOtherCallOfTheStepHolds(t *testing.T) {
	writeDir := t.TempDir()
	var replay []llm.Message
	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
					{ID: "call_1_2", Name: "write", Arguments: `{"path":"a.txt","content":"a"}`},
					{Name: "write", Arguments: `{"path":"b.txt","content":"b"}`},
				}}}, nil
			}
			replay = req.Messages
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
		},
	}
	reg := tool.NewRegistry(tool.NewWriteTool(writeDir))
	ag := mustNewAgent(t, Config{})
	var eventIDs []string
	steps := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
		OnMessage: steps.onMessage,
	}, func(ev Event) {
		if ev.Type == EventToolCall {
			eventIDs = append(eventIDs, ev.ToolCallID)
		}
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.calls != 2 {
		t.Fatalf("expected the tool step and one replay, got %d provider calls", p.calls)
	}
	if got, want := toolCallIDs(steps.records[0].Message), "call_1_2,call_1_2_2"; got != want {
		t.Fatalf("a generated id must not repeat an id the provider gave another call of the step, got %q want %q", got, want)
	}
	if got, want := strings.Join(eventIDs, ","), "call_1_2,call_1_2_2"; got != want {
		t.Fatalf("the tool_call events must carry the distinct ids, got %q want %q", got, want)
	}
	if got, want := toolResultIDs(steps.messages()[1:3]), "call_1_2,call_1_2_2"; got != want {
		t.Fatalf("each call must be answered once under its own id, got %q want %q", got, want)
	}
	assertToolPairing(t, steps.messages())
	if got, want := toolResultIDs(replay[3:]), "call_1_2,call_1_2_2"; got != want {
		t.Fatalf("the next request must carry the recorded ids, got %q want %q", got, want)
	}
	if strings.Contains(messageText(replay), "[not run") {
		t.Fatalf("a fully recorded step must not be completed again: %+v", replay)
	}
	assertToolPairing(t, replay)
}

func TestRunSkipsOverflowRecoveryWhenCompactionIsDisabled(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				return llm.ChatResponse{}, errors.New("a disabled compaction must never summarize")
			}
			return llm.ChatResponse{}, errors.New("openai provider: HTTP 400: context_length_exceeded")
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	var events []Event
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		History: messagesHistory(
			llm.Message{Role: llm.RoleUser, Content: "first"},
			llm.Message{Role: llm.RoleAssistant, Content: "second"},
			llm.Message{Role: llm.RoleUser, Content: "third"},
		),
		Compaction: &CompactionRunConfig{Enabled: false, Provider: p, Model: "test", ReserveTokens: 10, KeepRecentTokens: 10},
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !llm.IsContextOverflowError(err) {
		t.Fatalf("the overflow error must fail the turn unchanged, got %v", err)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if events[1].Error != err.Error() {
		t.Fatalf("the error event must carry the overflow error, got %+v", events[1])
	}
	if p.calls != 1 {
		t.Fatalf("a disabled compaction must not retry or summarize, got %d provider calls", p.calls)
	}
}

func messageText(messages []llm.Message) string {
	parts := make([]string, len(messages))
	for i, m := range messages {
		parts[i] = m.Content
	}
	return strings.Join(parts, "\n")
}

func roles(messages []llm.Message) []string {
	out := make([]string, len(messages))
	for i, m := range messages {
		out[i] = string(m.Role)
	}
	return out
}

func toolCallIDs(msg llm.Message) string {
	ids := make([]string, len(msg.ToolCalls))
	for i, call := range msg.ToolCalls {
		ids[i] = call.ID
	}
	return strings.Join(ids, ",")
}

func toolResultIDs(messages []llm.Message) string {
	ids := make([]string, len(messages))
	for i, m := range messages {
		ids[i] = m.ToolCallID
	}
	return strings.Join(ids, ",")
}

func toolPairingViolations(messages []llm.Message) []string {
	var violations []string
	for i := 0; i < len(messages); {
		calls := messages[i].ToolCalls
		if len(calls) == 0 {
			i++
			continue
		}
		callMsg := i
		i++
		answered := make(map[string]int)
		for ; i < len(messages) && messages[i].Role == llm.RoleTool; i++ {
			if id := messages[i].ToolCallID; id == "" {
				violations = append(violations, fmt.Sprintf("message %d: tool result without tool_call_id", i))
			} else {
				answered[id]++
			}
		}
		seen := make(map[string]bool, len(calls))
		for _, call := range calls {
			switch {
			case call.ID == "":
				violations = append(violations, fmt.Sprintf("message %d: call %s without id", callMsg, call.Name))
			case seen[call.ID]:
				violations = append(violations, fmt.Sprintf("message %d: call id %s used by two calls", callMsg, call.ID))
			case answered[call.ID] != 1:
				violations = append(violations, fmt.Sprintf("message %d: call %s answered %d times", callMsg, call.ID, answered[call.ID]))
			}
			seen[call.ID] = true
		}
	}
	return violations
}

func assertToolPairing(t *testing.T, messages []llm.Message) {
	t.Helper()
	if violations := toolPairingViolations(messages); len(violations) != 0 {
		t.Fatalf("every call needs a non-empty id answered by exactly one tool result, got %v: %+v", violations, messages)
	}
}

func malformedToolHistory() []llm.Message {
	return []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: twoCallStep()},
		{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "block", Content: "c1 ran"},
	}
}

func TestValidateRunRequestRejectsMalformedHistory(t *testing.T) {
	err := ValidateRunRequest(RunRequest{
		Provider: &mockProvider{},
		Model:    "test",
		Registry: tool.NewRegistry(),
		History:  messagesHistory(malformedToolHistory()...),
	})
	if err == nil || !strings.Contains(err.Error(), "has no matching tool result") {
		t.Fatalf("ValidateRunRequest must reject malformed tool history, got %v", err)
	}
}

func TestRunRejectsMalformedHistoryBeforeStepStartAndAutoCompaction(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{}, errors.New("provider must not be called for malformed history")
		},
	}
	steps := &stepRecorder{}
	var events []Event
	_, err := mustNewAgent(t, Config{}).Run(context.Background(), RunRequest{
		Provider:      p,
		Model:         "test",
		Registry:      tool.NewRegistry(),
		History:       messagesHistory(malformedToolHistory()...),
		ContextWindow: 10,
		Compaction: &CompactionRunConfig{
			Enabled:          true,
			ReserveTokens:    5,
			KeepRecentTokens: 5,
			Provider:         p,
			Model:            "compact",
		},
		OnMessage: steps.onMessage,
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "has no matching tool result") {
		t.Fatalf("malformed history must fail before the run loop, got %v", err)
	}
	if p.calls != 0 {
		t.Fatalf("malformed history must fail before any provider call, got %d", p.calls)
	}
	if len(events) != 1 || events[0].Type != EventError || events[0].Error != err.Error() {
		t.Fatalf("malformed history must fail before step_start, got events %+v", events)
	}
	if len(steps.records) != 0 {
		t.Fatalf("malformed history must not persist messages: %+v", steps.records)
	}
}

func TestCompactRejectsMalformedHistoryBeforeProviderCall(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{}, errors.New("compaction provider must not be called for malformed history")
		},
	}
	_, err := Compact(context.Background(), CompactRequest{
		Provider:         p,
		Model:            "compact",
		SessionID:        "session-1",
		Messages:         messagesHistory(malformedToolHistory()...),
		KeepRecentTokens: 1,
		Trigger:          TriggerManual,
	})
	if err == nil || !strings.Contains(err.Error(), "has no matching tool result") {
		t.Fatalf("Compact must reject malformed tool history, got %v", err)
	}
	if p.calls != 0 {
		t.Fatalf("malformed history must fail before the compaction provider is called, got %d", p.calls)
	}
}
