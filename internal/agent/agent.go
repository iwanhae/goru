package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"goru/internal/llm"
	"goru/internal/tool"
)

const (
	maxRepeatedToolCalls = 5
	maxLiveToolOutput    = 1 << 20
	liveOutputPausedNote = "\n[live output paused after 1 MiB; tool_result carries the tail]"
	lastStepPrompt       = "You have reached the maximum step limit. Tools are disabled for this final step. Summarize what you completed, what remains, and what to do next."

	EventStepStart       = "step_start"
	EventReasoningDelta  = "reasoning_delta"
	EventAssistantDelta  = "assistant_delta"
	EventToolCall        = "tool_call"
	EventToolOutputDelta = "tool_output_delta"
	EventToolResult      = "tool_result"
	EventUsage           = "usage"
	EventCompactionStart = "compaction_start"
	EventCompactionEnd   = "compaction_end"
	EventDone            = "done"
	EventError           = "error"
)

type Event struct {
	Type                 string            `json:"type"`
	Step                 int               `json:"step,omitempty"`
	MaxSteps             int               `json:"max_steps,omitempty"`
	Text                 string            `json:"text,omitempty"`
	ToolCallID           string            `json:"tool_call_id,omitempty"`
	ToolName             string            `json:"tool_name,omitempty"`
	Arguments            string            `json:"arguments,omitempty"`
	Output               string            `json:"output,omitempty"`
	IsError              bool              `json:"is_error,omitempty"`
	DurationMs           int64             `json:"duration_ms,omitempty"`
	Usage                *llm.Usage        `json:"usage,omitempty"`
	ContextTokens        int               `json:"context_tokens,omitempty"`
	ContextWindow        int               `json:"context_window,omitempty"`
	ContextWindowDefault bool              `json:"context_window_default,omitempty"`
	Trigger              string            `json:"trigger,omitempty"`
	Compaction           *CompactionResult `json:"compaction,omitempty"`
	Error                string            `json:"error,omitempty"`
}

type Config struct {
	Registry *tool.Registry
	Workdir  string
	HomeDir  string
}

type Agent struct {
	registry *tool.Registry
	workdir  string
	homeDir  string
}

func New(cfg Config) (*Agent, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("agent: registry is required")
	}
	return &Agent{
		registry: cfg.Registry,
		workdir:  cfg.Workdir,
		homeDir:  cfg.HomeDir,
	}, nil
}

type MessageRecord struct {
	Message    llm.Message
	IsError    bool
	DurationMs int64
	Usage      *llm.Usage
	Timestamp  time.Time
}

type RunRequest struct {
	Provider             llm.Provider
	Model                string
	History              []llm.Message
	UsageBaseline        *UsageBaseline
	MaxSteps             int
	SystemPrompt         string
	AppendSystemPrompt   string
	ContextWindow        int
	ContextWindowDefault bool
	BaseMessageOffset    int
	PreviousCompaction   *CompactionState
	Compaction           *CompactionRunConfig
	OnStepMessages       func([]MessageRecord) error
	OnCompaction         func(CompactionResult) error
}

type UsageBaseline struct {
	Usage llm.Usage
	Index int
}

func ValidateRunRequest(req RunRequest) error {
	if req.Provider == nil {
		return fmt.Errorf("agent: provider is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return fmt.Errorf("agent: model is required")
	}
	if req.MaxSteps < 0 {
		return fmt.Errorf("agent: max_steps must be non-negative")
	}
	if req.ContextWindow < 0 {
		return fmt.Errorf("agent: context_window must be non-negative")
	}
	if req.BaseMessageOffset < 0 {
		return fmt.Errorf("agent: base_message_offset must be non-negative")
	}
	if req.UsageBaseline != nil && (req.UsageBaseline.Index < 0 || req.UsageBaseline.Index >= len(req.History)) {
		return fmt.Errorf("agent: usage_baseline index must point into history")
	}
	if req.Compaction != nil {
		if req.Compaction.Provider == nil {
			return fmt.Errorf("agent: compaction provider is required")
		}
		if strings.TrimSpace(req.Compaction.Model) == "" {
			return fmt.Errorf("agent: compaction model is required")
		}
		if req.Compaction.KeepRecentTokens <= 0 {
			return fmt.Errorf("agent: compaction keep_recent_tokens must be positive")
		}
		if req.Compaction.Enabled && req.Compaction.ReserveTokens <= 0 {
			return fmt.Errorf("agent: compaction reserve_tokens must be positive when enabled")
		}
	}
	return nil
}

func (a *Agent) Run(ctx context.Context, req RunRequest, onEvent func(Event)) error {
	emit := func(ev Event) {
		if onEvent != nil {
			onEvent(ev)
		}
	}
	fail := func(what string, err error) error {
		wrapped := fmt.Errorf("%s: %w", what, err)
		emit(Event{Type: EventError, Error: wrapped.Error()})
		return wrapped
	}

	if a == nil || a.registry == nil {
		err := errors.New("agent: registry is required")
		emit(Event{Type: EventError, Error: err.Error()})
		return err
	}
	if err := ValidateRunRequest(req); err != nil {
		emit(Event{Type: EventError, Error: err.Error()})
		return err
	}

	model := strings.TrimSpace(req.Model)
	maxSteps := req.MaxSteps
	systemPrompt := BuildSystemPrompt(PromptOptions{
		Workdir:            a.workdir,
		HomeDir:            a.homeDir,
		Model:              model,
		Tools:              a.registry.Names(),
		CustomSystemPrompt: strings.TrimSpace(req.SystemPrompt),
		AppendSystemPrompt: strings.TrimSpace(req.AppendSystemPrompt),
	})

	rawMessages := make([]llm.Message, len(req.History))
	copy(rawMessages, req.History)

	baseOffset := req.BaseMessageOffset
	var prevCompaction *CompactionState
	if req.PreviousCompaction != nil {
		cp := *req.PreviousCompaction
		prevCompaction = &cp
	}

	var lastUsage *llm.Usage
	lastUsageActiveIdx := -1

	buildActiveMessages := func() []llm.Message {
		if prevCompaction == nil {
			return rawMessages
		}
		out := make([]llm.Message, 0, len(rawMessages)+1)
		out = append(out, llm.Message{
			Role:    llm.RoleUser,
			Content: FormatCompactionCheckpoint(prevCompaction.Summary),
		})
		out = append(out, rawMessages...)
		return out
	}

	if req.UsageBaseline != nil {
		baseline := *req.UsageBaseline
		lastUsage = &baseline.Usage
		lastUsageActiveIdx = len(buildActiveMessages()) - len(rawMessages) + baseline.Index
	}

	buildRequestMessages := func(includeLastStepPrompt bool) []llm.Message {
		active := buildActiveMessages()
		reqMsgs := make([]llm.Message, 0, len(active)+2)
		if systemPrompt != "" {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleSystem, Content: systemPrompt})
		}
		reqMsgs = append(reqMsgs, active...)
		if includeLastStepPrompt {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleUser, Content: lastStepPrompt})
		}
		return reqMsgs
	}

	recordAssistantMessage := func(msg llm.Message, usagePtr *llm.Usage) {
		rawMessages = append(rawMessages, msg)
		if usagePtr != nil {
			lastUsage = usagePtr
			lastUsageActiveIdx = len(buildActiveMessages()) - 1
		}
	}

	emitUsage := func(usagePtr *llm.Usage) {
		if usagePtr == nil && req.ContextWindow <= 0 {
			return
		}
		active := buildActiveMessages()
		ctxTokens := EstimateContextTokens(systemPrompt, active, lastUsage, lastUsageActiveIdx)
		emit(Event{
			Type:                 EventUsage,
			Usage:                usagePtr,
			ContextTokens:        ctxTokens,
			ContextWindow:        req.ContextWindow,
			ContextWindowDefault: req.ContextWindowDefault,
		})
	}

	runCompaction := func(trigger string, tokensBefore int) error {
		cmpProvider := req.Compaction.Provider
		cmpModel := strings.TrimSpace(req.Compaction.Model)
		keepRecent := req.Compaction.KeepRecentTokens

		var prevSummary string
		var prevRead, prevMod []string
		if prevCompaction != nil {
			prevSummary = prevCompaction.Summary
			prevRead = prevCompaction.ReadFiles
			prevMod = prevCompaction.ModifiedFiles
		}

		emit(Event{Type: EventCompactionStart, Trigger: trigger})
		res, err := Compact(ctx, CompactRequest{
			Provider:             cmpProvider,
			Model:                cmpModel,
			Messages:             rawMessages,
			BaseMessageIndex:     baseOffset,
			TotalSessionMessages: baseOffset + len(rawMessages),
			PreviousSummary:      prevSummary,
			PrevReadFiles:        prevRead,
			PrevModifiedFiles:    prevMod,
			KeepRecentTokens:     keepRecent,
			Trigger:              trigger,
			TokensBefore:         tokensBefore,
		})
		if err != nil {
			return err
		}

		if res.CutOffset >= 0 && res.CutOffset <= len(rawMessages) {
			nextRaw := make([]llm.Message, len(rawMessages)-res.CutOffset)
			copy(nextRaw, rawMessages[res.CutOffset:])
			rawMessages = nextRaw
		} else {
			rawMessages = nil
		}
		baseOffset = res.FirstKeptIndex
		prevCompaction = &CompactionState{
			Summary:       res.Summary,
			ReadFiles:     res.ReadFiles,
			ModifiedFiles: res.ModifiedFiles,
		}
		lastUsage = nil
		lastUsageActiveIdx = -1

		if req.OnCompaction != nil {
			if err := req.OnCompaction(res); err != nil {
				return fmt.Errorf("persist compaction: %w", err)
			}
		}
		resCopy := res
		emit(Event{
			Type:       EventCompactionEnd,
			Trigger:    trigger,
			Compaction: &resCopy,
		})
		return nil
	}

	specs := a.registry.Specs()
	var lastToolSig string
	repeatCount := 0

	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			emit(Event{Type: EventError, Error: err.Error()})
			return err
		}

		isLastStep := maxSteps > 0 && step == maxSteps

		emit(Event{
			Type:     EventStepStart,
			Step:     step,
			MaxSteps: maxSteps,
		})

		if req.Compaction != nil && req.Compaction.Enabled && req.ContextWindow > 0 {
			reserve := req.Compaction.ReserveTokens
			active := buildActiveMessages()
			ctxTokens := EstimateContextTokens(systemPrompt, active, lastUsage, lastUsageActiveIdx)
			if req.ContextWindow > reserve && ctxTokens > req.ContextWindow-reserve {
				if err := runCompaction("auto", ctxTokens); err != nil {
					if !errors.Is(err, ErrNothingToCompact) {
						return fail("auto compaction", err)
					}
					emit(Event{Type: EventCompactionEnd, Trigger: "auto"})
				}
			}
		}

		callTools := specs
		if isLastStep {
			callTools = nil
		}

		var resp llm.ChatResponse
		var err error
		overflowRecovered := false
		for {
			reqMsgs := buildRequestMessages(isLastStep && step > 1)
			resp, err = req.Provider.Chat(ctx, llm.ChatRequest{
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
			if err == nil {
				break
			}
			if !overflowRecovered && llm.IsContextOverflowError(err) && req.Compaction != nil {
				overflowRecovered = true
				active := buildActiveMessages()
				tokensBefore := EstimateContextTokens(systemPrompt, active, lastUsage, lastUsageActiveIdx)
				if cmpErr := runCompaction("overflow", tokensBefore); cmpErr != nil {
					if errors.Is(cmpErr, ErrNothingToCompact) {
						err = fmt.Errorf("%w; overflow recovery found nothing to compact", err)
					} else {
						err = fmt.Errorf("%w; overflow recovery failed: %w", err, cmpErr)
					}
				} else {
					continue
				}
			}
			emit(Event{Type: EventError, Error: err.Error()})
			return err
		}

		assistantMsg := resp.Message
		if assistantMsg.Role == "" {
			assistantMsg.Role = llm.RoleAssistant
		}

		var usagePtr *llm.Usage
		if resp.Usage.EffectiveTotal() > 0 {
			u := resp.Usage
			usagePtr = &u
		}

		if isLastStep || len(assistantMsg.ToolCalls) == 0 {
			if isLastStep {
				assistantMsg.ToolCalls = nil
			}
			recordAssistantMessage(assistantMsg, usagePtr)
			if req.OnStepMessages != nil {
				if err := req.OnStepMessages([]MessageRecord{{
					Message:   assistantMsg,
					Usage:     usagePtr,
					Timestamp: time.Now().UTC(),
				}}); err != nil {
					return fail("persist step messages", err)
				}
			}
			emitUsage(usagePtr)
			emit(Event{Type: EventDone})
			return nil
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
			return err
		}

		recordAssistantMessage(assistantMsg, usagePtr)
		emitUsage(usagePtr)

		stepRecords := make([]MessageRecord, 0, len(assistantMsg.ToolCalls)+1)
		stepRecords = append(stepRecords, MessageRecord{
			Message:   assistantMsg,
			Usage:     usagePtr,
			Timestamp: time.Now().UTC(),
		})

		for i, tc := range assistantMsg.ToolCalls {
			if err := ctx.Err(); err != nil {
				if req.OnStepMessages != nil {
					if perr := req.OnStepMessages(stepRecords); perr != nil {
						return fail("persist step messages", perr)
					}
				}
				emit(Event{Type: EventError, Error: err.Error()})
				return err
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

			var liveBytes atomic.Int64
			var livePaused atomic.Bool
			toolCtx := tool.WithOutputCallback(ctx, func(chunk string) {
				if livePaused.Load() {
					return
				}
				if liveBytes.Add(int64(len(chunk))) > maxLiveToolOutput && livePaused.CompareAndSwap(false, true) {
					chunk = liveOutputPausedNote
				}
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
			rawMessages = append(rawMessages, toolMsg)
			stepRecords = append(stepRecords, MessageRecord{
				Message:    toolMsg,
				IsError:    res.IsError,
				DurationMs: durationMs,
				Timestamp:  time.Now().UTC(),
			})
		}

		if req.OnStepMessages != nil {
			if err := req.OnStepMessages(stepRecords); err != nil {
				return fail("persist step messages", err)
			}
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
