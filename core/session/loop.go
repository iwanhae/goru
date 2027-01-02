package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"goru/core/llm"
	"goru/core/record"
	"goru/core/tool"
)

func (s *Session) executeCompact(ctx context.Context, ar *activeRunState) RunSummary {
	cfg := ar.cfg
	summary := RunSummary{RunID: ar.id, Kind: RunKindCompact}
	s.emitAgent(ar, AgentEvent{Type: AgentEventCompactionStart, Trigger: TriggerManual})

	s.mu.Lock()
	win := findActiveWindow(slices.Clone(s.records))
	s.mu.Unlock()

	keepRecent := 20000
	provider := cfg.Provider
	model := cfg.Model
	if cfg.Compaction != nil {
		if cfg.Compaction.KeepRecentTokens > 0 {
			keepRecent = cfg.Compaction.KeepRecentTokens
		}
		if cfg.Compaction.Provider != nil {
			provider = cfg.Compaction.Provider
		}
		if strings.TrimSpace(cfg.Compaction.Model) != "" {
			model = strings.TrimSpace(cfg.Compaction.Model)
		}
	}

	entry, err := runCompact(ctx, compactRequest{
		Provider:           provider,
		Model:              model,
		SessionID:          cfg.SessionID,
		Records:            win.records,
		BaseSeq:            win.baseSeq,
		PreviousCompaction: win.previous,
		KeepRecentTokens:   keepRecent,
		Trigger:            TriggerManual,
		CustomInstructions: ar.instructions,
		Redact:             cfg.Redact,
	})
	if err != nil {
		return s.finishFailedRun(ar, err, cfg.Redact)
	}
	rec := record.Record{
		Kind:       record.KindCompaction,
		TS:         time.Now().UTC(),
		Compaction: &entry,
	}
	seq, err := s.commit(rec, cfg.Redact)
	if err != nil {
		return s.finishFailedRun(ar, err, cfg.Redact)
	}
	entryCopy := entry
	s.emitAgent(ar, AgentEvent{Type: AgentEventCompactionEnd, Trigger: TriggerManual, Compaction: &entryCopy})
	s.emitAgent(ar, AgentEvent{Type: AgentEventDone})
	summary.Outcome = OutcomeCompleted
	summary.TerminalSeq = seq
	summary.Text = entry.Summary
	return summary
}

func (s *Session) executeChat(ctx context.Context, ar *activeRunState) RunSummary {
	cfg := ar.cfg
	redact := cfg.Redact
	specs := cfg.Registry.Specs()
	model := strings.TrimSpace(cfg.Model)
	maxSteps := cfg.MaxSteps
	systemPrompt := cfg.SystemPrompt

	buildRequestMessages := func(includeLastStepPrompt bool) ([]llm.Message, activeWindow, error) {
		s.mu.Lock()
		win := findActiveWindow(slices.Clone(s.records))
		s.mu.Unlock()
		items, err := projectItems(win.records, win.baseSeq, win.previous, true)
		if err != nil {
			return nil, win, err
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
		return reqMsgs, win, nil
	}

	currentContextTokens := func() (int, activeWindow, error) {
		s.mu.Lock()
		win := findActiveWindow(slices.Clone(s.records))
		s.mu.Unlock()
		items, err := projectItems(win.records, win.baseSeq, win.previous, false)
		if err != nil {
			return 0, win, err
		}
		return estimateContextTokens(systemPrompt, items, win.lastUsage, win.lastUsageSeq), win, nil
	}

	emitUsage := func(usagePtr *llm.Usage) error {
		if usagePtr == nil && cfg.ContextWindow <= 0 {
			return nil
		}
		ctxTokens, _, err := currentContextTokens()
		if err != nil {
			return err
		}
		s.emitAgent(ar, AgentEvent{
			Type:                 AgentEventUsage,
			Usage:                usagePtr,
			ContextTokens:        ctxTokens,
			ContextWindow:        cfg.ContextWindow,
			ContextWindowDefault: cfg.ContextWindowDefault,
		})
		return nil
	}

	doAutoCompact := func(trigger string, tokensBefore int) error {
		s.emitAgent(ar, AgentEvent{Type: AgentEventCompactionStart, Trigger: trigger})
		s.mu.Lock()
		win := findActiveWindow(slices.Clone(s.records))
		s.mu.Unlock()
		entry, err := runCompact(ctx, compactRequest{
			Provider:           cfg.Compaction.Provider,
			Model:              strings.TrimSpace(cfg.Compaction.Model),
			SessionID:          cfg.SessionID,
			Records:            win.records,
			BaseSeq:            win.baseSeq,
			PreviousCompaction: win.previous,
			KeepRecentTokens:   cfg.Compaction.KeepRecentTokens,
			Trigger:            trigger,
			TokensBefore:       tokensBefore,
			Redact:             redact,
		})
		if err != nil {
			return err
		}
		rec := record.Record{
			Kind:       record.KindCompaction,
			TS:         time.Now().UTC(),
			Compaction: &entry,
		}
		if _, err := s.commit(rec, redact); err != nil {
			return err
		}
		entryCopy := entry
		s.emitAgent(ar, AgentEvent{Type: AgentEventCompactionEnd, Trigger: trigger, Compaction: &entryCopy})
		return nil
	}

	var lastToolSig string
	repeatCount := 0

	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			return s.finishFailedRun(ar, err, redact)
		}

		isLastStep := maxSteps > 0 && step == maxSteps
		s.emitAgent(ar, AgentEvent{Type: AgentEventStepStart, Step: step, MaxSteps: maxSteps})

		if autoCompactionEnabled(cfg.Compaction) && cfg.ContextWindow > 0 {
			reserve := effectiveCompactionReserve(cfg.Compaction.ReserveTokens, cfg.ContextWindow)
			ctxTokens, _, err := currentContextTokens()
			if err != nil {
				return s.finishFailedRun(ar, err, redact)
			}
			if cfg.ContextWindow > reserve && ctxTokens > cfg.ContextWindow-reserve {
				if err := doAutoCompact(TriggerAuto, ctxTokens); err != nil {
					if !errors.Is(err, ErrNothingCompact) {
						return s.finishFailedRun(ar, fmt.Errorf("auto compaction: %w", err), redact)
					}
					s.emitAgent(ar, AgentEvent{Type: AgentEventCompactionEnd, Trigger: TriggerAuto})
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
			reqMsgs, _, reqErr := buildRequestMessages(isLastStep && step > 1)
			if reqErr != nil {
				return s.finishFailedRun(ar, reqErr, redact)
			}
			resp, err = cfg.Provider.Chat(ctx, llm.ChatRequest{
				Model:     model,
				Messages:  reqMsgs,
				Tools:     callTools,
				SessionID: cfg.SessionID,
			}, func(d llm.StreamDelta) {
				if d.Reasoning != "" {
					s.emitAgent(ar, AgentEvent{Type: AgentEventReasoningDelta, Text: applyRedactor(redact, d.Reasoning)})
				}
				if d.Content != "" {
					s.emitAgent(ar, AgentEvent{Type: AgentEventAssistantDelta, Text: applyRedactor(redact, d.Content)})
				}
			})
			if err == nil {
				break
			}
			if !overflowRecovered && llm.IsContextOverflowError(err) && autoCompactionEnabled(cfg.Compaction) {
				overflowRecovered = true
				ctxTokens, _, tokenErr := currentContextTokens()
				if tokenErr != nil {
					return s.finishFailedRun(ar, tokenErr, redact)
				}
				if cmpErr := doAutoCompact(TriggerOverflow, ctxTokens); cmpErr != nil {
					if errors.Is(cmpErr, ErrNothingCompact) {
						err = fmt.Errorf("%w; overflow recovery found nothing to compact", err)
					} else {
						err = fmt.Errorf("%w; overflow recovery failed: %w", err, cmpErr)
					}
				} else {
					continue
				}
			}
			return s.finishFailedRun(ar, err, redact)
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
			modelRec := record.Record{
				Kind: record.KindModel,
				TS:   time.Now().UTC(),
				Model: &record.Model{
					Text:      assistantMsg.Content,
					Reasoning: assistantMsg.Reasoning,
					ToolCalls: recordToolCalls(assistantMsg.ToolCalls),
					Usage:     usageToRecord(resp.Usage),
				},
			}
			finalSeq, err := s.commit(modelRec, redact)
			if err != nil {
				return s.finishFailedRun(ar, fmt.Errorf("persist step messages: %w", err), redact)
			}
			if err := emitUsage(usagePtr); err != nil {
				return s.finishFailedRun(ar, err, redact)
			}
			s.emitAgent(ar, AgentEvent{Type: AgentEventDone})
			return RunSummary{
				RunID:       ar.id,
				Kind:        ar.kind,
				Outcome:     OutcomeCompleted,
				TerminalSeq: finalSeq,
				Text:        assistantMsg.Content,
			}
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
		modelRec := record.Record{
			Kind: record.KindModel,
			TS:   time.Now().UTC(),
			Model: &record.Model{
				Text:      assistantMsg.Content,
				Reasoning: assistantMsg.Reasoning,
				ToolCalls: recordToolCalls(assistantMsg.ToolCalls),
				Usage:     usageToRecord(resp.Usage),
			},
		}
		if _, err := s.commit(modelRec, redact); err != nil {
			return s.finishFailedRun(ar, fmt.Errorf("persist step messages: %w", err), redact)
		}
		if err := emitUsage(usagePtr); err != nil {
			return s.finishFailedRun(ar, err, redact)
		}

		processed := 0
		closeStep := func(cause error) RunSummary {
			content := applyRedactor(redact, record.UnansweredToolContent(cause))
			for _, tc := range assistantMsg.ToolCalls[processed:] {
				s.emitAgent(ar, AgentEvent{Type: AgentEventToolCall, ToolCallID: tc.ID, ToolName: tc.Name, Arguments: toolCallArguments(tc)})
				s.emitAgent(ar, AgentEvent{Type: AgentEventToolResult, ToolCallID: tc.ID, ToolName: tc.Name, Output: content, IsError: true})
				toolRec := record.Record{
					Kind: record.KindTool,
					TS:   time.Now().UTC(),
					Tool: &record.Tool{
						CallID:  tc.ID,
						Name:    tc.Name,
						Content: content,
						IsError: true,
					},
				}
				if _, err := s.commit(toolRec, redact); err != nil {
					return s.finishFailedRun(ar, fmt.Errorf("persist step messages: %w", err), redact)
				}
				processed++
			}
			return s.finishFailedRun(ar, cause, redact)
		}

		for callIndex, tc := range assistantMsg.ToolCalls {
			rawCall := responseMsg.ToolCalls[callIndex]
			if stepErr == nil {
				stepErr = ctx.Err()
			}
			if stepErr != nil {
				return closeStep(stepErr)
			}

			args := toolCallArguments(tc)
			execArgs := toolCallArguments(rawCall)
			s.emitAgent(ar, AgentEvent{Type: AgentEventToolCall, ToolCallID: tc.ID, ToolName: tc.Name, Arguments: args})

			var liveBytes atomic.Int64
			var livePaused atomic.Bool
			toolCtx := tool.WithOutputCallback(ctx, func(chunk string) {
				if livePaused.Load() {
					return
				}
				if liveBytes.Add(int64(len(chunk))) > maxLiveToolOutputBytes && livePaused.CompareAndSwap(false, true) {
					chunk = liveOutputPausedNote
				}
				s.emitAgent(ar, AgentEvent{
					Type:       AgentEventToolOutputDelta,
					ToolCallID: tc.ID,
					ToolName:   tc.Name,
					Output:     applyRedactor(redact, chunk),
				})
			})
			if cfg.ToolContext != nil {
				toolCtx = cfg.ToolContext(toolCtx)
			}

			start := time.Now()
			res := cfg.Registry.Execute(toolCtx, tc.Name, json.RawMessage(execArgs))
			durationMs := time.Since(start).Milliseconds()
			output := applyRedactor(redact, res.Output)

			s.emitAgent(ar, AgentEvent{
				Type:       AgentEventToolResult,
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				Output:     output,
				IsError:    res.IsError,
				DurationMs: durationMs,
			})

			toolRec := record.Record{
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
			if _, err := s.commit(toolRec, redact); err != nil {
				return s.finishFailedRun(ar, fmt.Errorf("persist step messages: %w", err), redact)
			}
			processed++
		}
	}
}

func (s *Session) finishFailedRun(ar *activeRunState, err error, redact func(string) string) RunSummary {
	err = redactErrorWith(redact, err)
	s.emitAgent(ar, AgentEvent{Type: AgentEventError, Error: err.Error()})

	s.mu.Lock()
	canceled := ar.cancelRequested || errors.Is(err, context.Canceled)
	s.mu.Unlock()

	variant := record.SystemError
	outcome := OutcomeFailed
	msg := err.Error()
	if canceled {
		variant = record.SystemCanceled
		outcome = OutcomeCanceled
		msg = "canceled"
	}

	sysRec := record.Record{
		Kind: record.KindSystem,
		TS:   time.Now().UTC(),
		System: &record.System{
			Variant: variant,
			Message: msg,
		},
	}
	seq, _ := s.commit(sysRec, redact)
	return RunSummary{
		RunID:       ar.id,
		Kind:        ar.kind,
		Outcome:     outcome,
		TerminalSeq: seq,
		Error:       msg,
	}
}

func inputRecord(kind InputKind, text string) record.Record {
	if kind == InputSystemNote {
		return record.Record{
			Kind: record.KindSystem,
			TS:   time.Now().UTC(),
			System: &record.System{
				Variant: record.SystemNote,
				Message: text,
			},
		}
	}
	return record.Record{
		Kind: record.KindUser,
		TS:   time.Now().UTC(),
		User: &record.User{Text: text},
	}
}

func validateRunConfig(cfg RunConfig) error {
	if cfg.Provider == nil {
		return errors.New("session: provider is required")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return errors.New("session: model is required")
	}
	if cfg.Registry == nil {
		return errors.New("session: tool registry is required")
	}
	if cfg.MaxSteps < 0 {
		return errors.New("session: max_steps must be non-negative")
	}
	if cfg.ContextWindow < 0 {
		return errors.New("session: context_window must be non-negative")
	}
	if cfg.Compaction != nil && cfg.Compaction.Enabled {
		if cfg.Compaction.Provider == nil {
			return errors.New("session: compaction provider is required when enabled")
		}
		if strings.TrimSpace(cfg.Compaction.Model) == "" {
			return errors.New("session: compaction model is required when enabled")
		}
		if cfg.Compaction.KeepRecentTokens <= 0 {
			return errors.New("session: compaction keep_recent_tokens must be positive when enabled")
		}
		if cfg.Compaction.ReserveTokens <= 0 {
			return errors.New("session: compaction reserve_tokens must be positive when enabled")
		}
	}
	return nil
}

func toolCallsSignature(calls []llm.ToolCall) string {
	parts := make([]string, len(calls))
	for i, tc := range calls {
		parts[i] = tc.Name + "\x00" + strings.TrimSpace(tc.Arguments)
	}
	return strings.Join(parts, "\x1e")
}
