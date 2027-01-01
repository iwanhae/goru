package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"goru/internal/llm"
	"goru/internal/runner"
	"goru/internal/tool"
)

type mockProvider struct {
	fn    func(ctx context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error)
	calls int
}

func (m *mockProvider) Chat(ctx context.Context, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	m.calls++
	return m.fn(ctx, m.calls, req, onDelta)
}

type stepRecorder struct {
	batches [][]MessageRecord
	records []MessageRecord
}

func (r *stepRecorder) onMessage(record MessageRecord) error {
	r.batches = append(r.batches, []MessageRecord{record})
	r.records = append(r.records, record)
	return nil
}

func (r *stepRecorder) last() MessageRecord {
	if len(r.records) == 0 {
		return MessageRecord{}
	}
	return r.records[len(r.records)-1]
}

func (r *stepRecorder) messages() []llm.Message {
	out := make([]llm.Message, len(r.records))
	for i, rec := range r.records {
		out[i] = rec.Message
	}
	return out
}

func unansweredToolCalls(messages []llm.Message) []string {
	var unanswered []string
	for i := 0; i < len(messages); {
		calls := messages[i].ToolCalls
		i++
		if len(calls) == 0 {
			continue
		}
		answered := make(map[string]bool, len(calls))
		for i < len(messages) && messages[i].Role == llm.RoleTool {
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

type fakeRunner struct {
	info     runner.Info
	output   string
	runs     int
	commands []string
}

func (f *fakeRunner) Info() runner.Info {
	return f.info
}

func (f *fakeRunner) Run(_ context.Context, req runner.Request) runner.Outcome {
	f.runs++
	f.commands = append(f.commands, req.Command)
	if req.Stdout != nil {
		for data := f.output; data != ""; {
			n := min(len(data), 4096)
			if _, err := io.WriteString(req.Stdout, data[:n]); err != nil {
				return runner.Outcome{WaitErr: err}
			}
			data = data[n:]
		}
	}
	return runner.Outcome{}
}

func newShellTool(t *testing.T, workdir, spillDir string) tool.Tool {
	t.Helper()
	shell, err := tool.NewShellToolWithOptions(tool.ShellOptions{
		Workdir:           workdir,
		SpillDir:          spillDir,
		DefaultTimeoutSec: func() int { return 120 },
		MaxTimeoutSec:     func() int { return 600 },
	})
	if err != nil {
		t.Fatalf("NewShellToolWithOptions: %v", err)
	}
	return shell
}

func mustNewAgent(t *testing.T, cfg Config) *Agent {
	t.Helper()
	ag, err := New(cfg)
	if err != nil {
		t.Fatalf("New(%+v): %v", cfg, err)
	}
	return ag
}

type recordingTool struct {
	name  string
	calls int
}

func (r *recordingTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: r.name, Description: "description for " + r.name}
}

func (r *recordingTool) Execute(context.Context, json.RawMessage) tool.Result {
	r.calls++
	return tool.Result{Output: r.name + " output"}
}

type stubSubagentService struct{}

func (stubSubagentService) ScheduleSubagent(context.Context, string, tool.ScheduleSubagentRequest) (tool.ScheduleSubagentResult, error) {
	return tool.ScheduleSubagentResult{}, nil
}

func (stubSubagentService) SendSubagentMessage(context.Context, string, string, string) error {
	return nil
}

func (stubSubagentService) StopSubagent(context.Context, string, string) (bool, error) {
	return false, nil
}

func (stubSubagentService) ListSubagents(context.Context, string) (tool.SubagentList, error) {
	return tool.SubagentList{}, nil
}

func (stubSubagentService) InspectSubagent(context.Context, string, string, tool.InspectSubagentOptions) (tool.SubagentInspection, error) {
	return tool.SubagentInspection{}, nil
}

func (stubSubagentService) WaitSubagents(context.Context, string, tool.WaitSubagentsRequest) (tool.WaitSubagentsResult, error) {
	return tool.WaitSubagentsResult{}, nil
}

func TestAgentSingleTurn(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if len(req.Messages) == 0 || req.Messages[0].Role != llm.RoleSystem {
				t.Fatalf("expected system prompt as first message")
			}
			if onDelta != nil {
				onDelta(llm.StreamDelta{Reasoning: "thinking..."})
				onDelta(llm.StreamDelta{Content: "hello "})
				onDelta(llm.StreamDelta{Content: "user"})
			}
			return llm.ChatResponse{
				Message: llm.Message{Role: llm.RoleAssistant, Reasoning: "thinking...", Content: "hello user"},
			}, nil
		},
	}

	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	var events []Event
	steps := &stepRecorder{}
	_, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		MaxSteps:  10,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}),
		OnMessage: steps.onMessage,
	}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if last := steps.last(); len(steps.records) != 1 || last.Message.Role != llm.RoleAssistant || last.Message.Content != "hello user" || last.Message.Reasoning != "thinking..." {
		t.Fatalf("unexpected recorded assistant message: %+v", steps.records)
	}
	var types []string
	for _, ev := range events {
		types = append(types, ev.Type)
	}
	want := strings.Join([]string{
		EventStepStart,
		EventReasoningDelta,
		EventAssistantDelta,
		EventAssistantDelta,
		EventDone,
	}, ",")
	if got := strings.Join(types, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if events[0].Step != 1 || events[0].MaxSteps != 10 {
		t.Fatalf("unexpected step metadata: %+v", events[0])
	}
}

func TestAgentMultiTurnWriteReadAndErrorRecovery(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(tool.NewWriteTool(dir), tool.NewReadTool(dir))

	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			switch call {
			case 1:
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "c1",
						Name:      "write",
						Arguments: `{"path":"note.txt","content":"secret42"}`,
					}},
				}}, nil
			case 2:
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "c2",
						Name:      "read",
						Arguments: `{"path":"missing.txt"}`,
					}},
				}}, nil
			case 3:
				last := req.Messages[len(req.Messages)-1]
				if last.Role != llm.RoleTool || last.ToolCallID != "c2" {
					t.Fatalf("expected tool error message for c2, got %+v", last)
				}
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "c3",
						Name:      "read",
						Arguments: `{"path":"note.txt"}`,
					}},
				}}, nil
			case 4:
				last := req.Messages[len(req.Messages)-1]
				if !strings.Contains(last.Content, "secret42") {
					t.Fatalf("expected file content in tool message, got %q", last.Content)
				}
				if onDelta != nil {
					onDelta(llm.StreamDelta{Content: "done reading secret42"})
				}
				return llm.ChatResponse{Message: llm.Message{
					Role:    llm.RoleAssistant,
					Content: "done reading secret42",
				}}, nil
			default:
				return llm.ChatResponse{}, errors.New("unexpected extra call")
			}
		},
	}

	ag := mustNewAgent(t, Config{})
	var types []string
	var sawToolErr bool
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "do it"}),
		Registry: reg,
	}, func(ev Event) {
		types = append(types, ev.Type)
		if ev.Type == EventToolResult && ev.ToolCallID == "c2" && ev.IsError {
			sawToolErr = true
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !sawToolErr {
		t.Fatalf("expected tool error event for c2")
	}
	want := strings.Join([]string{
		EventStepStart, EventToolCall, EventToolResult,
		EventStepStart, EventToolCall, EventToolResult,
		EventStepStart, EventToolCall, EventToolResult,
		EventStepStart, EventAssistantDelta, EventDone,
	}, ",")
	if got := strings.Join(types, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestAgentToolOutputDelta(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(newShellTool(t, dir, ""))
	fr := &fakeRunner{info: runner.Info{ID: "fake", CommandHint: "fake -c"}, output: "streaming-hello\n"}

	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				if len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "Shell: fake (fake -c)") {
					t.Fatalf("expected configured shell in system prompt, got: %+v", req.Messages)
				}
				if !strings.Contains(req.Messages[0].Content, "The shell tool runs commands via fake (fake -c); write commands using that shell's syntax.") {
					t.Fatalf("expected shell syntax guideline in system prompt, got:\n%s", req.Messages[0].Content)
				}
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "b1",
						Name:      "shell",
						Arguments: `{"command":"echo streaming-hello"}`,
					}},
				}}, nil
			}
			if onDelta != nil {
				onDelta(llm.StreamDelta{Content: "ok"})
			}
			return llm.ChatResponse{Message: llm.Message{
				Role:    llm.RoleAssistant,
				Content: "ok",
			}}, nil
		},
	}

	ag := mustNewAgent(t, Config{})
	var streamed strings.Builder
	var sawDelta bool
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Shell:    fr,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "run"}),
		Registry: reg,
	}, func(ev Event) {
		if ev.Type == EventToolOutputDelta && ev.ToolCallID == "b1" {
			sawDelta = true
			streamed.WriteString(ev.Output)
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !sawDelta || !strings.Contains(streamed.String(), "streaming-hello") {
		t.Fatalf("expected tool_output_delta with streaming-hello, got saw=%v out=%q", sawDelta, streamed.String())
	}
	if fr.runs != 1 || len(fr.commands) != 1 || fr.commands[0] != "echo streaming-hello" {
		t.Fatalf("expected shell tool to run once through the request runner, got runs=%d commands=%v", fr.runs, fr.commands)
	}
}

func TestAgentMaxStepsGracefulStop(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(tool.NewReadTool(dir))
	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call < 3 {
				if len(req.Tools) == 0 {
					t.Fatalf("step %d: expected tools to be available", call)
				}
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        fmt.Sprintf("c%d", call),
						Name:      "read",
						Arguments: fmt.Sprintf(`{"path":"missing_%d.txt"}`, call),
					}},
				}}, nil
			}
			if len(req.Tools) != 0 {
				t.Fatalf("last step: expected tools to be disabled, got %d", len(req.Tools))
			}
			last := req.Messages[len(req.Messages)-1]
			if last.Role != llm.RoleUser || !strings.Contains(last.Content, lastStepPrompt) {
				t.Fatalf("last step: expected lastStepPrompt, got %+v", last)
			}
			return llm.ChatResponse{Message: llm.Message{
				Role:      llm.RoleAssistant,
				Content:   "summary of work",
				ToolCalls: []llm.ToolCall{{ID: "ignored", Name: "read", Arguments: `{"path":"."}`}},
			}}, nil
		},
	}

	ag := mustNewAgent(t, Config{})
	var events []Event
	steps := &stepRecorder{}
	_, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		MaxSteps:  3,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "work"}),
		OnMessage: steps.onMessage,
	}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("expected graceful stop without error, got: %v", err)
	}
	if len(events) == 0 || events[len(events)-1].Type != EventDone {
		t.Fatalf("expected final EventDone, got: %+v", events)
	}
	lastMsg := steps.last()
	if lastMsg.Message.Role != llm.RoleAssistant || lastMsg.Message.Content != "summary of work" || len(lastMsg.Message.ToolCalls) != 0 {
		t.Fatalf("unexpected final history message: %+v", lastMsg)
	}
}

func TestAgentUnlimitedStepsByDefault(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call <= 25 {
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        fmt.Sprintf("c%d", call),
						Name:      "unknown",
						Arguments: fmt.Sprintf(`{"n":%d}`, call),
					}},
				}}, nil
			}
			return llm.ChatResponse{Message: llm.Message{
				Role:    llm.RoleAssistant,
				Content: "finished 25 steps",
			}}, nil
		},
	}

	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	steps := &stepRecorder{}
	_, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "go"}),
		OnMessage: steps.onMessage,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error with unlimited steps: %v", err)
	}
	if p.calls != 26 {
		t.Fatalf("expected 26 provider calls, got %d", p.calls)
	}
	if got := steps.last().Message.Content; got != "finished 25 steps" {
		t.Fatalf("unexpected final content: %q", got)
	}
}

func TestAgentRepeatedToolCallLoopDetected(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{Message: llm.Message{
				Role: llm.RoleAssistant,
				ToolCalls: []llm.ToolCall{{
					ID:        fmt.Sprintf("loop_%d", call),
					Name:      "unknown",
					Arguments: `{"x":1}`,
				}},
			}}, nil
		},
	}

	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	var events []Event
	steps := &stepRecorder{}
	_, err := ag.Run(context.Background(), RunRequest{
		Provider:  p,
		Model:     "test",
		Registry:  reg,
		History:   messagesHistory(llm.Message{Role: llm.RoleUser, Content: "loop"}),
		OnMessage: steps.onMessage,
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "repeated identical tool call") {
		t.Fatalf("expected repeated identical tool call error, got: %v", err)
	}
	if p.calls != maxRepeatedToolCalls {
		t.Fatalf("expected %d calls, got %d", maxRepeatedToolCalls, p.calls)
	}
	if len(steps.records) != 2*maxRepeatedToolCalls {
		t.Fatalf("every stopped step must persist assistant plus one result, got %+v", steps.records)
	}
	last := steps.last()
	if want := "[not run: " + err.Error() + "]"; last.Message.Role != llm.RoleTool || !last.IsError || last.Message.ToolCallID != "loop_5" || last.Message.Content != want {
		t.Fatalf("the unanswered call of the stopped step must carry the stop reason, got %+v want content %q", last, want)
	}
	if got := unansweredToolCalls(steps.messages()); len(got) != 0 {
		t.Fatalf("the persisted transcript must answer every tool call, got %v unanswered", got)
	}
	if got, want := strings.Join(eventTypes(events[len(events)-3:]), ","), "tool_call,tool_result,error"; got != want {
		t.Fatalf("the stopped step must report its unanswered call before the terminal error, got %s want %s", got, want)
	}
	if len(events) == 0 || events[len(events)-1].Type != EventError {
		t.Fatalf("expected the run to end with an error event, got %+v", events)
	}
}

func TestAgentContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			cancel()
			return llm.ChatResponse{Message: llm.Message{
				Role: llm.RoleAssistant,
				ToolCalls: []llm.ToolCall{{
					ID:        "c1",
					Name:      "unknown",
					Arguments: `{}`,
				}},
			}}, nil
		},
	}

	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	_, err := ag.Run(ctx, RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "cancel"}),
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestValidateRunRequestSubagentAndRegistryRequirements(t *testing.T) {
	p := &mockProvider{}
	reg := tool.NewRegistry()
	svc := stubSubagentService{}
	cases := []struct {
		name string
		req  RunRequest
		want string
	}{
		{
			name: "nil registry",
			req:  RunRequest{Provider: p, Model: "m"},
			want: "agent: registry is required",
		},
		{
			name: "service without session id",
			req:  RunRequest{Provider: p, Model: "m", Registry: reg, SubagentService: svc},
			want: "agent: session_id is required when subagents are available",
		},
		{
			name: "service with whitespace session id",
			req:  RunRequest{Provider: p, Model: "m", Registry: reg, SessionID: "   ", SubagentService: svc},
			want: "agent: session_id is required when subagents are available",
		},
		{
			name: "subagent without name",
			req:  RunRequest{Provider: p, Model: "m", Registry: reg, Subagent: &SubagentRole{}},
			want: "agent: subagent name is required",
		},
		{
			name: "subagent with whitespace name",
			req:  RunRequest{Provider: p, Model: "m", Registry: reg, Subagent: &SubagentRole{Name: "  "}},
			want: "agent: subagent name is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRunRequest(tc.req)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("ValidateRunRequest() error = %v, want %q", err, tc.want)
			}
		})
	}

	valid := RunRequest{
		Provider:        p,
		Model:           "m",
		Registry:        reg,
		SessionID:       "session-1",
		MaxDepth:        1,
		Subagent:        &SubagentRole{Name: "general", Instructions: "Work carefully."},
		SubagentService: svc,
	}
	if err := ValidateRunRequest(valid); err != nil {
		t.Fatalf("unexpected validation error for valid subagent request: %v", err)
	}
}

func TestRunFailFastValidation(t *testing.T) {
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	okProvider := func() *mockProvider {
		return &mockProvider{
			fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
			},
		}
	}

	cases := []struct {
		name  string
		build func(p llm.Provider) RunRequest
	}{
		{
			name: "nil provider",
			build: func(_ llm.Provider) RunRequest {
				return RunRequest{Registry: reg, Model: "m"}
			},
		},
		{
			name: "nil registry",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: "m"}
			},
		},
		{
			name: "empty model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Registry: reg, Provider: p, Model: ""}
			},
		},
		{
			name: "whitespace model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Registry: reg, Provider: p, Model: "   "}
			},
		},
		{
			name: "negative max_steps",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Registry: reg, Provider: p, Model: "m", MaxSteps: -1}
			},
		},
		{
			name: "negative context_window",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Registry: reg, Provider: p, Model: "m", ContextWindow: -1}
			},
		},
		{
			name: "negative base_message_index",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Registry: reg, Provider: p, Model: "m", BaseMessageIndex: -1}
			},
		},
		{
			name: "compaction enabled zero reserve_tokens",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry: reg,
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "m",
						KeepRecentTokens: 100,
						ReserveTokens:    0,
					},
				}
			},
		},
		{
			name: "compaction enabled negative reserve_tokens",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry: reg,
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "m",
						KeepRecentTokens: 100,
						ReserveTokens:    -1,
					},
				}
			},
		},
		{
			name: "compaction enabled missing provider",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry: reg,
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Model:            "m",
						KeepRecentTokens: 100,
						ReserveTokens:    100,
					},
				}
			},
		},
		{
			name: "compaction enabled empty model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry: reg,
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "",
						KeepRecentTokens: 100,
						ReserveTokens:    100,
					},
				}
			},
		},
		{
			name: "compaction enabled whitespace model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry: reg,
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "   ",
						KeepRecentTokens: 100,
						ReserveTokens:    100,
					},
				}
			},
		},
		{
			name: "compaction enabled zero keep_recent_tokens",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry: reg,
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "m",
						KeepRecentTokens: 0,
						ReserveTokens:    100,
					},
				}
			},
		},
		{
			name: "usage baseline negative index",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry:      reg,
					Provider:      p,
					Model:         "m",
					History:       messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}),
					UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 10}, Index: -1},
				}
			},
		},
		{
			name: "usage baseline index beyond history",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry:      reg,
					Provider:      p,
					Model:         "m",
					History:       messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}),
					UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 10}, Index: 1},
				}
			},
		},
		{
			name: "usage baseline with empty history",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Registry:      reg,
					Provider:      p,
					Model:         "m",
					UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 10}, Index: 0},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := okProvider()
			var events []Event
			_, err := ag.Run(context.Background(), tc.build(p), func(ev Event) {
				events = append(events, ev)
			})
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			if p.calls != 0 {
				t.Fatalf("expected 0 provider calls on validation error, got %d", p.calls)
			}
			if len(events) != 1 || events[0].Type != EventError || events[0].Error != err.Error() {
				t.Fatalf("expected a single error event carrying the validation error, got %+v (err=%v)", events, err)
			}
		})
	}
}

func TestRunValidationAllowsValidBoundaries(t *testing.T) {
	p := &mockProvider{}
	reg := tool.NewRegistry()

	t.Run("disabled compaction allows zero reserve_tokens", func(t *testing.T) {
		err := ValidateRunRequest(RunRequest{
			Registry: reg,
			Provider: p,
			Model:    "m",
			History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}),
			Compaction: &CompactionRunConfig{
				Enabled:          false,
				Provider:         p,
				Model:            "m",
				KeepRecentTokens: 100,
				ReserveTokens:    0,
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("usage baseline may point at last history message", func(t *testing.T) {
		history := messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}, llm.Message{Role: llm.RoleAssistant, Content: "there"})
		err := ValidateRunRequest(RunRequest{
			Registry:      reg,
			Provider:      p,
			Model:         "m",
			History:       history,
			UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 12}, Index: len(history) - 1},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("enabled compaction allows zero context_window", func(t *testing.T) {
		err := ValidateRunRequest(RunRequest{
			Registry:      reg,
			Provider:      p,
			Model:         "m",
			History:       messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}),
			ContextWindow: 0,
			Compaction: &CompactionRunConfig{
				Enabled:          true,
				Provider:         p,
				Model:            "m",
				KeepRecentTokens: 100,
				ReserveTokens:    50,
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestRunUsageBaselineSeedsContextEstimate(t *testing.T) {
	newProvider := func() *mockProvider {
		return &mockProvider{
			fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if req.Messages[0].Content == summarizationSystemPrompt {
					return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nSeeded summary"}}, nil
				}
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
			},
		}
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("first", 9)},
		{Role: llm.RoleAssistant, Content: strings.Repeat("second", 8)},
		{Role: llm.RoleUser, Content: strings.Repeat("third", 10)},
	}
	run := func(p llm.Provider, baseline *UsageBaseline) []Event {
		t.Helper()
		var events []Event
		_, err := ag.Run(context.Background(), RunRequest{
			Provider:      p,
			Model:         "m",
			Registry:      reg,
			History:       messagesHistory(history...),
			UsageBaseline: baseline,
			ContextWindow: 1000,
			Compaction: &CompactionRunConfig{
				Enabled:          true,
				Provider:         p,
				Model:            "m",
				ReserveTokens:    50,
				KeepRecentTokens: 10,
			},
		}, func(ev Event) { events = append(events, ev) })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return events
	}

	withoutBaseline := run(newProvider(), nil)
	if hasEvent(withoutBaseline, EventCompactionStart) {
		t.Fatalf("short history must stay under the threshold without a baseline: %+v", eventTypes(withoutBaseline))
	}

	withBaseline := run(newProvider(), &UsageBaseline{Usage: llm.Usage{TotalTokens: 990}, Index: 1})
	if !hasEvent(withBaseline, EventCompactionStart) || !hasEvent(withBaseline, EventCompactionEnd) {
		t.Fatalf("expected baseline usage to trigger auto compaction: %+v", eventTypes(withBaseline))
	}
}

func hasEvent(events []Event, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func eventTypes(events []Event) []string {
	types := make([]string, len(events))
	for i, ev := range events {
		types[i] = ev.Type
	}
	return types
}

func TestRunStepCallbacksAndEventOrder(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(tool.NewWriteTool(dir))
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{
					Message: llm.Message{
						Role: llm.RoleAssistant,
						ToolCalls: []llm.ToolCall{{
							ID:        "c1",
							Name:      "write",
							Arguments: `{"path":"a.txt","content":"hi"}`,
						}},
					},
					Usage: llm.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
				}, nil
			}
			return llm.ChatResponse{
				Message: llm.Message{
					Role:    llm.RoleAssistant,
					Content: "done",
				},
				Usage: llm.Usage{PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30},
			}, nil
		},
	}

	ag := mustNewAgent(t, Config{})
	var trace []string
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "write a file"}),
		OnMessage: func(record MessageRecord) error {
			trace = append(trace, "on_step:"+string(record.Message.Role))
			return nil
		},
	}, func(ev Event) {
		trace = append(trace, "event:"+ev.Type)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := strings.Join([]string{
		"event:" + EventStepStart,
		"event:" + EventUsage,
		"on_step:assistant",
		"event:" + EventToolCall,
		"event:" + EventToolResult,
		"on_step:tool",
		"event:" + EventStepStart,
		"on_step:assistant",
		"event:" + EventUsage,
		"event:" + EventDone,
	}, ",")
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("trace mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestRunCapsLiveToolOutput(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(newShellTool(t, dir, dir))
	ag := mustNewAgent(t, Config{})
	fr := &fakeRunner{info: runner.Info{ID: "fake", CommandHint: "fake -c"}, output: strings.Repeat("x", 1500000)}
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{
					Role:      llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{ID: "n1", Name: "shell", Arguments: `{"command":"noise"}`}},
				}}, nil
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
		},
	}

	var deltas []Event
	var results []Event
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		Shell:    fr,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "make noise"}),
	}, func(ev Event) {
		switch ev.Type {
		case EventToolOutputDelta:
			deltas = append(deltas, ev)
		case EventToolResult:
			results = append(results, ev)
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].IsError || !strings.Contains(results[0].Output, "Output truncated") {
		t.Fatalf("the noisy command must finish with a truncated result, got %+v", results)
	}
	if fr.runs != 1 || len(fr.commands) != 1 || fr.commands[0] != "noise" {
		t.Fatalf("expected the request runner to execute the noisy command, got runs=%d commands=%v", fr.runs, fr.commands)
	}
	total := 0
	for _, d := range deltas {
		total += len(d.Output)
	}
	if total > maxLiveToolOutputBytes+len(liveOutputPausedNote) || total < maxLiveToolOutputBytes/2 {
		t.Fatalf("expected live output to stop around %d bytes, got %d bytes in %d deltas", maxLiveToolOutputBytes, total, len(deltas))
	}
	last := deltas[len(deltas)-1]
	if !strings.Contains(last.Output, "live output paused") {
		t.Fatalf("expected the final delta to explain the pause, got %q", last.Output)
	}
}

func TestRunFailsFastWhenStepPersistenceFails(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if onDelta != nil {
				onDelta(llm.StreamDelta{Content: "partial"})
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "partial"}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	var events []Event
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "hi"}),
		OnMessage: func(MessageRecord) error {
			return errors.New("disk full")
		},
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "persist step messages: disk full") {
		t.Fatalf("expected the persistence failure to fail the run, got %v", err)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,assistant_delta,error"; got != want {
		t.Fatalf("expected no done event after a persistence failure, got %s want %s", got, want)
	}
}

func TestRunClampsAutoCompactionReserveForSmallContextWindows(t *testing.T) {
	compactions := 0
	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				compactions++
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nsmall window summary"}}, nil
			}
			if call != 2 {
				t.Fatalf("expected the post-compaction chat call to be second, got call %d", call)
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "finished"}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: "old"},
		{Role: llm.RoleAssistant, Content: "reply"},
		{Role: llm.RoleUser, Content: strings.Repeat("x", 600)},
	}
	var events []Event
	res, err := ag.Run(context.Background(), RunRequest{
		Provider:      p,
		Model:         "test",
		Registry:      reg,
		History:       messagesHistory(history...),
		ContextWindow: 100,
		Compaction: &CompactionRunConfig{
			Enabled:          true,
			Provider:         p,
			Model:            "test",
			ReserveTokens:    16384,
			KeepRecentTokens: 10,
		},
	}, func(ev Event) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("run with small context window: %v", err)
	}
	if compactions != 1 || res.Message.Content != "finished" {
		t.Fatalf("expected one auto compaction before chat, compactions=%d result=%+v", compactions, res.Message)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,compaction_start,compaction_end,usage,done"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if events[2].Compaction == nil || events[2].Compaction.Summary == "" {
		t.Fatalf("expected the clamped auto compaction to emit a compaction payload, got %+v", events[2])
	}
}

func TestRunFailsFastWhenAutoCompactionFails(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				return llm.ChatResponse{}, errors.New("summarizer offline")
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "should not run"}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("old ", 200)},
		{Role: llm.RoleAssistant, Content: strings.Repeat("reply ", 200)},
		{Role: llm.RoleUser, Content: "next"},
	}
	var events []Event
	_, err := ag.Run(context.Background(), RunRequest{
		Provider:      p,
		Model:         "test",
		Registry:      reg,
		History:       messagesHistory(history...),
		ContextWindow: 100,
		Compaction: &CompactionRunConfig{
			Enabled:          true,
			Provider:         p,
			Model:            "test",
			ReserveTokens:    10,
			KeepRecentTokens: 10,
		},
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "auto compaction: compaction") || !strings.Contains(err.Error(), "summarizer offline") {
		t.Fatalf("expected the compaction failure to fail the run, got %v", err)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,compaction_start,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if p.calls != 1 {
		t.Fatalf("expected only the failed summarization call, got %d provider calls", p.calls)
	}
}

func TestRunContinuesWhenAutoCompactionHasNothingToCompact(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				return llm.ChatResponse{}, errors.New("summarizer must not be called")
			}
			if call != 1 {
				t.Fatalf("unexpected extra provider call %d", call)
			}
			if onDelta != nil {
				onDelta(llm.StreamDelta{Content: "answered"})
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "answered"}}, nil
		},
	}
	reg := tool.NewRegistry()
	ag := mustNewAgent(t, Config{})
	var events []Event
	_, err := ag.Run(context.Background(), RunRequest{
		Provider:      p,
		Model:         "test",
		Registry:      reg,
		History:       messagesHistory(llm.Message{Role: llm.RoleUser, Content: strings.Repeat("huge ", 200)}),
		ContextWindow: 100,
		Compaction: &CompactionRunConfig{
			Enabled:          true,
			Provider:         p,
			Model:            "test",
			ReserveTokens:    10,
			KeepRecentTokens: 10,
		},
	}, func(ev Event) { events = append(events, ev) })
	if err != nil {
		t.Fatalf("expected the run to proceed without a cut point, got %v", err)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,compaction_start,compaction_end,assistant_delta,usage,done"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if last := events[2]; last.Compaction != nil {
		t.Fatalf("a skipped compaction must not carry a compaction payload: %+v", last)
	}
}

func TestRunReportsOverflowRecoveryFailureWithBothCauses(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				return llm.ChatResponse{}, errors.New("summarizer offline")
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
		Compaction: &CompactionRunConfig{Enabled: true, Provider: p, Model: "test", ReserveTokens: 10, KeepRecentTokens: 10},
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "context_length_exceeded") || !strings.Contains(err.Error(), "summarizer offline") {
		t.Fatalf("expected both the overflow and the recovery failure in the error, got %v", err)
	}
	if !llm.IsContextOverflowError(err) {
		t.Fatalf("expected the error to keep identifying the context overflow, got %v", err)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,compaction_start,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
}

func TestRunNamesAnOverflowRecoveryThatFoundNothingToCompact(t *testing.T) {
	overflowErr := errors.New("openai provider: HTTP 400: context_length_exceeded")
	cases := []struct {
		name       string
		history    []llm.Message
		summarizer func() error
		wantCalls  int
	}{
		{
			name: "summarizer reports nothing to compact",
			history: []llm.Message{
				{Role: llm.RoleUser, Content: "first"},
				{Role: llm.RoleAssistant, Content: "second"},
				{Role: llm.RoleUser, Content: "third"},
			},
			summarizer: func() error { return fmt.Errorf("provider refused: %w", ErrNothingToCompact) },
			wantCalls:  2,
		},
		{
			name:       "no history to summarize",
			history:    nil,
			summarizer: func() error { return errors.New("the summarizer must not be called without history") },
			wantCalls:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &mockProvider{
				fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
					if req.Messages[0].Content == summarizationSystemPrompt {
						return llm.ChatResponse{}, tc.summarizer()
					}
					return llm.ChatResponse{}, overflowErr
				},
			}
			reg := tool.NewRegistry()
			ag := mustNewAgent(t, Config{})
			var events []Event
			_, err := ag.Run(context.Background(), RunRequest{
				Provider: p,
				Model:    "test",
				Registry: reg,
				History:  messagesHistory(tc.history...),
				Compaction: &CompactionRunConfig{
					Enabled:          true,
					Provider:         p,
					Model:            "test",
					ReserveTokens:    10,
					KeepRecentTokens: 10,
				},
			}, func(ev Event) { events = append(events, ev) })

			want := overflowErr.Error() + "; overflow recovery found nothing to compact"
			if err == nil || err.Error() != want {
				t.Fatalf("the error must keep the overflow and name the empty recovery, got %v\nwant %s", err, want)
			}
			if !llm.IsContextOverflowError(err) {
				t.Fatalf("the error must still identify the context overflow, got %v", err)
			}
			if got, wantEvents := strings.Join(eventTypes(events), ","), "step_start,compaction_start,error"; got != wantEvents {
				t.Fatalf("event stream mismatch: got %s want %s", got, wantEvents)
			}
			if last := events[len(events)-1]; last.Error != want {
				t.Fatalf("the terminal event must carry the exact error, got %+v", last)
			}
			if p.calls != tc.wantCalls {
				t.Fatalf("expected %d provider calls, got %d", tc.wantCalls, p.calls)
			}
		})
	}
}

func TestRunPrefixesACompactionPersistenceFailureOnce(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "## Goal\nSummary"}}, nil
			}
			return llm.ChatResponse{}, errors.New("the turn must stop at the failed compaction write")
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
			llm.Message{Role: llm.RoleUser, Content: strings.Repeat("old ", 400)},
			llm.Message{Role: llm.RoleAssistant, Content: strings.Repeat("reply ", 400)},
			llm.Message{Role: llm.RoleUser, Content: "next"},
		),
		ContextWindow: 200,
		Compaction: &CompactionRunConfig{
			Enabled:          true,
			Provider:         p,
			Model:            "test",
			ReserveTokens:    50,
			KeepRecentTokens: 10,
		},
		OnCompaction: func(CompactionResult) error { return errors.New("disk full") },
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || err.Error() != "auto compaction: disk full" {
		t.Fatalf("the agent must prefix the persistence failure exactly once; the runtime adds the persist prefix, got %v", err)
	}
	if got, want := strings.Join(eventTypes(events), ","), "step_start,compaction_start,error"; got != want {
		t.Fatalf("event stream mismatch: got %s want %s", got, want)
	}
	if last := events[len(events)-1]; last.Error != err.Error() {
		t.Fatalf("the terminal event must carry the error text, got %+v", last)
	}
}

func TestRunUsesRequestRegistryForSpecsAndExecution(t *testing.T) {
	ag := mustNewAgent(t, Config{})
	run := func(t *testing.T, toolName string) RunResult {
		t.Helper()
		rec := &recordingTool{name: toolName}
		reg := tool.NewRegistry(rec)
		var seenSpecs []string
		var seenOutput string
		p := &mockProvider{
			fn: func(_ context.Context, call int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				if call == 1 {
					for _, spec := range req.Tools {
						seenSpecs = append(seenSpecs, spec.Name)
					}
					return llm.ChatResponse{Message: llm.Message{
						Role:      llm.RoleAssistant,
						ToolCalls: []llm.ToolCall{{ID: "c1", Name: toolName, Arguments: "{}"}},
					}}, nil
				}
				seenOutput = req.Messages[len(req.Messages)-1].Content
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
			},
		}
		res, err := ag.Run(context.Background(), RunRequest{
			Provider: p,
			Model:    "test",
			Registry: reg,
			History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "go"}),
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got, want := strings.Join(seenSpecs, ","), toolName; got != want {
			t.Fatalf("provider specs = %q, want %q", got, want)
		}
		if rec.calls != 1 {
			t.Fatalf("tool executions = %d, want 1", rec.calls)
		}
		if seenOutput != toolName+" output" {
			t.Fatalf("tool output = %q, want %q", seenOutput, toolName+" output")
		}
		if res.Message.Content != "done" {
			t.Fatalf("final content = %q, want done", res.Message.Content)
		}
		return res
	}
	run(t, "alpha")
	run(t, "beta")
}

func TestRunReturnsFinalAssistantMessage(t *testing.T) {
	reg := tool.NewRegistry(&recordingTool{name: "probe"})
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{
					Role:      llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{ID: "c1", Name: "probe", Arguments: "{}"}},
				}}, nil
			}
			return llm.ChatResponse{Message: llm.Message{
				Role:      llm.RoleAssistant,
				Reasoning: "private reasoning",
				Content:   "final report",
			}}, nil
		},
	}
	ag := mustNewAgent(t, Config{})
	res, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		Registry: reg,
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "go"}),
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Message.Role != llm.RoleAssistant || res.Message.Content != "final report" || len(res.Message.ToolCalls) != 0 {
		t.Fatalf("unexpected result message: %+v", res.Message)
	}
}

func TestRunReturnsZeroResultOnError(t *testing.T) {
	ag := mustNewAgent(t, Config{})
	p := &mockProvider{
		fn: func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return llm.ChatResponse{}, errors.New("provider down")
		},
	}
	failing := RunRequest{
		Provider: p,
		Model:    "test",
		Registry: tool.NewRegistry(),
		History:  messagesHistory(llm.Message{Role: llm.RoleUser, Content: "go"}),
	}
	res, err := ag.Run(context.Background(), failing, nil)
	if err == nil {
		t.Fatal("expected provider error")
	}
	if !reflect.DeepEqual(res, RunResult{}) {
		t.Fatalf("provider error must return zero RunResult, got %+v", res)
	}
	invalid := RunRequest{Provider: p, Model: "test"}
	res, err = ag.Run(context.Background(), invalid, nil)
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !reflect.DeepEqual(res, RunResult{}) {
		t.Fatalf("validation error must return zero RunResult, got %+v", res)
	}
}
