package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
)

func newTurnID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "turn_" + hex.EncodeToString(b[:])
}

func (r *Runtime) StartChat(id, message string) (TurnView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return TurnView{}, subagentsUnavailableError()
	}
	sess, err := r.lookupLocked(id)
	if err != nil {
		return TurnView{}, err
	}
	if sess.deleting {
		return TurnView{}, sessionNotFound(id)
	}
	if strings.TrimSpace(message) == "" {
		return TurnView{}, fmt.Errorf("%w: message is required", ErrInvalidInput)
	}
	if sess.meta.ParentID != "" || sess.meta.Agent != "" {
		return TurnView{}, fmt.Errorf("%w: subagent session %q is read-only; use send from the parent session", ErrInvalidInput, id)
	}
	if sess.active != nil {
		return TurnView{}, sessionRunning(id)
	}
	if _, err := r.shells.Resolve(sess.meta.Shell); err != nil {
		return TurnView{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	now := time.Now().UTC()
	pending := r.pendingResultsLocked(sess)
	entries, refs := resultInputs(pending, now)
	entries = append(entries, store.MessageEntry{
		Message:   llm.Message{Role: llm.RoleUser, Content: message},
		Timestamp: now,
	})
	cfg, _ := r.config.CurrentWithGeneration()
	rec := store.TurnRecord{ID: newTurnID(), Kind: store.TurnChat, State: store.TurnRunning}
	t := &turn{rec: rec}
	commit := store.Commit{Turn: &rec, Messages: entries, Consumed: refs}
	if sess.meta.Title == "" {
		meta := sess.meta
		meta.Title = deriveSessionTitle(message)
		meta.UpdatedAt = now
		commit.Meta = &meta
	}
	if err := r.startTurnLocked(sess, t, commit); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return TurnView{}, sessionNotFound(id)
		}
		return TurnView{}, fmt.Errorf("persist turn: %w", r.redactRunError(cfg, "", err))
	}
	return *t.view(), nil
}

func (r *Runtime) StartCompact(id, instructions string) (TurnView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return TurnView{}, subagentsUnavailableError()
	}
	sess, err := r.lookupLocked(id)
	if err != nil {
		return TurnView{}, err
	}
	if sess.deleting {
		return TurnView{}, sessionNotFound(id)
	}
	if sess.meta.ParentID != "" || sess.meta.Agent != "" {
		return TurnView{}, fmt.Errorf("%w: subagent session %q is read-only; use send from the parent session", ErrInvalidInput, id)
	}
	if sess.active != nil || hasQueuedTurn(sess) {
		return TurnView{}, sessionRunning(id)
	}
	cfg, _ := r.config.CurrentWithGeneration()
	rec := store.TurnRecord{ID: newTurnID(), Kind: store.TurnCompact, State: store.TurnRunning}
	t := &turn{rec: rec, instructions: instructions}
	if err := r.startTurnLocked(sess, t, store.Commit{Turn: &rec}); err != nil {
		return TurnView{}, fmt.Errorf("persist turn: %w", r.redactRunError(cfg, "", err))
	}
	return *t.view(), nil
}

func (r *Runtime) executeAgentTurn(ctx context.Context, sess *session, t *turn) error {
	startCfg, _ := r.config.CurrentWithGeneration()
	req, modelKey, err := r.buildRunRequest(ctx, sess)
	if err != nil {
		if ctx.Err() != nil {
			return r.finishTurn(sess, t, store.TurnCanceled, 0, "canceled")
		}
		wrapped := fmt.Errorf("build request: %w", r.redactRunError(startCfg, modelKey, err))
		return r.finishTurn(sess, t, store.TurnFailed, 0, wrapped.Error())
	}
	resultIndex := -1
	req.OnMessage = func(record agent.MessageRecord) error {
		index, persistErr := r.persistMessage(sess, t, record)
		if persistErr != nil {
			return persistErr
		}
		if record.Message.Role == llm.RoleAssistant {
			resultIndex = index
		}
		return nil
	}
	req.OnCompaction = func(res agent.CompactionResult) error {
		return r.persistCompaction(sess, t, res)
	}
	result, runErr := r.agent.Run(ctx, req, func(ev agent.Event) {
		if ev.Error != "" {
			ev.Error = r.redactRunText(startCfg, modelKey, ev.Error)
		}
		if ev.IsError && ev.Output != "" {
			ev.Output = r.redactRunText(startCfg, modelKey, ev.Output)
		}
		r.handleTurnEvent(sess, t, ev)
	})
	if runErr != nil {
		if ctx.Err() != nil {
			return r.finishTurn(sess, t, store.TurnCanceled, 0, "canceled")
		}
		wrapped := fmt.Errorf("run agent: %w", r.redactRunError(startCfg, modelKey, runErr))
		return r.finishTurn(sess, t, store.TurnFailed, 0, wrapped.Error())
	}
	r.mu.Lock()
	validResult := resultIndex >= 0 && resultIndex < len(sess.entries) && sameTurnMessage(sess.entries[resultIndex], result.Message)
	r.mu.Unlock()
	if !validResult {
		return r.finishTurn(sess, t, store.TurnFailed, 0, "run agent: missing final assistant message")
	}
	return r.finishTurn(sess, t, store.TurnCompleted, resultIndex, "")
}

func sameTurnMessage(entry store.MessageEntry, msg llm.Message) bool {
	return entry.Role == msg.Role &&
		entry.Content == msg.Content &&
		entry.Reasoning == msg.Reasoning &&
		slices.Equal(entry.ToolCalls, msg.ToolCalls) &&
		entry.ToolCallID == msg.ToolCallID &&
		entry.ToolName == msg.ToolName
}

func (r *Runtime) executeCompactTurn(ctx context.Context, sess *session, t *turn) error {
	r.mu.Lock()
	meta := sess.meta
	entries := slices.Clone(sess.entries)
	compactions := slices.Clone(sess.compactions)
	cfg, gen := r.config.CurrentWithGeneration()
	sessionKey := strings.TrimSpace(meta.Model)
	r.mu.Unlock()

	fail := func(modelKey, prefix string, err error) error {
		if ctx.Err() != nil {
			return r.finishTurn(sess, t, store.TurnCanceled, 0, "canceled")
		}
		redacted := r.redactRunError(cfg, modelKey, err)
		if prefix != "" {
			redacted = fmt.Errorf("%s: %w", prefix, redacted)
		}
		return r.finishTurn(sess, t, store.TurnFailed, 0, redacted.Error())
	}
	rm, err := r.catalog.resolve(ctx, cfg, gen, sessionKey)
	if err != nil {
		return fail(sessionKey, "", err)
	}
	compactionModel, err := r.resolveCompactionModel(ctx, cfg, gen, rm)
	if err != nil {
		return fail(rm.Key, "", err)
	}
	raw, latest, baseIndex := activeWindow(entries, compactions)
	tokens := tokensBefore(entries, baseIndex, latest)
	r.handleTurnEvent(sess, t, agent.Event{Type: agent.EventCompactionStart, Trigger: agent.TriggerManual})
	res, err := agent.Compact(ctx, agent.CompactRequest{
		Provider:           compactionModel.Provider,
		Model:              compactionModel.ModelID,
		SessionID:          meta.ID,
		Messages:           raw,
		BaseMessageIndex:   baseIndex,
		PreviousCompaction: compactionState(latest),
		KeepRecentTokens:   cfg.Agent.Compaction.KeepRecentTokens,
		Trigger:            agent.TriggerManual,
		CustomInstructions: strings.TrimSpace(t.instructions),
		TokensBefore:       tokens,
	})
	if err != nil {
		prefix := "compaction failed"
		if errors.Is(err, ErrNothingToCompact) {
			prefix = ""
		}
		return fail(rm.Key, prefix, err)
	}
	if err := r.persistCompaction(sess, t, res); err != nil {
		return fail(rm.Key, "persist compaction", err)
	}
	resCopy := res
	r.handleTurnEvent(sess, t, agent.Event{Type: agent.EventCompactionEnd, Trigger: agent.TriggerManual, Compaction: &resCopy})
	return r.finishTurn(sess, t, store.TurnCompleted, 0, "")
}
