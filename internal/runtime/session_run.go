package runtime

import (
	"context"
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

func (r *Runtime) Chat(ctx context.Context, id, message string, onStart func(), onEvent func(Event)) error {
	sess, err := r.lookup(id)
	if err != nil {
		return err
	}
	if err := r.load(sess); err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("%w: message is required", ErrInvalidInput)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := beginRun(sess, cancel); err != nil {
		return err
	}
	defer releaseRun(sess)

	cfg, gen := r.config.CurrentWithGeneration()
	sess.mu.Lock()
	sessionModel := sess.meta.Model
	sess.mu.Unlock()

	rm, err := r.catalog.Resolve(runCtx, cfg, gen, sessionModel)
	if err != nil {
		return r.runStartError(runCtx, id, sess, err)
	}
	req, err := r.newRunRequest(runCtx, cfg, gen, rm)
	if err != nil {
		return r.runStartError(runCtx, id, sess, err)
	}
	req.OnStepMessages = func(records []agent.MessageRecord) error {
		return r.appendStepMessages(id, sess, records)
	}
	req.OnCompaction = func(res agent.CompactionResult) error {
		return r.appendCompaction(id, sess, res)
	}

	if !r.registered(id, sess) {
		return sessionNotFound(id)
	}
	sess.mu.Lock()
	err = r.openTurnLocked(id, sess, message, &req)
	sess.mu.Unlock()
	if err != nil {
		return r.runStartError(runCtx, id, sess, err)
	}

	if onStart != nil {
		onStart()
	}
	if err := r.agent.Run(runCtx, req, onEvent); err != nil {
		return fmt.Errorf("run agent: %w", err)
	}
	return nil
}

func (r *Runtime) registered(id string, sess *session) bool {
	current, err := r.lookup(id)
	return err == nil && current == sess
}

func (r *Runtime) runStartError(ctx context.Context, id string, sess *session, err error) error {
	if !r.registered(id, sess) || errors.Is(err, fs.ErrNotExist) {
		return sessionNotFound(id)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (r *Runtime) openTurnLocked(id string, sess *session, message string, req *agent.RunRequest) error {
	now := time.Now().UTC()
	userEntry := store.MessageEntry{
		Message:   llm.Message{Role: llm.RoleUser, Content: message},
		Timestamp: now,
	}

	meta := sess.meta
	if meta.Title == "" {
		meta.Title = deriveSessionTitle(message)
	}
	meta.UpdatedAt = now
	meta.MessageCount = len(sess.entries) + 1

	pending := slices.Concat(sess.entries, []store.MessageEntry{userEntry})
	raw, latest, offset := activeWindow(pending, sess.compactions)
	req.History = raw
	req.BaseMessageOffset = offset
	req.PreviousCompaction = compactionState(latest)
	req.UsageBaseline = usageBaseline(pending, offset, latest)
	if err := agent.ValidateRunRequest(*req); err != nil {
		return err
	}

	if meta.Title != sess.meta.Title {
		if err := r.store.UpdateSessionMeta(id, meta); err != nil {
			return fmt.Errorf("persist session title: %w", err)
		}
		sess.meta.Title = meta.Title
	}
	if err := r.store.AppendMessages(id, userEntry); err != nil {
		return fmt.Errorf("persist user message: %w", err)
	}
	sess.entries = pending
	sess.meta.MessageCount = len(pending)
	sess.meta.UpdatedAt = now
	return nil
}

func (r *Runtime) CompactSession(ctx context.Context, id, instructions string) (Compaction, error) {
	sess, err := r.lookup(id)
	if err != nil {
		return Compaction{}, err
	}
	if err := r.load(sess); err != nil {
		return Compaction{}, err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := beginRun(sess, cancel); err != nil {
		return Compaction{}, err
	}
	defer releaseRun(sess)

	sess.mu.Lock()
	sessionModel := sess.meta.Model
	raw, latest, offset := activeWindow(sess.entries, sess.compactions)
	totalMessages := len(sess.entries)
	sess.mu.Unlock()

	cfg, gen := r.config.CurrentWithGeneration()
	rm, err := r.catalog.Resolve(runCtx, cfg, gen, sessionModel)
	if err != nil {
		return Compaction{}, r.runStartError(runCtx, id, sess, err)
	}
	compactionModel, err := r.resolveCompactionModel(runCtx, cfg, gen, rm)
	if err != nil {
		return Compaction{}, r.runStartError(runCtx, id, sess, err)
	}

	var previous agent.CompactionState
	if state := compactionState(latest); state != nil {
		previous = *state
	}
	res, err := agent.Compact(runCtx, agent.CompactRequest{
		Provider:             compactionModel.Provider,
		Model:                compactionModel.ModelID,
		Messages:             raw,
		BaseMessageIndex:     offset,
		TotalSessionMessages: totalMessages,
		PreviousSummary:      previous.Summary,
		PrevReadFiles:        previous.ReadFiles,
		PrevModifiedFiles:    previous.ModifiedFiles,
		KeepRecentTokens:     cfg.Agent.Compaction.KeepRecentTokens,
		Trigger:              "manual",
		CustomInstructions:   strings.TrimSpace(instructions),
		TokensBefore:         tokensBefore(sess.entries, offset, latest),
	})
	if err != nil {
		if errors.Is(err, ErrNothingToCompact) {
			return Compaction{}, err
		}
		return Compaction{}, r.runStartError(runCtx, id, sess, fmt.Errorf("compaction failed: %w", err))
	}

	entry := compactionEntry(res)
	if err := r.appendCompaction(id, sess, res); err != nil {
		return Compaction{}, r.runStartError(runCtx, id, sess, err)
	}
	return entry, nil
}

func (r *Runtime) newRunRequest(ctx context.Context, cfg store.Config, gen uint64, rm resolvedModel) (agent.RunRequest, error) {
	compactionModel, err := r.resolveCompactionModel(ctx, cfg, gen, rm)
	if err != nil {
		return agent.RunRequest{}, err
	}
	ctxWindow, isDefault := resolveContextWindow(cfg, rm.Key)
	return agent.RunRequest{
		Provider:             rm.Provider,
		Model:                rm.ModelID,
		MaxSteps:             cfg.Agent.MaxSteps,
		SystemPrompt:         cfg.Agent.SystemPrompt,
		AppendSystemPrompt:   cfg.Agent.AppendSystemPrompt,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		Compaction: &agent.CompactionRunConfig{
			Enabled:          cfg.Agent.Compaction.IsEnabled(),
			ReserveTokens:    cfg.Agent.Compaction.ReserveTokens,
			KeepRecentTokens: cfg.Agent.Compaction.KeepRecentTokens,
			Provider:         compactionModel.Provider,
			Model:            compactionModel.ModelID,
		},
	}, nil
}

func (r *Runtime) resolveCompactionModel(ctx context.Context, cfg store.Config, gen uint64, fallback resolvedModel) (resolvedModel, error) {
	key := strings.TrimSpace(cfg.Agent.Compaction.Model)
	if key == "" {
		return fallback, nil
	}
	rm, err := r.catalog.Resolve(ctx, cfg, gen, key)
	if err != nil {
		return resolvedModel{}, fmt.Errorf("compaction model: %w", err)
	}
	return rm, nil
}

func (r *Runtime) appendStepMessages(id string, sess *session, records []agent.MessageRecord) error {
	if len(records) == 0 {
		return nil
	}
	entries := make([]store.MessageEntry, len(records))
	lastTS := time.Now().UTC()
	for i, rec := range records {
		ts := rec.Timestamp
		if ts.IsZero() {
			ts = lastTS
		} else {
			lastTS = ts
		}
		entries[i] = store.MessageEntry{
			Message:    rec.Message,
			IsError:    rec.IsError,
			DurationMs: rec.DurationMs,
			Usage:      rec.Usage,
			Timestamp:  ts,
		}
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err := r.store.AppendMessages(id, entries...); err != nil {
		return err
	}
	sess.entries = append(sess.entries, entries...)
	sess.meta.MessageCount = len(sess.entries)
	sess.meta.UpdatedAt = lastTS
	return nil
}

func (r *Runtime) appendCompaction(id string, sess *session, res agent.CompactionResult) error {
	entry := compactionEntry(res)
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err := r.store.AppendCompaction(id, entry); err != nil {
		return fmt.Errorf("persist compaction: %w", err)
	}
	sess.compactions = append(sess.compactions, entry)
	sess.meta.UpdatedAt = entry.Timestamp
	return nil
}

func beginRun(sess *session, cancel context.CancelFunc) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.running {
		return sessionRunning(sess.meta.ID)
	}
	sess.running = true
	sess.cancel = cancel
	return nil
}

func releaseRun(sess *session) {
	sess.mu.Lock()
	sess.running = false
	sess.cancel = nil
	sess.mu.Unlock()
}

func activeWindow(entries []store.MessageEntry, compactions []store.CompactionEntry) ([]llm.Message, *agent.CompactionResult, int) {
	messages := make([]llm.Message, len(entries))
	for i := range entries {
		messages[i] = entries[i].Message
	}
	if len(compactions) == 0 {
		return messages, nil, 0
	}
	latest := compactionResult(compactions[len(compactions)-1])
	offset := agent.FirstActiveIndex(&latest, len(messages))
	return messages[offset:], &latest, offset
}

func tokensBefore(entries []store.MessageEntry, offset int, latest *agent.CompactionResult) int {
	if baseline := usageBaseline(entries, offset, latest); baseline != nil {
		return baseline.Usage.EffectiveTotal()
	}
	return 0
}

func usageBaseline(entries []store.MessageEntry, offset int, latest *agent.CompactionResult) *agent.UsageBaseline {
	from := offset
	if latest != nil && latest.AtMessageIndex > from {
		from = latest.AtMessageIndex
	}
	for i := len(entries) - 1; i >= from; i-- {
		if entries[i].Usage != nil && entries[i].Usage.EffectiveTotal() > 0 {
			return &agent.UsageBaseline{Usage: *entries[i].Usage, Index: i - offset}
		}
	}
	return nil
}

func compactionResult(entry store.CompactionEntry) agent.CompactionResult {
	return agent.CompactionResult{
		ID:             entry.ID,
		Trigger:        entry.Trigger,
		FirstKeptIndex: entry.FirstKeptIndex,
		AtMessageIndex: entry.AtMessageIndex,
		TokensBefore:   entry.TokensBefore,
		Summary:        entry.Summary,
		ReadFiles:      entry.ReadFiles,
		ModifiedFiles:  entry.ModifiedFiles,
		Timestamp:      entry.Timestamp,
	}
}

func compactionEntry(res agent.CompactionResult) store.CompactionEntry {
	return store.CompactionEntry{
		ID:             res.ID,
		Trigger:        res.Trigger,
		FirstKeptIndex: res.FirstKeptIndex,
		AtMessageIndex: res.AtMessageIndex,
		TokensBefore:   res.TokensBefore,
		Summary:        res.Summary,
		ReadFiles:      res.ReadFiles,
		ModifiedFiles:  res.ModifiedFiles,
		Timestamp:      res.Timestamp,
	}
}

func compactionState(latest *agent.CompactionResult) *agent.CompactionState {
	if latest == nil {
		return nil
	}
	return &agent.CompactionState{
		Summary:       latest.Summary,
		ReadFiles:     latest.ReadFiles,
		ModifiedFiles: latest.ModifiedFiles,
	}
}
