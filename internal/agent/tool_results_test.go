package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"goru/internal/llm"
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry(block, tool.NewWriteTool(writeDir)), Workdir: writeDir})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-block.started
		cancel()
	}()

	var events []Event
	steps := &stepRecorder{}
	err := ag.Run(ctx, RunRequest{
		Provider:       p,
		Model:          "test",
		History:        []llm.Message{{Role: llm.RoleUser, Content: "run two tools"}},
		OnStepMessages: steps.onStep,
	}, func(ev Event) { events = append(events, ev) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(writeDir, "never.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("the second tool must never run after a cancel, stat err=%v", statErr)
	}

	if len(steps.batches) != 1 || len(steps.batches[0]) != 3 {
		t.Fatalf("the interrupted step must be persisted as one batch of assistant plus two results, got %+v", steps.batches)
	}
	batch := steps.batches[0]
	if batch[0].Message.Role != llm.RoleAssistant || len(batch[0].Message.ToolCalls) != 2 {
		t.Fatalf("the batch must open with the assistant tool call message: %+v", batch[0])
	}
	if batch[1].Message.ToolCallID != "c1" || !batch[1].IsError || batch[1].Message.Content != "[Command cancelled]" {
		t.Fatalf("the real result of the first call must come first: %+v", batch[1])
	}
	if batch[2].Message.Role != llm.RoleTool || batch[2].Message.ToolCallID != "c2" || batch[2].Message.ToolName != "write" || !batch[2].IsError || batch[2].Message.Content != cancelledToolResult {
		t.Fatalf("the unanswered call must be answered in the same batch: %+v", batch[2])
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("the persisted transcript must answer every tool call, got %v unanswered", got)
	}

	if got, want := strings.Join(eventTypes(events), ","), strings.Join([]string{
		EventStepStart, EventToolCall, EventToolResult, EventToolCall, EventToolResult, EventError,
	}, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if interrupted := events[4]; interrupted.ToolCallID != "c2" || !interrupted.IsError || interrupted.Output != cancelledToolResult {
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
			if strings.Contains(messageText(req.Messages), unrecordedToolResult) {
				t.Fatalf("an answered transcript must reach the provider as recorded, got %+v", req.Messages)
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "next turn"}}, nil
		},
	}
	next := &stepRecorder{}
	if err := ag.Run(context.Background(), RunRequest{
		Provider:       replay,
		Model:          "test",
		History:        steps.messages(),
		OnStepMessages: next.onStep,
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	steps := &stepRecorder{}
	var events []Event
	err := ag.Run(ctx, RunRequest{
		Provider:       p,
		Model:          "test",
		History:        []llm.Message{{Role: llm.RoleUser, Content: "cancel while answering"}},
		OnStepMessages: steps.onStep,
	}, func(ev Event) { events = append(events, ev) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}

	if len(steps.batches) != 1 || len(steps.batches[0]) != 3 {
		t.Fatalf("the cancelled run must hand the assistant record and one result per call to OnStepMessages in a single batch, got %+v", steps.batches)
	}
	batch := steps.batches[0]
	if batch[0].Message.Role != llm.RoleAssistant || len(batch[0].Message.ToolCalls) != 2 {
		t.Fatalf("the batch must open with the assistant tool-call record: %+v", batch[0])
	}
	for i, call := range twoCallStep() {
		result := batch[i+1]
		if result.Message.Role != llm.RoleTool || result.Message.ToolCallID != call.ID || result.Message.ToolName != call.Name {
			t.Fatalf("call %s must be answered in the recorded transcript, got %+v", call.ID, result)
		}
		if !result.IsError || result.Message.Content != cancelledToolResult {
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

func messageText(messages []llm.Message) string {
	parts := make([]string, len(messages))
	for i, m := range messages {
		parts[i] = m.Content
	}
	return strings.Join(parts, "\n")
}

func TestRunRequestCompletesUnansweredToolCallsFromHistory(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: twoCallStep()},
		{Role: llm.RoleTool, ToolCallID: "c1", ToolName: "block", Content: "c1 ran"},
		{Role: llm.RoleUser, Content: "the next turn"},
	}
	original := append([]llm.Message(nil), history...)
	originalJSON, err := json.Marshal(original)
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	steps := &stepRecorder{}
	if err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		History:        history,
		OnStepMessages: steps.onStep,
	}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.calls != 1 {
		t.Fatalf("expected one provider request, got %d", p.calls)
	}

	req := request
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("the unanswered call must be completed in place, got roles %s want %s: %+v", got, want, req)
	}
	if completed := req[4]; completed.Role != llm.RoleTool || completed.ToolCallID != "c2" || completed.ToolName != "write" || completed.Content != unrecordedToolResult {
		t.Fatalf("unexpected synthesized result: %+v", completed)
	}
	if req[3].Content != "c1 ran" || req[5].Content != "the next turn" {
		t.Fatalf("recorded messages must keep their order: %+v", req)
	}
	afterJSON, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterJSON) != string(originalJSON) || len(history) != len(original) {
		t.Fatalf("the request builder must not rewrite the caller's history: %s", afterJSON)
	}
	if len(steps.records) != 1 || steps.records[0].Message.Role != llm.RoleAssistant {
		t.Fatalf("only the final answer may be persisted, never a request-side completion: %+v", steps.records)
	}
}

func roles(messages []llm.Message) []string {
	out := make([]string, len(messages))
	for i, m := range messages {
		out[i] = string(m.Role)
	}
	return out
}

func TestRunReportsThePersistenceFailureWhenClosingAnInterruptedStep(t *testing.T) {
	block := &blockingTool{started: make(chan struct{})}
	writeDir := t.TempDir()
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: twoCallStep()}}, nil
		},
	}
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry(block, tool.NewWriteTool(writeDir))})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-block.started
		cancel()
	}()

	var events []Event
	var persisted [][]MessageRecord
	err := ag.Run(ctx, RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "run two tools"}},
		OnStepMessages: func(records []MessageRecord) error {
			persisted = append(persisted, records)
			return errors.New("disk full")
		},
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "persist step messages: disk full") {
		t.Fatalf("a failed write of the interrupted step must fail the run, got %v", err)
	}
	if len(persisted) != 1 || len(persisted[0]) != 3 {
		t.Fatalf("the interrupted step must be handed over once and complete, got %+v", persisted)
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry(tool.NewWriteTool(writeDir))})
	steps := &stepRecorder{}
	if err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		History:        []llm.Message{{Role: llm.RoleUser, Content: "write twice"}},
		OnStepMessages: steps.onStep,
	}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	batch := steps.batches[0]
	if batch[0].Message.ToolCalls[0].ID != "call_1_1" || batch[0].Message.ToolCalls[1].ID != "call_1_2" {
		t.Fatalf("generated ids must be written back into the recorded assistant message: %+v", batch[0].Message.ToolCalls)
	}
	if batch[1].Message.ToolCallID != "call_1_1" || batch[2].Message.ToolCallID != "call_1_2" {
		t.Fatalf("results must reference the generated ids: %+v", batch[1:])
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("got %v unanswered", got)
	}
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	var events []Event
	err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History: []llm.Message{
			{Role: llm.RoleUser, Content: "first"},
			{Role: llm.RoleAssistant, Content: "second"},
			{Role: llm.RoleUser, Content: "third"},
		},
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
