package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
)

func (m *SessionManager) Chat(ctx context.Context, id, message string, onStart func(), onEvent func(Event)) error {
	sess, err := m.lookup(id)
	if err != nil {
		return err
	}
	if err := m.load(sess); err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("%w: message is required", ErrInvalidInput)
	}

	cfg, gen := m.config()
	sess.mu.Lock()
	sessionModel := sess.meta.Model
	sess.mu.Unlock()

	rm, err := m.catalog.Resolve(ctx, cfg, gen, sessionModel)
	if err != nil {
		return err
	}
	req, err := m.newRunRequest(ctx, cfg, gen, rm)
	if err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	now := time.Now().UTC()
	userEntry := store.MessageEntry{
		Message:   llm.Message{Role: llm.RoleUser, Content: message},
		Timestamp: now,
	}

	sess.mu.Lock()
	if sess.running {
		sess.mu.Unlock()
		return sessionRunning(id)
	}
	sess.running = true
	sess.cancel = cancel
	sess.entries = append(sess.entries, userEntry)
	sess.meta.MessageCount = len(sess.entries)
	sess.meta.UpdatedAt = now
	titleUpdated := false
	if sess.meta.Title == "" {
		sess.meta.Title = deriveSessionTitle(message)
		titleUpdated = true
	}
	meta := sess.meta
	raw, latest, offset := activeWindow(sess.entries, sess.compactions)
	baseline := usageBaseline(sess.entries, offset, latest)
	sess.mu.Unlock()

	if err := m.store.AppendMessages(id, userEntry); err != nil {
		log.Printf("warning: failed to persist user message for %s: %v", id, err)
	}
	if titleUpdated {
		if err := m.store.UpdateSessionMeta(id, meta); err != nil {
			log.Printf("warning: failed to persist session title for %s: %v", id, err)
		}
	}
	defer releaseRun(sess)

	req.History = raw
	req.BaseMessageOffset = offset
	req.PreviousCompaction = compactionState(latest)
	req.UsageBaseline = baseline
	req.OnStepMessages = func(records []agent.MessageRecord) {
		m.appendStepMessages(id, sess, records)
	}
	req.OnCompaction = func(res agent.CompactionResult) {
		m.appendCompaction(id, sess, res)
	}

	if onStart != nil {
		onStart()
	}
	_, _ = m.agent.Run(runCtx, req, onEvent)
	return nil
}

func (m *SessionManager) CompactSession(ctx context.Context, id, instructions string) (Compaction, error) {
	sess, err := m.lookup(id)
	if err != nil {
		return Compaction{}, err
	}
	if err := m.load(sess); err != nil {
		return Compaction{}, err
	}

	sess.mu.Lock()
	if sess.running {
		sess.mu.Unlock()
		return Compaction{}, sessionRunning(id)
	}
	sess.running = true
	sessionModel := sess.meta.Model
	raw, latest, offset := activeWindow(sess.entries, sess.compactions)
	baseline := usageBaseline(sess.entries, offset, latest)
	totalMessages := len(sess.entries)
	sess.mu.Unlock()
	defer releaseRun(sess)

	cfg, gen := m.config()
	rm, err := m.catalog.Resolve(ctx, cfg, gen, sessionModel)
	if err != nil {
		return Compaction{}, err
	}
	compactionModel, err := m.resolveCompactionModel(ctx, cfg, gen, rm)
	if err != nil {
		return Compaction{}, err
	}

	tokensBefore := 0
	if baseline != nil {
		tokensBefore = baseline.Usage.EffectiveTotal()
	}

	var previous agent.CompactionState
	if latest != nil {
		previous = agent.CompactionState{
			Summary:       latest.Summary,
			ReadFiles:     latest.ReadFiles,
			ModifiedFiles: latest.ModifiedFiles,
		}
	}
	res, err := agent.Compact(ctx, agent.CompactRequest{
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
		TokensBefore:         tokensBefore,
	})
	if err != nil {
		if errors.Is(err, ErrNothingToCompact) {
			return Compaction{}, err
		}
		return Compaction{}, fmt.Errorf("compaction failed: %w", err)
	}

	entry := compactionEntry(res)
	sess.mu.Lock()
	sess.compactions = append(sess.compactions, entry)
	sess.meta.UpdatedAt = entry.Timestamp
	sess.mu.Unlock()
	if err := m.store.AppendCompaction(id, entry); err != nil {
		return Compaction{}, fmt.Errorf("persist compaction: %w", err)
	}
	return entry, nil
}

func (m *SessionManager) newRunRequest(ctx context.Context, cfg store.Config, gen uint64, rm ResolvedModel) (agent.RunRequest, error) {
	compactionModel, err := m.resolveCompactionModel(ctx, cfg, gen, rm)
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

func (m *SessionManager) resolveCompactionModel(ctx context.Context, cfg store.Config, gen uint64, fallback ResolvedModel) (ResolvedModel, error) {
	key := strings.TrimSpace(cfg.Agent.Compaction.Model)
	if key == "" {
		return fallback, nil
	}
	rm, err := m.catalog.Resolve(ctx, cfg, gen, key)
	if err != nil {
		return ResolvedModel{}, fmt.Errorf("compaction model: %w", err)
	}
	return rm, nil
}

func (m *SessionManager) appendStepMessages(id string, sess *session, records []agent.MessageRecord) {
	if len(records) == 0 {
		return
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
	sess.entries = append(sess.entries, entries...)
	sess.meta.MessageCount = len(sess.entries)
	sess.meta.UpdatedAt = lastTS
	sess.mu.Unlock()

	if err := m.store.AppendMessages(id, entries...); err != nil {
		log.Printf("warning: failed to persist step messages for %s: %v", id, err)
	}
}

func (m *SessionManager) appendCompaction(id string, sess *session, res agent.CompactionResult) {
	entry := compactionEntry(res)
	sess.mu.Lock()
	sess.compactions = append(sess.compactions, entry)
	sess.meta.UpdatedAt = entry.Timestamp
	sess.mu.Unlock()

	if err := m.store.AppendCompaction(id, entry); err != nil {
		log.Printf("warning: failed to persist compaction for %s: %v", id, err)
	}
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
	results := make([]agent.CompactionResult, len(compactions))
	for i := range compactions {
		results[i] = compactionResult(compactions[i])
	}
	_, latest, offset := agent.BuildActiveHistory(messages, results)
	return messages[offset:], latest, offset
}

func usageBaseline(entries []store.MessageEntry, offset int, latest *agent.CompactionResult) *agent.UsageBaseline {
	from := offset
	if latest != nil && latest.AtMessageIndex > from {
		from = latest.AtMessageIndex
	}
	for i := len(entries) - 1; i >= from; i-- {
		if entries[i].Usage != nil && entries[i].Usage.EffectiveTotal() > 0 {
			return &agent.UsageBaseline{Usage: *entries[i].Usage, Index: i - from}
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
