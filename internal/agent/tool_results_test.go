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
	ag := mustNewAgent(t, Config{Workdir: writeDir})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-block.started
		cancel()
	}()

	var events []Event
	steps := &stepRecorder{}
	_, err := ag.Run(ctx, RunRequest{
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "run two tools"}),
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
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:       replay,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(steps.messages()...),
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
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	var events []Event
	_, err := ag.Run(ctx, RunRequest{
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "cancel while answering"}),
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
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "outlive the deadline"}),
		OnStepMessages: steps.onStep,
	}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
	}

	want := "[not run: " + context.DeadlineExceeded.Error() + "]"
	if len(steps.batches) != 1 || len(steps.records) != 3 {
		t.Fatalf("the expired run must hand over the assistant record and one result per call in a single batch, got %+v", steps.batches)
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
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(history...),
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
		History:  MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "run two tools"}),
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
	reg := tool.NewRegistry(tool.NewWriteTool(writeDir))
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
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

func requestFor(t *testing.T, history []llm.Message) []llm.Message {
	t.Helper()
	var request []llm.Message
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			request = req.Messages
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	if _, err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(history...),
		OnStepMessages: steps.onStep,
	}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(steps.records) != 1 || steps.records[0].Message.Role != llm.RoleAssistant {
		t.Fatalf("only the final answer may be persisted, never a request-side completion: %+v", steps.records)
	}
	return request
}

func legacyIDlessStep() []llm.ToolCall {
	return []llm.ToolCall{
		{Name: "block", Arguments: "{}"},
		{Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
	}
}

func TestRunRequestKeepsALegacyIDlessCallAnsweredAtItsPosition(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run one tool"},
		{Role: llm.RoleAssistant, ToolCalls: legacyIDlessStep()[:1]},
		{Role: llm.RoleTool, ToolCallID: "call_1_1", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,user"; got != want {
		t.Fatalf("an answered legacy call must not gain a second result, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "call_1_1"; got != want {
		t.Fatalf("an id-less call must take the tool_call_id of the result at its position, got %q want %q", got, want)
	}
	if got := req[3]; got.ToolCallID != "call_1_1" || got.ToolName != "block" || got.Content != "block ran" {
		t.Fatalf("the recorded result must pass through unchanged, got %+v", got)
	}
	assertToolPairing(t, req)
	if got := history[1].ToolCalls[0].ID; got != "" {
		t.Fatalf("the request builder must not rewrite the caller's history, got id %q", got)
	}
}

func TestRunRequestCompletesOnlyTheUnansweredHalfOfALegacyIDlessStep(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: legacyIDlessStep()},
		{Role: llm.RoleTool, ToolCallID: "call_1_1", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("exactly one result must be added, for the second call, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "call_1_1,call_2"; got != want {
		t.Fatalf("the first call must take its recorded id and the second a generated one, got %q want %q", got, want)
	}
	if got := req[3]; got.ToolCallID != "call_1_1" || got.ToolName != "block" || got.Content != "block ran" {
		t.Fatalf("the recorded result of the first call must come first, got %+v", got)
	}
	if got := req[4]; got.Role != llm.RoleTool || got.ToolCallID != "call_2" || got.ToolName != "write" || got.Content != unrecordedToolResult {
		t.Fatalf("the unanswered second call must be completed once under the generated id, got %+v", got)
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), ","; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q", got)
	}
}

func TestRunRequestMatchesNonEmptyToolCallIDsByIDNeverByPosition(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: twoCallStep()},
		{Role: llm.RoleTool, ToolCallID: "c2", ToolName: "write", Content: "write ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("c1 is unanswered even though a result sits at its position, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "c1,c2"; got != want {
		t.Fatalf("non-empty ids must pass through exactly, got %q want %q", got, want)
	}
	if got := req[3]; got.ToolCallID != "c2" || got.Content != "write ran" {
		t.Fatalf("the recorded result must keep its place, got %+v", got)
	}
	if got := req[4]; got.Role != llm.RoleTool || got.ToolCallID != "c1" || got.ToolName != "block" || got.Content != unrecordedToolResult {
		t.Fatalf("only c1 must be completed, after the recorded result, got %+v", got)
	}
	assertToolPairing(t, req)
}

func TestRunRequestJudgesEachStepOnlyByTheToolMessagesThatFollowIt(t *testing.T) {
	reused := []llm.ToolCall{{ID: "call_1_1", Name: "block", Arguments: "{}"}}
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "turn one"},
		{Role: llm.RoleAssistant, ToolCalls: reused},
		{Role: llm.RoleTool, ToolCallID: "call_1_1", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleUser, Content: "turn two"},
		{Role: llm.RoleAssistant, ToolCalls: reused},
		{Role: llm.RoleUser, Content: "turn three"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,user,assistant,tool,user"; got != want {
		t.Fatalf("only the step that never got a result may be completed, got roles %s want %s: %+v", got, want, req)
	}
	if got := req[3]; got.ToolCallID != "call_1_1" || got.Content != "block ran" {
		t.Fatalf("the answered earlier step must pass through as recorded, got %+v", got)
	}
	if got := req[6]; got.Role != llm.RoleTool || got.ToolCallID != "call_1_1" || got.ToolName != "block" || got.Content != unrecordedToolResult {
		t.Fatalf("a result recorded for an earlier step must not answer the later call that reuses its id, got %+v", got)
	}
	if got := strings.Count(messageText(req), unrecordedToolResult); got != 1 {
		t.Fatalf("exactly one result must be synthesized, got %d: %+v", got, req)
	}
	assertToolPairing(t, req)
}

func TestRunRequestNeverAdoptsAnIDThatAnotherCallHolds(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{Name: "block", Arguments: "{}"},
			{ID: "x", Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
		}},
		{Role: llm.RoleTool, ToolCallID: "x", ToolName: "write", Content: "write ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("the id-less call must get a result of its own, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "call_1,x"; got != want {
		t.Fatalf("an id held by a named call must not be adopted, got %q want %q", got, want)
	}
	if got := req[3]; got.Role != llm.RoleTool || got.ToolCallID != "x" || got.ToolName != "write" || got.Content != "write ran" {
		t.Fatalf("the named call must keep its recorded result in place, got %+v", got)
	}
	if got := req[4]; got.Role != llm.RoleTool || got.ToolCallID != "call_1" || got.ToolName != "block" || got.Content != unrecordedToolResult {
		t.Fatalf("the id-less call must be completed under a generated id, got %+v", got)
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), ",x"; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q want %q", got, want)
	}
}

func TestRunRequestSuffixesAGeneratedIDThatAResultOfTheStepHolds(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: legacyIDlessStep()},
		{Role: llm.RoleTool, ToolCallID: "call_2", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("every call must end up with exactly one result, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "call_2,call_2_2"; got != want {
		t.Fatalf("a generated id must not repeat an id the step already uses, got %q want %q", got, want)
	}
	if got, want := toolResultIDs(req[3:5]), "call_2,call_2_2"; got != want {
		t.Fatalf("each call must be answered once under its own id, got %q want %q", got, want)
	}
	if got := req[4]; got.Role != llm.RoleTool || got.ToolName != "write" || got.Content != unrecordedToolResult {
		t.Fatalf("only the unanswered call may be completed, got %+v", got)
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), ","; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q want %q", got, want)
	}
}

func TestRunRequestDoesNotLetAnOrphanResultAnswerAGeneratedID(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "x", Name: "block", Arguments: "{}"},
			{Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
		}},
		{Role: llm.RoleTool, ToolCallID: "call_2", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,tool,user"; got != want {
		t.Fatalf("the orphan result answers no call, so both calls must be completed, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "x,call_2_2"; got != want {
		t.Fatalf("a generated id must not repeat an id a result of the step already carries, got %q want %q", got, want)
	}
	if got := req[3]; got.ToolCallID != "call_2" || got.ToolName != "block" || got.Content != "block ran" {
		t.Fatalf("the orphan result must pass through unchanged and in place, got %+v", got)
	}
	if got, want := toolResultIDs(req[4:6]), "x,call_2_2"; got != want {
		t.Fatalf("the orphan result must answer neither call, so each needs a synthetic result under its own id, got %q want %q", got, want)
	}
	for _, i := range []int{4, 5} {
		if got := req[i]; got.Role != llm.RoleTool || got.Content != unrecordedToolResult {
			t.Fatalf("message %d must be the synthetic result of its call, got %+v", i, got)
		}
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), "x,"; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q want %q", got, want)
	}
}

func TestRunRequestSuffixesAGeneratedIDThatANamedCallHolds(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{Name: "block", Arguments: "{}"},
			{ID: "call_1", Name: "write", Arguments: `{"path":"never.txt","content":"must not be written"}`},
		}},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("both calls must be completed, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "call_1_2,call_1"; got != want {
		t.Fatalf("a generated id must not repeat the id of a named call, got %q want %q", got, want)
	}
	if got, want := toolResultIDs(req[3:5]), "call_1_2,call_1"; got != want {
		t.Fatalf("each call must be answered once under its own id, got %q want %q", got, want)
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), ",call_1"; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q want %q", got, want)
	}
}

func TestRunRequestKeepsTheCallsDistinctWhenBothResultsShareAnID(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: legacyIDlessStep()},
		{Role: llm.RoleTool, ToolCallID: "x", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleTool, ToolCallID: "x", ToolName: "write", Content: "write ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("no synthetic result may be added when both recorded results can be paired, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "x,call_2"; got != want {
		t.Fatalf("only the first call may adopt the shared id; once it is held the second call needs its own, got %q want %q", got, want)
	}
	if got, want := toolResultIDs(req[3:5]), "x,call_2"; got != want {
		t.Fatalf("the duplicate result must be reassigned to the second call so its output survives, got %q want %q", got, want)
	}
	if req[3].Content != "block ran" || req[4].Content != "write ran" || req[4].ToolName != "write" {
		t.Fatalf("both recorded outputs must pass through in place, got %+v", req[3:5])
	}
	if strings.Contains(messageText(req), unrecordedToolResult) {
		t.Fatalf("a fully recorded step must not be completed synthetically: %+v", req)
	}
	if got := unansweredToolCalls(req); len(got) != 0 {
		t.Fatalf("every call must be answered, got %v unanswered: %+v", got, req)
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), ","; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q want %q", got, want)
	}
}

func TestRunRequestAdoptsBothIDsOfAFullyRecordedLegacyStep(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: legacyIDlessStep()},
		{Role: llm.RoleTool, ToolCallID: "call_1_1", ToolName: "block", Content: "block ran"},
		{Role: llm.RoleTool, ToolCallID: "call_1_2", ToolName: "write", Content: "write ran"},
		{Role: llm.RoleUser, Content: "continue"},
	}
	req := requestFor(t, history)
	if got, want := strings.Join(roles(req), ","), "system,user,assistant,tool,tool,user"; got != want {
		t.Fatalf("a fully recorded legacy step must pass through unchanged, got roles %s want %s: %+v", got, want, req)
	}
	if got, want := toolCallIDs(req[2]), "call_1_1,call_1_2"; got != want {
		t.Fatalf("each id-less call must take the id of the result at its position, got %q want %q", got, want)
	}
	if got, want := toolResultIDs(req[3:5]), "call_1_1,call_1_2"; got != want {
		t.Fatalf("the recorded results must keep their ids and order, got %q want %q", got, want)
	}
	if req[3].Content != "block ran" || req[4].Content != "write ran" {
		t.Fatalf("the recorded results must pass through unchanged, got %+v", req[3:5])
	}
	if strings.Contains(messageText(req), unrecordedToolResult) {
		t.Fatalf("an answered step must not be completed again: %+v", req)
	}
	assertToolPairing(t, req)
	if got, want := toolCallIDs(history[1]), ","; got != want {
		t.Fatalf("the request builder must not rewrite the caller's history, got ids %q want %q", got, want)
	}
}

func TestAppendCompletedToolResultsCompletesALegacyIDlessStepWithoutResults(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "run two tools"},
		{Role: llm.RoleAssistant, ToolCalls: legacyIDlessStep()},
		{Role: llm.RoleUser, Content: "continue"},
	}
	got := appendCompletedToolResults(nil, history)
	if want := "user,assistant,tool,tool,user"; strings.Join(roles(got), ",") != want {
		t.Fatalf("every id-less call without a result must be completed once, got roles %v want %s: %+v", roles(got), want, got)
	}
	if want := "call_1,call_2"; toolCallIDs(got[1]) != want {
		t.Fatalf("id-less calls without a result must get generated ids, got %q want %q", toolCallIDs(got[1]), want)
	}
	if want := "call_1,call_2"; toolResultIDs(got[2:4]) != want {
		t.Fatalf("the synthetic results must answer the generated ids, got %q want %q", toolResultIDs(got[2:4]), want)
	}
	if got[2].Role != llm.RoleTool || got[2].ToolName != "block" || got[3].Role != llm.RoleTool || got[3].ToolName != "write" ||
		got[2].Content != unrecordedToolResult || got[3].Content != unrecordedToolResult {
		t.Fatalf("each synthetic result must name and describe its call: %+v", got[2:4])
	}
	assertToolPairing(t, got)
	if want := ","; toolCallIDs(history[1]) != want {
		t.Fatalf("the caller's history must keep its empty ids, got %q", toolCallIDs(history[1]))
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
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
		OnStepMessages: steps.onStep,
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
	if strings.Contains(messageText(replay), unrecordedToolResult) {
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
		Provider:       p,
		Model:          "test",
		Registry:       reg,
		History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
		OnStepMessages: steps.onStep,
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
	if got, want := toolCallIDs(steps.batches[0][0].Message), "call_1_2,call_1_2_2"; got != want {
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
	if strings.Contains(messageText(replay), unrecordedToolResult) {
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
		History: MessagesHistory(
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
