package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"goru/internal/llm"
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

func (r *stepRecorder) onStep(records []MessageRecord) error {
	r.batches = append(r.batches, records)
	r.records = append(r.records, records...)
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

func mustNewAgent(t *testing.T, cfg Config) *Agent {
	t.Helper()
	ag, err := New(cfg)
	if err != nil {
		t.Fatalf("New(%+v): %v", cfg, err)
	}
	return ag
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

	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	var events []Event
	steps := &stepRecorder{}
	err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		MaxSteps:       10,
		History:        []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
		OnStepMessages: steps.onStep,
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

	ag := mustNewAgent(t, Config{Registry: reg, Workdir: dir})
	var types []string
	var sawToolErr bool
	err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "do it"}},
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
	reg := tool.NewRegistry(tool.NewBashToolWithOptions(tool.BashOptions{Workdir: dir}))

	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "b1",
						Name:      "bash",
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

	ag := mustNewAgent(t, Config{Registry: reg, Workdir: dir})
	var streamed strings.Builder
	var sawDelta bool
	err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "run"}},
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

	ag := mustNewAgent(t, Config{Registry: reg})
	var events []Event
	steps := &stepRecorder{}
	err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		MaxSteps:       3,
		History:        []llm.Message{{Role: llm.RoleUser, Content: "work"}},
		OnStepMessages: steps.onStep,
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

	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	steps := &stepRecorder{}
	err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		History:        []llm.Message{{Role: llm.RoleUser, Content: "go"}},
		OnStepMessages: steps.onStep,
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

	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	var events []Event
	steps := &stepRecorder{}
	err := ag.Run(context.Background(), RunRequest{
		Provider:       p,
		Model:          "test",
		History:        []llm.Message{{Role: llm.RoleUser, Content: "loop"}},
		OnStepMessages: steps.onStep,
	}, func(ev Event) { events = append(events, ev) })
	if err == nil || !strings.Contains(err.Error(), "repeated identical tool call") {
		t.Fatalf("expected repeated identical tool call error, got: %v", err)
	}
	if p.calls != maxRepeatedToolCalls {
		t.Fatalf("expected %d calls, got %d", maxRepeatedToolCalls, p.calls)
	}
	if len(steps.batches) != maxRepeatedToolCalls || len(steps.records) != 2*maxRepeatedToolCalls {
		t.Fatalf("every stopped step must still be persisted as assistant plus one result, got %d batches %+v", len(steps.batches), steps.records)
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

	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	err := ag.Run(ctx, RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "cancel"}},
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestNewFailFastNilRegistry(t *testing.T) {
	ag, err := New(Config{})
	if err == nil || ag != nil {
		t.Fatalf("expected error and nil agent for nil registry, got ag=%v err=%v", ag, err)
	}
}

func TestRunFailFastValidation(t *testing.T) {
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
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
				return RunRequest{Model: "m"}
			},
		},
		{
			name: "empty model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: ""}
			},
		},
		{
			name: "whitespace model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: "   "}
			},
		},
		{
			name: "negative max_steps",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: "m", MaxSteps: -1}
			},
		},
		{
			name: "negative context_window",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: "m", ContextWindow: -1}
			},
		},
		{
			name: "negative base_message_index",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: "m", BaseMessageIndex: -1}
			},
		},
		{
			name: "compaction nil provider",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Model:            "m",
						KeepRecentTokens: 100,
						ReserveTokens:    50,
					},
				}
			},
		},
		{
			name: "compaction empty model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "",
						KeepRecentTokens: 100,
						ReserveTokens:    50,
					},
				}
			},
		},
		{
			name: "compaction whitespace model",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            " \t ",
						KeepRecentTokens: 100,
						ReserveTokens:    50,
					},
				}
			},
		},
		{
			name: "compaction zero keep_recent_tokens",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "m",
						KeepRecentTokens: 0,
						ReserveTokens:    50,
					},
				}
			},
		},
		{
			name: "compaction negative keep_recent_tokens",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider: p,
					Model:    "m",
					Compaction: &CompactionRunConfig{
						Enabled:          true,
						Provider:         p,
						Model:            "m",
						KeepRecentTokens: -5,
						ReserveTokens:    50,
					},
				}
			},
		},
		{
			name: "compaction enabled zero reserve_tokens",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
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
			name: "usage baseline negative index",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider:      p,
					Model:         "m",
					History:       []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
					UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 10}, Index: -1},
				}
			},
		},
		{
			name: "usage baseline index beyond history",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
					Provider:      p,
					Model:         "m",
					History:       []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
					UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 10}, Index: 1},
				}
			},
		},
		{
			name: "usage baseline with empty history",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{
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
			err := ag.Run(context.Background(), tc.build(p), func(ev Event) {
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	newOKProvider := func() *mockProvider {
		return &mockProvider{
			fn: func(_ context.Context, _ int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
				return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
			},
		}
	}

	t.Run("disabled compaction allows zero reserve_tokens", func(t *testing.T) {
		p := newOKProvider()
		err := ag.Run(context.Background(), RunRequest{
			Provider: p,
			Model:    "m",
			History:  []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
			Compaction: &CompactionRunConfig{
				Enabled:          false,
				Provider:         p,
				Model:            "m",
				KeepRecentTokens: 100,
				ReserveTokens:    0,
			},
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.calls != 1 {
			t.Fatalf("expected 1 call, got %d", p.calls)
		}
	})

	t.Run("usage baseline may point at last history message", func(t *testing.T) {
		p := newOKProvider()
		history := []llm.Message{{Role: llm.RoleUser, Content: "hi"}, {Role: llm.RoleAssistant, Content: "there"}}
		err := ag.Run(context.Background(), RunRequest{
			Provider:      p,
			Model:         "m",
			History:       history,
			UsageBaseline: &UsageBaseline{Usage: llm.Usage{TotalTokens: 12}, Index: len(history) - 1},
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.calls != 1 {
			t.Fatalf("expected 1 call, got %d", p.calls)
		}
	})

	t.Run("enabled compaction allows zero context_window", func(t *testing.T) {
		p := newOKProvider()
		err := ag.Run(context.Background(), RunRequest{
			Provider:      p,
			Model:         "m",
			History:       []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
			ContextWindow: 0,
			Compaction: &CompactionRunConfig{
				Enabled:          true,
				Provider:         p,
				Model:            "m",
				KeepRecentTokens: 100,
				ReserveTokens:    50,
			},
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.calls != 1 {
			t.Fatalf("expected 1 call, got %d", p.calls)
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("first", 9)},
		{Role: llm.RoleAssistant, Content: strings.Repeat("second", 8)},
		{Role: llm.RoleUser, Content: strings.Repeat("third", 10)},
	}
	run := func(p llm.Provider, baseline *UsageBaseline) []Event {
		t.Helper()
		var events []Event
		err := ag.Run(context.Background(), RunRequest{
			Provider:      p,
			Model:         "m",
			History:       history,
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

	ag := mustNewAgent(t, Config{Registry: reg, Workdir: dir})
	var trace []string
	err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "write a file"}},
		OnStepMessages: func(records []MessageRecord) error {
			roles := make([]string, len(records))
			for i, r := range records {
				roles[i] = string(r.Message.Role)
			}
			trace = append(trace, "on_step:"+strings.Join(roles, "+"))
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
		"event:" + EventToolCall,
		"event:" + EventToolResult,
		"on_step:assistant+tool",
		"event:" + EventStepStart,
		"on_step:assistant",
		"event:" + EventUsage,
		"event:" + EventDone,
	}, ",")
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("trace mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

type noisyTool struct{}

func (noisyTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{Name: "noisy", Description: "emits a large live output", Parameters: map[string]any{"type": "object"}}
}

func (noisyTool) Execute(ctx context.Context, _ json.RawMessage) tool.Result {
	chunk := strings.Repeat("x", 64*1024)
	for i := 0; i < 48; i++ {
		tool.EmitOutput(ctx, chunk)
	}
	return tool.Result{Output: "finished"}
}

func TestRunCapsLiveToolOutput(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if call == 1 {
				return llm.ChatResponse{Message: llm.Message{
					Role:      llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{ID: "n1", Name: "noisy", Arguments: "{}"}},
				}}, nil
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
		},
	}
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry(noisyTool{})})

	var deltas []Event
	err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "make noise"}},
	}, func(ev Event) {
		if ev.Type == EventToolOutputDelta {
			deltas = append(deltas, ev)
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	var events []Event
	err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
		OnStepMessages: func([]MessageRecord) error {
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

func TestRunFailsFastWhenAutoCompactionFails(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
			if req.Messages[0].Content == summarizationSystemPrompt {
				return llm.ChatResponse{}, errors.New("summarizer offline")
			}
			return llm.ChatResponse{Message: llm.Message{Role: llm.RoleAssistant, Content: "should not run"}}, nil
		},
	}
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: strings.Repeat("old ", 200)},
		{Role: llm.RoleAssistant, Content: strings.Repeat("reply ", 200)},
		{Role: llm.RoleUser, Content: "next"},
	}
	var events []Event
	err := ag.Run(context.Background(), RunRequest{
		Provider:      p,
		Model:         "test",
		History:       history,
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
	ag := mustNewAgent(t, Config{Registry: tool.NewRegistry()})
	var events []Event
	err := ag.Run(context.Background(), RunRequest{
		Provider:      p,
		Model:         "test",
		History:       []llm.Message{{Role: llm.RoleUser, Content: strings.Repeat("huge ", 200)}},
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
