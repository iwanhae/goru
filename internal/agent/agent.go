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
	maxRepeatedToolCalls = 5
	lastStepPrompt       = "You have reached the maximum step limit. Tools are disabled for this final step. Summarize what you completed, what remains, and what to do next."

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
	Provider           llm.Provider
	Registry           *tool.Registry
	Model              string
	Workdir            string
	HomeDir            string
	SystemPrompt       string
	AppendSystemPrompt string
	MaxSteps           int
}

// Agent runs a ReAct tool-calling loop over a Provider and Tool Registry.
type Agent struct {
	provider           llm.Provider
	registry           *tool.Registry
	model              string
	workdir            string
	homeDir            string
	systemPrompt       string
	appendSystemPrompt string
	maxSteps           int
}

// New creates a new Agent instance.
func New(cfg Config) *Agent {
	maxSteps := cfg.MaxSteps
	if maxSteps < 0 {
		maxSteps = 0
	}
	reg := cfg.Registry
	if reg == nil {
		reg = tool.NewRegistry()
	}
	return &Agent{
		provider:           cfg.Provider,
		registry:           reg,
		model:              cfg.Model,
		workdir:            cfg.Workdir,
		homeDir:            cfg.HomeDir,
		systemPrompt:       strings.TrimSpace(cfg.SystemPrompt),
		appendSystemPrompt: strings.TrimSpace(cfg.AppendSystemPrompt),
		maxSteps:           maxSteps,
	}
}

// MessageRecord captures a persisted conversation message and optional tool metadata.
type MessageRecord struct {
	Message    llm.Message
	IsError    bool
	DurationMs int64
	Timestamp  time.Time
}

// RunOptions allows per-turn overrides and incremental persistence callbacks.
type RunOptions struct {
	Provider           llm.Provider
	Model              string
	MaxSteps           *int
	SystemPrompt       *string
	AppendSystemPrompt *string
	OnStepMessages     func([]MessageRecord)
}

// Run executes the agent loop starting from history and emits events via onEvent.
// It returns the updated conversation history (excluding the injected system prompt).
func (a *Agent) Run(ctx context.Context, history []llm.Message, onEvent func(Event)) ([]llm.Message, error) {
	return a.RunWithOptions(ctx, history, RunOptions{}, onEvent)
}

// RunWithOptions executes the agent loop with optional per-turn overrides and persistence hooks.
func (a *Agent) RunWithOptions(ctx context.Context, history []llm.Message, opts RunOptions, onEvent func(Event)) ([]llm.Message, error) {
	emit := func(ev Event) {
		if onEvent != nil {
			onEvent(ev)
		}
	}

	provider := opts.Provider
	if provider == nil {
		provider = a.provider
	}
	model := opts.Model
	if model == "" {
		model = a.model
	}
	maxSteps := a.maxSteps
	if opts.MaxSteps != nil {
		maxSteps = *opts.MaxSteps
		if maxSteps < 0 {
			maxSteps = 0
		}
	}
	customPrompt := a.systemPrompt
	if opts.SystemPrompt != nil {
		customPrompt = strings.TrimSpace(*opts.SystemPrompt)
	}
	appendPrompt := a.appendSystemPrompt
	if opts.AppendSystemPrompt != nil {
		appendPrompt = strings.TrimSpace(*opts.AppendSystemPrompt)
	}
	systemPrompt := BuildSystemPrompt(PromptOptions{
		Workdir:            a.workdir,
		HomeDir:            a.homeDir,
		Model:              model,
		Tools:              a.registry.Names(),
		CustomSystemPrompt: customPrompt,
		AppendSystemPrompt: appendPrompt,
	})

	messages := make([]llm.Message, len(history))
	copy(messages, history)

	specs := a.registry.Specs()
	var lastToolSig string
	repeatCount := 0

	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			emit(Event{Type: EventError, Error: err.Error()})
			return messages, err
		}

		isLastStep := maxSteps > 0 && step == maxSteps

		emit(Event{
			Type:     EventStepStart,
			Step:     step,
			MaxSteps: maxSteps,
		})

		reqMsgs := make([]llm.Message, 0, len(messages)+2)
		if systemPrompt != "" {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleSystem, Content: systemPrompt})
		}
		reqMsgs = append(reqMsgs, messages...)
		if isLastStep && step > 1 {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleUser, Content: lastStepPrompt})
		}

		callTools := specs
		if isLastStep {
			callTools = nil
		}

		resp, err := provider.Chat(ctx, llm.ChatRequest{
			Model:    model,
			Messages: reqMsgs,
			Tools:    callTools,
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

		if isLastStep {
			assistantMsg.ToolCalls = nil
			messages = append(messages, assistantMsg)
			if opts.OnStepMessages != nil {
				opts.OnStepMessages([]MessageRecord{{
					Message:   assistantMsg,
					Timestamp: time.Now().UTC(),
				}})
			}
			emit(Event{Type: EventDone})
			return messages, nil
		}

		if len(assistantMsg.ToolCalls) == 0 {
			messages = append(messages, assistantMsg)
			if opts.OnStepMessages != nil {
				opts.OnStepMessages([]MessageRecord{{
					Message:   assistantMsg,
					Timestamp: time.Now().UTC(),
				}})
			}
			emit(Event{Type: EventDone})
			return messages, nil
		}

		sig := toolCallsSignature(assistantMsg.ToolCalls)
		if sig == lastToolSig {
			repeatCount++
		} else {
			lastToolSig = sig
			repeatCount = 1
		}
		if repeatCount >= maxRepeatedToolCalls {
			names := make([]string, 0, len(assistantMsg.ToolCalls))
			for _, tc := range assistantMsg.ToolCalls {
				names = append(names, tc.Name)
			}
			err := fmt.Errorf("agent stopped: repeated identical tool call %d times (%s)", repeatCount, strings.Join(names, ", "))
			emit(Event{Type: EventError, Error: err.Error()})
			return messages, err
		}

		messages = append(messages, assistantMsg)
		stepRecords := make([]MessageRecord, 0, len(assistantMsg.ToolCalls)+1)
		stepRecords = append(stepRecords, MessageRecord{
			Message:   assistantMsg,
			Timestamp: time.Now().UTC(),
		})

		for i, tc := range assistantMsg.ToolCalls {
			if err := ctx.Err(); err != nil {
				emit(Event{Type: EventError, Error: err.Error()})
				return messages, err
			}

			callID := tc.ID
			if callID == "" {
				callID = fmt.Sprintf("call_%d_%d", step, i+1)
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

			toolMsg := llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: callID,
				ToolName:   tc.Name,
				Content:    res.Output,
			}
			messages = append(messages, toolMsg)
			stepRecords = append(stepRecords, MessageRecord{
				Message:    toolMsg,
				IsError:    res.IsError,
				DurationMs: durationMs,
				Timestamp:  time.Now().UTC(),
			})
		}

		if opts.OnStepMessages != nil {
			opts.OnStepMessages(stepRecords)
		}
	}
}

func toolCallsSignature(calls []llm.ToolCall) string {
	parts := make([]string, len(calls))
	for i, tc := range calls {
		parts[i] = tc.Name + "\x00" + strings.TrimSpace(tc.Arguments)
	}
	return strings.Join(parts, "\x1e")
}
