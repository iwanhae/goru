package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/runner"
	"goru/internal/tool"
)

const (
	maxRepeatedToolCalls   = 5
	maxLiveToolOutputBytes = 1 << 20
	lastStepPrompt         = "You have reached the maximum step limit. Tools are disabled for this final step. Summarize what you completed, what remains, and what to do next."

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

var liveOutputPausedNote = fmt.Sprintf("\n[live output paused after %d MiB; tool_result carries the tail]", maxLiveToolOutputBytes>>20)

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
	HomeDir string
}

type Agent struct {
	homeDir string
}

func New(cfg Config) (*Agent, error) {
	return &Agent{homeDir: cfg.HomeDir}, nil
}

type SubagentRole struct {
	Name         string
	Instructions string
}

type RunResult struct {
	Message llm.Message
}

type MessageRecord struct {
	Message    llm.Message
	IsError    bool
	DurationMs int64
	Usage      *llm.Usage
	Timestamp  time.Time
	Consumed   []tool.ResultRef
}

type RunRequest struct {
	Provider             llm.Provider
	Model                string
	SessionID            string
	Workdir              string
	Depth                int
	MaxDepth             int
	Registry             *tool.Registry
	Shell                runner.Runner
	History              []HistoryEntry
	UsageBaseline        *UsageBaseline
	MaxSteps             int
	SystemPrompt         string
	AppendSystemPrompt   string
	ContextWindow        int
	ContextWindowDefault bool
	BaseMessageIndex     int
	PreviousCompaction   *CompactionResult
	Compaction           *CompactionRunConfig
	Subagent             *SubagentRole
	SubagentService      tool.SubagentService
	OnMessage            func(MessageRecord) error
	OnCompaction         func(CompactionResult) error
	Redact               func(string) string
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
	if req.Registry == nil {
		return fmt.Errorf("agent: registry is required")
	}
	if req.SubagentService != nil && strings.TrimSpace(req.SessionID) == "" {
		return fmt.Errorf("agent: session_id is required when subagents are available")
	}
	if req.Subagent != nil && strings.TrimSpace(req.Subagent.Name) == "" {
		return fmt.Errorf("agent: subagent name is required")
	}
	if req.Subagent != nil && req.MaxDepth < 1 {
		return fmt.Errorf("agent: max_depth must be positive for subagent runs")
	}
	if req.MaxSteps < 0 {
		return fmt.Errorf("agent: max_steps must be non-negative")
	}
	if req.ContextWindow < 0 {
		return fmt.Errorf("agent: context_window must be non-negative")
	}
	if req.Depth < 0 {
		return fmt.Errorf("agent: depth must be non-negative")
	}
	if req.MaxDepth < 0 {
		return fmt.Errorf("agent: max_depth must be non-negative")
	}
	if req.BaseMessageIndex < 0 {
		return fmt.Errorf("agent: base_message_index must be non-negative")
	}
	if req.UsageBaseline != nil && (req.UsageBaseline.Index < 0 || req.UsageBaseline.Index >= len(req.History)) {
		return fmt.Errorf("agent: usage_baseline index must point into history")
	}
	if req.Compaction != nil && req.Compaction.Enabled {
		if req.Compaction.Provider == nil {
			return fmt.Errorf("agent: compaction provider is required when enabled")
		}
		if strings.TrimSpace(req.Compaction.Model) == "" {
			return fmt.Errorf("agent: compaction model is required when enabled")
		}
		if req.Compaction.KeepRecentTokens <= 0 {
			return fmt.Errorf("agent: compaction keep_recent_tokens must be positive when enabled")
		}
		if req.Compaction.ReserveTokens <= 0 {
			return fmt.Errorf("agent: compaction reserve_tokens must be positive when enabled")
		}
	}
	if _, err := projectHistory(req.History); err != nil {
		return err
	}
	return nil
}

func (a *Agent) Run(ctx context.Context, req RunRequest, onEvent func(Event)) (RunResult, error) {
	redact := req.Redact
	emit := func(ev Event) {
		if onEvent != nil {
			onEvent(ev)
		}
	}
	abort := func(err error) error {
		err = redactErrorWith(redact, err)
		emit(Event{Type: EventError, Error: err.Error()})
		return err
	}
	fail := func(what string, err error) error {
		return abort(fmt.Errorf("%s: %w", what, err))
	}

	if a == nil {
		return RunResult{}, abort(errors.New("agent: agent is nil"))
	}
	if err := ValidateRunRequest(req); err != nil {
		return RunResult{}, abort(err)
	}

	specs := req.Registry.Specs()
	model := strings.TrimSpace(req.Model)
	maxSteps := req.MaxSteps
	workdir := strings.TrimSpace(req.Workdir)
	shell := ""
	if req.Shell != nil {
		info := req.Shell.Info()
		shell = fmt.Sprintf("%s (%s)", info.ID, info.CommandHint)
	}
	systemPrompt := buildSystemPrompt(promptOptions{
		Workdir:            workdir,
		HomeDir:            a.homeDir,
		Model:              model,
		Shell:              shell,
		Depth:              req.Depth,
		MaxDepth:           req.MaxDepth,
		Tools:              specs,
		CustomSystemPrompt: strings.TrimSpace(req.SystemPrompt),
		AppendSystemPrompt: strings.TrimSpace(req.AppendSystemPrompt),
		Subagent:           req.Subagent,
	})

	rawMessages := redactHistoryEntries(redact, req.History)

	baseIndex := req.BaseMessageIndex
	var prevCompaction *CompactionResult
	if req.PreviousCompaction != nil {
		cp := redactCompaction(redact, *req.PreviousCompaction)
		prevCompaction = &cp
	}

	var lastUsage *llm.Usage
	lastUsageActiveIdx := -1

	buildActiveMessages := func() []HistoryEntry {
		if prevCompaction == nil {
			return rawMessages
		}
		out := make([]HistoryEntry, 0, len(rawMessages)+1)
		out = append(out, HistoryEntry{
			Message: llm.Message{
				Role:    llm.RoleUser,
				Content: formatCompactionCheckpoint(prevCompaction.Summary),
			},
		})
		out = append(out, rawMessages...)
		return out
	}

	if req.UsageBaseline != nil {
		baseline := *req.UsageBaseline
		lastUsage = &baseline.Usage
		lastUsageActiveIdx = len(buildActiveMessages()) - len(rawMessages) + baseline.Index
	}

	buildRequestMessages := func(includeLastStepPrompt bool) ([]llm.Message, error) {
		active, err := projectHistory(buildActiveMessages())
		if err != nil {
			return nil, err
		}
		reqMsgs := make([]llm.Message, 0, len(active)+2)
		if systemPrompt != "" {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleSystem, Content: systemPrompt})
		}
		reqMsgs = append(reqMsgs, active...)
		if includeLastStepPrompt {
			reqMsgs = append(reqMsgs, llm.Message{Role: llm.RoleUser, Content: lastStepPrompt})
		}
		return reqMsgs, nil
	}

	recordAssistantMessage := func(msg llm.Message, usagePtr *llm.Usage) {
		rawMessages = append(rawMessages, HistoryEntry{Message: msg})
		if usagePtr != nil {
			lastUsage = usagePtr
			lastUsageActiveIdx = len(buildActiveMessages()) - 1
		}
	}

	contextTokens := func() int {
		return estimateContextTokens(systemPrompt, buildActiveMessages(), lastUsage, lastUsageActiveIdx)
	}

	emitUsage := func(usagePtr *llm.Usage) {
		if usagePtr == nil && req.ContextWindow <= 0 {
			return
		}
		emit(Event{
			Type:                 EventUsage,
			Usage:                usagePtr,
			ContextTokens:        contextTokens(),
			ContextWindow:        req.ContextWindow,
			ContextWindowDefault: req.ContextWindowDefault,
		})
	}

	runCompaction := func(trigger string, tokensBefore int) error {
		emit(Event{Type: EventCompactionStart, Trigger: trigger})
		res, err := Compact(ctx, CompactRequest{
			Provider:           req.Compaction.Provider,
			Model:              strings.TrimSpace(req.Compaction.Model),
			SessionID:          req.SessionID,
			Messages:           rawMessages,
			BaseMessageIndex:   baseIndex,
			PreviousCompaction: prevCompaction,
			KeepRecentTokens:   req.Compaction.KeepRecentTokens,
			Trigger:            trigger,
			TokensBefore:       tokensBefore,
			Redact:             redact,
		})
		if err != nil {
			return err
		}
		res = redactCompaction(redact, res)

		rawMessages = slices.Clone(rawMessages[res.FirstKeptIndex-baseIndex:])
		baseIndex = res.FirstKeptIndex
		prevCompaction = &res
		lastUsage = nil
		lastUsageActiveIdx = -1

		if req.OnCompaction != nil {
			if err := req.OnCompaction(res); err != nil {
				return err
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

	var lastToolSig string
	repeatCount := 0

	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			return RunResult{}, abort(err)
		}

		isLastStep := maxSteps > 0 && step == maxSteps

		emit(Event{
			Type:     EventStepStart,
			Step:     step,
			MaxSteps: maxSteps,
		})

		if autoCompactionEnabled(req.Compaction) && req.ContextWindow > 0 {
			reserve := effectiveCompactionReserve(req.Compaction.ReserveTokens, req.ContextWindow)
			ctxTokens := contextTokens()
			if req.ContextWindow > reserve && ctxTokens > req.ContextWindow-reserve {
				if err := runCompaction(TriggerAuto, ctxTokens); err != nil {
					if !errors.Is(err, ErrNothingToCompact) {
						return RunResult{}, fail("auto compaction", err)
					}
					emit(Event{Type: EventCompactionEnd, Trigger: TriggerAuto})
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
			reqMsgs, reqErr := buildRequestMessages(isLastStep && step > 1)
			if reqErr != nil {
				return RunResult{}, abort(reqErr)
			}
			resp, err = req.Provider.Chat(ctx, llm.ChatRequest{
				Model:     model,
				Messages:  reqMsgs,
				Tools:     callTools,
				SessionID: req.SessionID,
			}, func(d llm.StreamDelta) {
				if d.Reasoning != "" {
					emit(Event{
						Type: EventReasoningDelta,
						Text: applyRedactor(redact, d.Reasoning),
					})
				}
				if d.Content != "" {
					emit(Event{
						Type: EventAssistantDelta,
						Text: applyRedactor(redact, d.Content),
					})
				}
			})
			if err == nil {
				break
			}
			if !overflowRecovered && llm.IsContextOverflowError(err) && autoCompactionEnabled(req.Compaction) {
				overflowRecovered = true
				if cmpErr := runCompaction(TriggerOverflow, contextTokens()); cmpErr != nil {
					if errors.Is(cmpErr, ErrNothingToCompact) {
						err = fmt.Errorf("%w; overflow recovery found nothing to compact", err)
					} else {
						err = fmt.Errorf("%w; overflow recovery failed: %w", err, cmpErr)
					}
				} else {
					continue
				}
			}
			return RunResult{}, abort(err)
		}

		responseMsg := resp.Message
		if responseMsg.Role == "" {
			responseMsg.Role = llm.RoleAssistant
		}

		var usagePtr *llm.Usage
		if resp.Usage.EffectiveTotal() > 0 {
			u := resp.Usage
			usagePtr = &u
		}

		if isLastStep || len(responseMsg.ToolCalls) == 0 {
			if isLastStep {
				responseMsg.ToolCalls = nil
			}
			assistantMsg := redactMessage(redact, responseMsg)
			recordAssistantMessage(assistantMsg, usagePtr)
			if req.OnMessage != nil {
				if err := req.OnMessage(MessageRecord{
					Message:   assistantMsg,
					Usage:     usagePtr,
					Timestamp: time.Now().UTC(),
				}); err != nil {
					return RunResult{}, fail("persist step messages", err)
				}
			}
			emitUsage(usagePtr)
			emit(Event{Type: EventDone})
			return RunResult{Message: assistantMsg}, nil
		}

		sig := toolCallsSignature(responseMsg.ToolCalls)
		if sig == lastToolSig {
			repeatCount++
		} else {
			lastToolSig = sig
			repeatCount = 1
		}
		var stepErr error
		if repeatCount >= maxRepeatedToolCalls {
			names := make([]string, 0, len(responseMsg.ToolCalls))
			for _, tc := range responseMsg.ToolCalls {
				names = append(names, tc.Name)
			}
			stepErr = fmt.Errorf("agent stopped: repeated identical tool call %d times (%s)", repeatCount, strings.Join(names, ", "))
		}
		fillMissingToolCallIDs(step, responseMsg.ToolCalls)
		assistantMsg := redactMessage(redact, responseMsg)

		recordAssistantMessage(assistantMsg, usagePtr)
		emitUsage(usagePtr)

		persistRecord := func(record MessageRecord) error {
			record.Message = redactMessage(redact, record.Message)
			if req.OnMessage == nil {
				return nil
			}
			if err := req.OnMessage(record); err != nil {
				return fail("persist step messages", err)
			}
			return nil
		}
		if err := persistRecord(MessageRecord{
			Message:   assistantMsg,
			Usage:     usagePtr,
			Timestamp: time.Now().UTC(),
		}); err != nil {
			return RunResult{}, err
		}

		processed := 0
		closeStep := func(cause error) error {
			content := applyRedactor(redact, record.UnansweredToolContent(cause))
			for _, tc := range assistantMsg.ToolCalls[processed:] {
				toolMsg := llm.Message{Role: llm.RoleTool, ToolCallID: tc.ID, ToolName: tc.Name, Content: content}
				emit(Event{Type: EventToolCall, ToolCallID: tc.ID, ToolName: tc.Name, Arguments: toolCallArguments(tc)})
				emit(Event{Type: EventToolResult, ToolCallID: tc.ID, ToolName: tc.Name, Output: content, IsError: true})
				rawMessages = append(rawMessages, HistoryEntry{Message: toolMsg})
				if err := persistRecord(MessageRecord{Message: toolMsg, IsError: true, Timestamp: time.Now().UTC()}); err != nil {
					return err
				}
				processed++
			}
			return abort(cause)
		}

		for callIndex, tc := range assistantMsg.ToolCalls {
			rawCall := responseMsg.ToolCalls[callIndex]
			if stepErr == nil {
				stepErr = ctx.Err()
			}
			if stepErr != nil {
				return RunResult{}, closeStep(stepErr)
			}

			args := toolCallArguments(tc)
			execArgs := toolCallArguments(rawCall)

			emit(Event{
				Type:       EventToolCall,
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				Arguments:  args,
			})

			var liveBytes atomic.Int64
			var livePaused atomic.Bool
			toolCtx := tool.WithRunner(tool.WithOutputCallback(ctx, func(chunk string) {
				if livePaused.Load() {
					return
				}
				if liveBytes.Add(int64(len(chunk))) > maxLiveToolOutputBytes && livePaused.CompareAndSwap(false, true) {
					chunk = liveOutputPausedNote
				}
				emit(Event{
					Type:       EventToolOutputDelta,
					ToolCallID: tc.ID,
					ToolName:   tc.Name,
					Output:     applyRedactor(redact, chunk),
				})
			}), req.Shell)
			toolCtx = tool.WithWorkdir(toolCtx, workdir)
			if req.SubagentService != nil {
				toolCtx = tool.WithSubagentService(toolCtx, req.SubagentService)
				toolCtx = tool.WithCallerSessionID(toolCtx, req.SessionID)
			}

			start := time.Now()
			res := req.Registry.Execute(toolCtx, tc.Name, json.RawMessage(execArgs))
			durationMs := time.Since(start).Milliseconds()
			output := applyRedactor(redact, res.Output)

			emit(Event{
				Type:       EventToolResult,
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				Output:     output,
				IsError:    res.IsError,
				DurationMs: durationMs,
			})

			toolMsg := llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				Content:    output,
			}
			rawMessages = append(rawMessages, HistoryEntry{Message: toolMsg})
			if err := persistRecord(MessageRecord{
				Message:    toolMsg,
				IsError:    res.IsError,
				DurationMs: durationMs,
				Timestamp:  time.Now().UTC(),
				Consumed:   res.Consumed,
			}); err != nil {
				return RunResult{}, err
			}
			processed++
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
