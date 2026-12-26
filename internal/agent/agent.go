package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/tool"
)

const (
	defaultMaxSteps = 20

	EventStepStart       = "step_start"
	EventReasoningDelta  = "reasoning_delta"
	EventAssistantDelta  = "assistant_delta"
	EventToolCall        = "tool_call"
	EventToolOutputDelta = "tool_output_delta"
	EventToolResult      = "tool_result"
	EventDone            = "done"
	EventError           = "error"
)

// Event represents a real-time event emitted during an agent run.
type Event struct {
	Type       string `json:"type"`
	Step       int    `json:"step,omitempty"`
	MaxSteps   int    `json:"max_steps,omitempty"`
	Text       string `json:"text,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Output     string `json:"output,omitempty"`
	IsError    bool   `json:"is_error,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Config configures an Agent.
type Config struct {
	Provider     llm.Provider
	Registry     *tool.Registry
	Model        string
	Workdir      string
	SystemPrompt string
	MaxSteps     int
}

// Agent runs a ReAct tool-calling loop over a Provider and Tool Registry.
type Agent struct {
	provider     llm.Provider
	registry     *tool.Registry
	model        string
	workdir      string
	systemPrompt string
	maxSteps     int
}

// New creates a new Agent instance.
func New(cfg Config) *Agent {
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultMaxSteps
	}
	reg := cfg.Registry
	if reg == nil {
		reg = tool.NewRegistry()
	}
	prompt := strings.TrimSpace(cfg.SystemPrompt)
	if prompt == "" {
		prompt = buildDefaultSystemPrompt(cfg.Workdir, reg.Names())
	}
	return &Agent{
		provider:     cfg.Provider,
		registry:     reg,
		model:        cfg.Model,
		workdir:      cfg.Workdir,
		systemPrompt: prompt,
		maxSteps:     maxSteps,
	}
}

func buildDefaultSystemPrompt(workdir string, tools []string) string {
	var b strings.Builder
	b.WriteString("You are goru, a concise local AI coding agent.\n")
	if workdir != "" {
		fmt.Fprintf(&b, "Working directory: %s\n", workdir)
	}
	if len(tools) > 0 {
		fmt.Fprintf(&b, "Available tools: %s\n", strings.Join(tools, ", "))
	}
	b.WriteString("Use tools directly to inspect and modify files or run commands when needed. Be concise and accurate in your final answer.")
	return b.String()
}

// Run executes the agent loop starting from history and emits events via onEvent.
// It returns the updated conversation history (excluding the injected system prompt).
func (a *Agent) Run(ctx context.Context, history []llm.Message, onEvent func(Event)) ([]llm.Message, error) {
	emit := func(ev Event) {
		if onEvent != nil {
			onEvent(ev)
		}
	}

	messages := make([]llm.Message, len(history))
	copy(messages, history)

	specs := a.registry.Specs()

	for step := 0; step < a.maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			emit(Event{Type: EventError, Error: err.Error()})
			return messages, err
		}

		emit(Event{
			Type:     EventStepStart,
			Step:     step + 1,
			MaxSteps: a.maxSteps,
		})

		reqMsgs := make([]llm.Message, 0, len(messages)+1)
		if a.systemPrompt != "" {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleSystem, Content: a.systemPrompt})
		}
		reqMsgs = append(reqMsgs, messages...)

		resp, err := a.provider.Chat(ctx, llm.ChatRequest{
			Model:    a.model,
			Messages: reqMsgs,
			Tools:    specs,
		}, func(d llm.StreamDelta) {
			if d.Reasoning != "" {
				emit(Event{
					Type: EventReasoningDelta,
					Text: d.Reasoning,
				})
			}
			if d.Content != "" {
				emit(Event{
					Type: EventAssistantDelta,
					Text: d.Content,
				})
			}
		})
		if err != nil {
			emit(Event{Type: EventError, Error: err.Error()})
			return messages, err
		}

		assistantMsg := resp.Message
		if assistantMsg.Role == "" {
			assistantMsg.Role = llm.RoleAssistant
		}
		messages = append(messages, assistantMsg)

		if len(assistantMsg.ToolCalls) == 0 {
			emit(Event{Type: EventDone})
			return messages, nil
		}

		for i, tc := range assistantMsg.ToolCalls {
			if err := ctx.Err(); err != nil {
				emit(Event{Type: EventError, Error: err.Error()})
				return messages, err
			}

			callID := tc.ID
			if callID == "" {
				callID = fmt.Sprintf("call_%d_%d", step+1, i+1)
			}
			args := strings.TrimSpace(tc.Arguments)
			if args == "" {
				args = "{}"
			}

			emit(Event{
				Type:       EventToolCall,
				ToolCallID: callID,
				ToolName:   tc.Name,
				Arguments:  args,
			})

			toolCtx := tool.WithOutputCallback(ctx, func(chunk string) {
				emit(Event{
					Type:       EventToolOutputDelta,
					ToolCallID: callID,
					ToolName:   tc.Name,
					Output:     chunk,
				})
			})

			start := time.Now()
			res := a.registry.Execute(toolCtx, tc.Name, json.RawMessage(args))
			durationMs := time.Since(start).Milliseconds()

			emit(Event{
				Type:       EventToolResult,
				ToolCallID: callID,
				ToolName:   tc.Name,
				Output:     res.Output,
				IsError:    res.IsError,
				DurationMs: durationMs,
			})

			messages = append(messages, llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: callID,
				ToolName:   tc.Name,
				Content:    res.Output,
			})
		}
	}

	err := fmt.Errorf("agent stopped: reached max steps (%d)", a.maxSteps)
	emit(Event{Type: EventError, Error: err.Error()})
	return messages, err
}
