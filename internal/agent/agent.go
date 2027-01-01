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

type RecordCallback func(record.Record) (int, error)

type RunResult struct {
	Message     llm.Message
	FinalRecord record.Record
	FinalSeq    int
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
	History              []record.Record
	BaseSeq              int
	UsageBaseline        *UsageBaseline
	MaxSteps             int
	SystemPrompt         string
	AppendSystemPrompt   string
	ContextWindow        int
	ContextWindowDefault bool
	PreviousCompaction   *CompactionResult
	Compaction           *CompactionRunConfig
	Subagent             *SubagentRole
	SubagentService      tool.SubagentService
	OnModel              RecordCallback
	OnTool               RecordCallback
	OnCompaction         RecordCallback
	Redact               func(string) string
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

	historyRecords := redactRecords(redact, req.History)
	history := &runHistory{
		baseSeq:      req.BaseSeq,
		records:      make([]activeRecord, len(historyRecords)),
		lastUsageSeq: -1,
	}
	for i, rec := range historyRecords {
		history.records[i] = activeRecord{Seq: req.BaseSeq + i, Record: rec}
	}
	if req.PreviousCompaction != nil {
		cp := redactCompaction(redact, *req.PreviousCompaction)
		history.previous = &cp
	}
	if req.UsageBaseline != nil {
		baselineUsage := usageFromRecord(req.UsageBaseline.Usage)
		history.lastUsage = &baselineUsage
		history.lastUsageSeq = req.UsageBaseline.Seq
	}

	buildRequestMessages := func(includeLastStepPrompt bool) ([]llm.Message, error) {
		items, err := history.project()
		if err != nil {
			return nil, err
		}
		active := historyMessages(items)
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

	emitUsage := func(usagePtr *llm.Usage) error {
		if usagePtr == nil && req.ContextWindow <= 0 {
			return nil
		}
		contextTokens, err := history.contextTokens(systemPrompt)
		if err != nil {
			return err
		}
		emit(Event{
			Type:                 EventUsage,
			Usage:                usagePtr,
			ContextTokens:        contextTokens,
			ContextWindow:        req.ContextWindow,
			ContextWindowDefault: req.ContextWindowDefault,
		})
		return nil
	}

	runCompaction := func(trigger string, tokensBefore int) error {
		emit(Event{Type: EventCompactionStart, Trigger: trigger})
		res, err := Compact(ctx, CompactRequest{
			Provider:           req.Compaction.Provider,
			Model:              strings.TrimSpace(req.Compaction.Model),
			SessionID:          req.SessionID,
			Records:            history.rawRecords(),
			BaseSeq:            history.baseSeq,
			PreviousCompaction: history.previous,
			KeepRecentTokens:   req.Compaction.KeepRecentTokens,
			Trigger:            trigger,
			TokensBefore:       tokensBefore,
			Redact:             redact,
		})
		if err != nil {
			return err
		}
		res = redactCompaction(redact, res)
		expectedSeq := history.nextSeq()
		if res.FirstKept < history.baseSeq || res.FirstKept > expectedSeq {
			return fmt.Errorf("compaction first_kept %d outside active window [%d, %d]", res.FirstKept, history.baseSeq, expectedSeq)
		}
		compactionRecord := record.Record{
			Kind:       record.KindCompaction,
			TS:         time.Now().UTC(),
			Compaction: &res,
		}
		if err := persistRecord(req.OnCompaction, expectedSeq, compactionRecord); err != nil {
			return err
		}
		history.append(expectedSeq, compactionRecord)
		keepFrom := res.FirstKept - history.baseSeq
		history.records = slices.Clone(history.records[keepFrom:])
		history.baseSeq = res.FirstKept
		history.previous = &res
		history.lastUsage = nil
		history.lastUsageSeq = -1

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
			ctxTokens, err := history.contextTokens(systemPrompt)
			if err != nil {
				return RunResult{}, abort(err)
			}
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
				ctxTokens, tokenErr := history.contextTokens(systemPrompt)
				if tokenErr != nil {
					return RunResult{}, abort(tokenErr)
				}
				if cmpErr := runCompaction(TriggerOverflow, ctxTokens); cmpErr != nil {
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
			modelRecord := record.Record{
				Kind: record.KindModel,
				TS:   time.Now().UTC(),
				Model: &record.Model{
					Text:      assistantMsg.Content,
					Reasoning: assistantMsg.Reasoning,
					ToolCalls: recordToolCalls(assistantMsg.ToolCalls),
					Usage:     usageToRecord(resp.Usage),
				},
			}
			finalSeq := history.nextSeq()
			if err := persistRecord(req.OnModel, finalSeq, modelRecord); err != nil {
				return RunResult{}, fail("persist step messages", err)
			}
			history.append(finalSeq, modelRecord)
			if usagePtr != nil {
				history.lastUsage = usagePtr
				history.lastUsageSeq = finalSeq
			}
			if err := emitUsage(usagePtr); err != nil {
				return RunResult{}, abort(err)
			}
			emit(Event{Type: EventDone})
			return RunResult{Message: assistantMsg, FinalRecord: modelRecord, FinalSeq: finalSeq}, nil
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
		modelRecord := record.Record{
			Kind: record.KindModel,
			TS:   time.Now().UTC(),
			Model: &record.Model{
				Text:      assistantMsg.Content,
				Reasoning: assistantMsg.Reasoning,
				ToolCalls: recordToolCalls(assistantMsg.ToolCalls),
				Usage:     usageToRecord(resp.Usage),
			},
		}
		modelSeq := history.nextSeq()
		history.append(modelSeq, modelRecord)
		if usagePtr != nil {
			history.lastUsage = usagePtr
			history.lastUsageSeq = modelSeq
		}
		if err := emitUsage(usagePtr); err != nil {
			return RunResult{}, abort(err)
		}
		if err := persistRecord(req.OnModel, modelSeq, modelRecord); err != nil {
			return RunResult{}, fail("persist step messages", err)
		}

		processed := 0
		closeStep := func(cause error) error {
			content := applyRedactor(redact, record.UnansweredToolContent(cause))
			for _, tc := range assistantMsg.ToolCalls[processed:] {
				emit(Event{Type: EventToolCall, ToolCallID: tc.ID, ToolName: tc.Name, Arguments: toolCallArguments(tc)})
				emit(Event{Type: EventToolResult, ToolCallID: tc.ID, ToolName: tc.Name, Output: content, IsError: true})
				toolRecord := record.Record{
					Kind: record.KindTool,
					TS:   time.Now().UTC(),
					Tool: &record.Tool{
						CallID:  tc.ID,
						Name:    tc.Name,
						Content: content,
						IsError: true,
					},
				}
				seq := history.nextSeq()
				if err := persistRecord(req.OnTool, seq, toolRecord); err != nil {
					return fail("persist step messages", err)
				}
				history.append(seq, toolRecord)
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

			toolRecord := record.Record{
				Kind: record.KindTool,
				TS:   time.Now().UTC(),
				Tool: &record.Tool{
					CallID:     tc.ID,
					Name:       tc.Name,
					Content:    output,
					IsError:    res.IsError,
					DurationMs: durationMs,
				},
			}
			toolSeq := history.nextSeq()
			if err := persistRecord(req.OnTool, toolSeq, toolRecord); err != nil {
				return RunResult{}, fail("persist step messages", err)
			}
			history.append(toolSeq, toolRecord)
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
