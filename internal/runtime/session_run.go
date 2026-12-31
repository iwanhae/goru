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
	"goru/internal/runner"
	"goru/internal/store"
	"goru/internal/tool"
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
	sess.mu.Lock()
	sessionShell := sess.meta.Shell
	sessionWorkdir := sess.meta.Workdir
	sessionDepth := sess.meta.Depth
	parentID, agentName := sess.meta.ParentID, sess.meta.Agent
	sess.mu.Unlock()
	if parentID != "" || agentName != "" {
		return fmt.Errorf("%w: subagent session %q is read-only; use send from the parent session", ErrInvalidInput, id)
	}
	shellRunner, err := r.shells.Resolve(sessionShell)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := beginRun(sess, cancel); err != nil {
		return err
	}
	defer func() {
		releaseRun(sess)
		r.sessionIdle(id)
	}()

	cfg, gen := r.config.CurrentWithGeneration()
	sess.mu.Lock()
	sessionModel := sess.meta.Model
	sess.mu.Unlock()

	rm, err := r.catalog.resolve(runCtx, cfg, gen, sessionModel)
	if err != nil {
		return r.runStartError(runCtx, id, sess, r.redactRunError(cfg, sessionModel, err))
	}
	req, err := r.newRunRequest(runCtx, cfg, gen, rm, runRequestOptions{
		sessionID: id,
		workdir:   sessionWorkdir,
		depth:     sessionDepth,
		maxDepth:  cfg.Agent.Subagents.MaxDepth,
		shell:     shellRunner,
		registry:  r.registry,
		maxSteps:  cfg.Agent.MaxSteps,
		service:   r,
	})
	if err != nil {
		return r.runStartError(runCtx, id, sess, r.redactRunError(cfg, rm.Key, err))
	}
	req.OnStepMessages = func(records []agent.MessageRecord) error {
		return r.appendStepMessages(sess, records)
	}
	req.OnCompaction = func(res agent.CompactionResult) error {
		return r.appendCompaction(sess, res)
	}

	notifications := r.claimParentNotificationsForChat(id)
	now := time.Now().UTC()
	entries := notificationEntries(notifications, now)
	entries = append(entries, store.MessageEntry{
		Message:   llm.Message{Role: llm.RoleUser, Content: message},
		Timestamp: now,
	})
	sess.mu.Lock()
	err = r.openTurnLocked(sess, entries, message, &req)
	sess.mu.Unlock()
	if err != nil {
		r.restoreChatNotifications(id, notifications)
		return r.runStartError(runCtx, id, sess, err)
	}
	if err := r.markNotificationsDelivered(notifications); err != nil {
		return fmt.Errorf("mark subagent notifications delivered: %w", err)
	}

	if onStart != nil {
		onStart()
	}
	eventSink := onEvent
	if onEvent != nil {
		eventSink = func(ev Event) {
			if ev.Error != "" {
				ev.Error = r.redactRunText(cfg, rm.Key, ev.Error)
			}
			if ev.IsError && ev.Output != "" {
				ev.Output = r.redactRunText(cfg, rm.Key, ev.Output)
			}
			onEvent(ev)
		}
	}
	if _, err := r.agent.Run(runCtx, req, eventSink); err != nil {
		return fmt.Errorf("run agent: %w", r.redactRunError(cfg, rm.Key, err))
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

func (r *Runtime) openTurnLocked(sess *session, entries []store.MessageEntry, titleSource string, req *agent.RunRequest) error {
	now := time.Now().UTC()
	pending := slices.Concat(sess.entries, entries)
	raw, latest, baseIndex := activeWindow(pending, sess.compactions)
	req.History = raw
	req.BaseMessageIndex = baseIndex
	req.PreviousCompaction = compactionState(latest)
	req.UsageBaseline = usageBaseline(pending, baseIndex, latest)
	if err := agent.ValidateRunRequest(*req); err != nil {
		return err
	}

	meta := sess.meta
	meta.UpdatedAt = now
	var titled *store.SessionMeta
	if meta.Title == "" && strings.TrimSpace(titleSource) != "" {
		meta.Title = deriveSessionTitle(titleSource)
		titled = &meta
	}

	if err := r.store.AppendTurn(sess.meta.ID, titled, entries...); err != nil {
		return fmt.Errorf("persist turn: %w", err)
	}
	sess.entries = pending
	sess.meta = meta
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
	defer func() {
		releaseRun(sess)
		r.sessionIdle(id)
	}()

	sess.mu.Lock()
	sessionModel := sess.meta.Model
	raw, latest, baseIndex := activeWindow(sess.entries, sess.compactions)
	tokens := tokensBefore(sess.entries, baseIndex, latest)
	sess.mu.Unlock()

	cfg, gen := r.config.CurrentWithGeneration()
	rm, err := r.catalog.resolve(runCtx, cfg, gen, sessionModel)
	if err != nil {
		return Compaction{}, r.runStartError(runCtx, id, sess, r.redactRunError(cfg, sessionModel, err))
	}
	compactionModel, err := r.resolveCompactionModel(runCtx, cfg, gen, rm)
	if err != nil {
		return Compaction{}, r.runStartError(runCtx, id, sess, r.redactRunError(cfg, rm.Key, err))
	}

	res, err := agent.Compact(runCtx, agent.CompactRequest{
		Provider:           compactionModel.Provider,
		Model:              compactionModel.ModelID,
		SessionID:          id,
		Messages:           raw,
		BaseMessageIndex:   baseIndex,
		PreviousCompaction: compactionState(latest),
		KeepRecentTokens:   cfg.Agent.Compaction.KeepRecentTokens,
		Trigger:            agent.TriggerManual,
		CustomInstructions: strings.TrimSpace(instructions),
		TokensBefore:       tokens,
	})
	if err != nil {
		if errors.Is(err, ErrNothingToCompact) {
			return Compaction{}, err
		}
		return Compaction{}, r.runStartError(runCtx, id, sess, r.redactRunError(cfg, rm.Key, fmt.Errorf("compaction failed: %w", err)))
	}

	if err := r.appendCompaction(sess, res); err != nil {
		return Compaction{}, r.runStartError(runCtx, id, sess, err)
	}
	return store.CompactionEntry(res), nil
}

type runRequestOptions struct {
	sessionID string
	workdir   string
	depth     int
	maxDepth  int
	shell     runner.Runner
	registry  *tool.Registry
	maxSteps  int
	subagent  *agent.SubagentRole
	service   tool.SubagentService
}

func (r *Runtime) newRunRequest(ctx context.Context, cfg store.Config, gen uint64, rm resolvedModel, opts runRequestOptions) (agent.RunRequest, error) {
	workdir := strings.TrimSpace(opts.workdir)
	if workdir == "" {
		return agent.RunRequest{}, fmt.Errorf("%w: session workdir is required", ErrInvalidInput)
	}
	compactionModel, err := r.resolveCompactionModel(ctx, cfg, gen, rm)
	if err != nil {
		return agent.RunRequest{}, err
	}
	ctxWindow, isDefault := r.catalog.contextWindow(cfg, rm.Key)
	return agent.RunRequest{
		Provider:             rm.Provider,
		Model:                rm.ModelID,
		SessionID:            opts.sessionID,
		Workdir:              workdir,
		Depth:                opts.depth,
		MaxDepth:             opts.maxDepth,
		Registry:             opts.registry,
		Shell:                opts.shell,
		MaxSteps:             opts.maxSteps,
		SystemPrompt:         cfg.Agent.SystemPrompt,
		AppendSystemPrompt:   cfg.Agent.AppendSystemPrompt,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		Subagent:             opts.subagent,
		SubagentService:      opts.service,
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
	rm, err := r.catalog.resolve(ctx, cfg, gen, key)
	if err != nil {
		return resolvedModel{}, fmt.Errorf("compaction model: %w", err)
	}
	return rm, nil
}

func (r *Runtime) appendStepMessages(sess *session, records []agent.MessageRecord) error {
	if len(records) == 0 {
		return nil
	}
	entries := make([]store.MessageEntry, len(records))
	for i, rec := range records {
		entries[i] = store.MessageEntry{
			Message:    rec.Message,
			IsError:    rec.IsError,
			DurationMs: rec.DurationMs,
			Usage:      rec.Usage,
			Timestamp:  rec.Timestamp,
		}
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err := r.store.AppendMessages(sess.meta.ID, entries...); err != nil {
		return err
	}
	sess.entries = append(sess.entries, entries...)
	sess.meta.UpdatedAt = entries[len(entries)-1].Timestamp
	return nil
}

func (r *Runtime) appendCompaction(sess *session, res agent.CompactionResult) error {
	entry := store.CompactionEntry(res)
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err := r.store.AppendCompaction(sess.meta.ID, entry); err != nil {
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

func activeWindow(entries []store.MessageEntry, compactions []store.CompactionEntry) ([]agent.HistoryEntry, *agent.CompactionResult, int) {
	messages := make([]agent.HistoryEntry, len(entries))
	for i, entry := range entries {
		if entry.Kind == store.MessageKindSubagentResult && entry.SubagentResult != nil {
			res := entry.SubagentResult
			messages[i] = agent.HistoryEntry{
				SubagentResult: &agent.SubagentResult{
					TaskID:      res.TaskID,
					Agent:       res.Agent,
					Title:       res.Title,
					Status:      string(res.Status),
					Content:     res.Content,
					OutputBytes: res.OutputBytes,
					Truncated:   res.Truncated,
					IsError:     res.IsError,
				},
			}
			continue
		}
		messages[i] = agent.HistoryEntry{Message: entry.Message}
	}
	if len(compactions) == 0 {
		return messages, nil, 0
	}
	latest := agent.CompactionResult(compactions[len(compactions)-1])
	baseIndex := agent.FirstActiveIndex(&latest, len(messages))
	return messages[baseIndex:], &latest, baseIndex
}

func tokensBefore(entries []store.MessageEntry, baseIndex int, latest *agent.CompactionResult) int {
	if baseline := usageBaseline(entries, baseIndex, latest); baseline != nil {
		return baseline.Usage.EffectiveTotal()
	}
	return 0
}

func usageBaseline(entries []store.MessageEntry, baseIndex int, latest *agent.CompactionResult) *agent.UsageBaseline {
	from := baseIndex
	if latest != nil && latest.AtMessageIndex > from {
		from = latest.AtMessageIndex
	}
	for i := len(entries) - 1; i >= from; i-- {
		if entries[i].Usage != nil && entries[i].Usage.EffectiveTotal() > 0 {
			return &agent.UsageBaseline{Usage: *entries[i].Usage, Index: i - baseIndex}
		}
	}
	return nil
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
