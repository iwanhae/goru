package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"goru/internal/llm"
	"goru/internal/tool"
)

type mockProvider struct {
	fn func(ctx context.Context, call int, req llm.ChatRequest) (llm.ChatResponse, error)
	calls int
}

func (m *mockProvider) Chat(ctx context.Context, req llm.ChatRequest) (llm.ChatResponse, error) {
	m.calls++
	return m.fn(ctx, m.calls, req)
}

func TestAgentSingleTurn(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, req llm.ChatRequest) (llm.ChatResponse, error) {
			if len(req.Messages) == 0 || req.Messages[0].Role != llm.RoleSystem {
				t.Fatalf("expected system prompt as first message")
			}
			return llm.ChatResponse{
				Message: llm.Message{Role: llm.RoleAssistant, Content: "hello user"},
			}, nil
		},
	}

	ag := New(Config{Provider: p, Registry: tool.NewRegistry(), Model: "test"})
	var events []Event
	history, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "hi"}}, func(ev Event) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(history) != 2 || history[1].Content != "hello user" {
		t.Fatalf("unexpected history: %+v", history)
	}
	if len(events) != 2 || events[0].Type != EventAssistantText || events[1].Type != EventDone {
		t.Fatalf("unexpected events: %+v", events)
	}
}

func TestAgentMultiTurnWriteReadAndErrorRecovery(t *testing.T) {
	dir := t.TempDir()
	reg := tool.NewRegistry(tool.NewWriteTool(dir), tool.NewReadTool(dir))

	p := &mockProvider{
		fn: func(_ context.Context, call int, req llm.ChatRequest) (llm.ChatResponse, error) {
			switch call {
			case 1:
				// Write a file.
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "c1",
						Name:      "write",
						Arguments: `{"path":"note.txt","content":"secret42"}`,
					}},
				}}, nil
			case 2:
				// Try reading a missing file first to exercise error feedback.
				return llm.ChatResponse{Message: llm.Message{
					Role: llm.RoleAssistant,
					ToolCalls: []llm.ToolCall{{
						ID:        "c2",
						Name:      "read",
						Arguments: `{"path":"missing.txt"}`,
					}},
				}}, nil
			case 3:
				// Verify error was passed back as tool message, then read the right file.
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
		EventToolCall, EventToolResult,
		EventToolCall, EventToolResult,
		EventToolCall, EventToolResult,
		EventAssistantText, EventDone,
	}, ",")
	if got := strings.Join(types, ","); got != want {
		t.Fatalf("events mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestAgentMaxStepsExceeded(t *testing.T) {
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest) (llm.ChatResponse, error) {
			return llm.ChatResponse{Message: llm.Message{
				Role: llm.RoleAssistant,
				ToolCalls: []llm.ToolCall{{
					ID:        "loop",
					Name:      "unknown",
					Arguments: `{}`,
				}},
			}}, nil
		},
	}

	ag := New(Config{Provider: p, Registry: tool.NewRegistry(), MaxSteps: 3})
	_, err := ag.Run(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "loop"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "max steps") {
		t.Fatalf("expected max steps error, got: %v", err)
	}
}

func TestAgentContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &mockProvider{
		fn: func(_ context.Context, _ int, _ llm.ChatRequest) (llm.ChatResponse, error) {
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
