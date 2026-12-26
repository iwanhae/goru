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

	ag := New(Config{Provider: p, Registry: tool.NewRegistry(), Model: "test", MaxSteps: 10})
	var events []Event
	history, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "hi"}}, func(ev Event) {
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

	ag := New(Config{Provider: p, Registry: reg, Model: "test", Workdir: dir})
	var types []string
	var sawToolErr bool
	_, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "do it"}}, func(ev Event) {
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

	ag := New(Config{Provider: p, Registry: reg, Model: "test", Workdir: dir})
	var streamed strings.Builder
	var sawDelta bool
	_, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "run"}}, func(ev Event) {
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
				Role:    llm.RoleAssistant,
				Content: "summary of work",
				// Even if a model ignores Tools: nil, agent must strip tool calls on the final step.
				ToolCalls: []llm.ToolCall{{ID: "ignored", Name: "read", Arguments: `{"path":"."}`}},
			}}, nil
		},
	}

	ag := New(Config{Provider: p, Registry: reg, MaxSteps: 3})
	var events []Event
	history, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "work"}}, func(ev Event) {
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

	ag := New(Config{Provider: p, Registry: tool.NewRegistry()})
	history, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "go"}}, nil)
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

	ag := New(Config{Provider: p, Registry: tool.NewRegistry()})
	history, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "loop"}}, nil)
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

	ag := New(Config{Provider: p, Registry: tool.NewRegistry()})
	_, err := ag.Run(ctx, []llm.Message{{Role: llm.RoleUser, Content: "cancel"}}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}
