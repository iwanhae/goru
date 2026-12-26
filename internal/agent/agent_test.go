package agent

import (
	"context"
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
	history, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		MaxSteps: 10,
		History:  []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
	}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(history) != 2 || history[1].Content != "hello user" || history[1].Reasoning != "thinking..." {
		t.Fatalf("unexpected history: %+v", history)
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
	_, err := ag.Run(context.Background(), RunRequest{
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
	reg := tool.NewRegistry(tool.NewBashTool(dir))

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
	_, err := ag.Run(context.Background(), RunRequest{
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
	history, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		MaxSteps: 3,
		History:  []llm.Message{{Role: llm.RoleUser, Content: "work"}},
	}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("expected graceful stop without error, got: %v", err)
	}
	if len(events) == 0 || events[len(events)-1].Type != EventDone {
		t.Fatalf("expected final EventDone, got: %+v", events)
	}
	lastMsg := history[len(history)-1]
	if lastMsg.Role != llm.RoleAssistant || lastMsg.Content != "summary of work" || len(lastMsg.ToolCalls) != 0 {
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
	history, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "go"}},
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error with unlimited steps: %v", err)
	}
	if p.calls != 26 {
		t.Fatalf("expected 26 provider calls, got %d", p.calls)
	}
	if got := history[len(history)-1].Content; got != "finished 25 steps" {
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
	history, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "loop"}},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "repeated identical tool call") {
		t.Fatalf("expected repeated identical tool call error, got: %v", err)
	}
	if p.calls != maxRepeatedToolCalls {
		t.Fatalf("expected %d calls, got %d", maxRepeatedToolCalls, p.calls)
	}
	last := history[len(history)-1]
	if last.Role == llm.RoleAssistant && len(last.ToolCalls) > 0 {
		t.Fatalf("expected no dangling tool_calls in history, got: %+v", last)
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
	_, err := ag.Run(ctx, RunRequest{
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
			name: "negative base_message_offset",
			build: func(p llm.Provider) RunRequest {
				return RunRequest{Provider: p, Model: "m", BaseMessageOffset: -1}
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
			_, err := ag.Run(context.Background(), tc.build(p), func(ev Event) {
				events = append(events, ev)
			})
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			if p.calls != 0 {
				t.Fatalf("expected 0 provider calls on validation error, got %d", p.calls)
			}
			if len(events) != 0 {
				t.Fatalf("expected 0 events emitted on validation error, got %+v", events)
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
		_, err := ag.Run(context.Background(), RunRequest{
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
		_, err := ag.Run(context.Background(), RunRequest{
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
		_, err := ag.Run(context.Background(), RunRequest{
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
		_, err := ag.Run(context.Background(), RunRequest{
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
	_, err := ag.Run(context.Background(), RunRequest{
		Provider: p,
		Model:    "test",
		History:  []llm.Message{{Role: llm.RoleUser, Content: "write a file"}},
		OnStepMessages: func(records []MessageRecord) {
			roles := make([]string, len(records))
			for i, r := range records {
				roles[i] = string(r.Message.Role)
			}
			trace = append(trace, "on_step:"+strings.Join(roles, "+"))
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
