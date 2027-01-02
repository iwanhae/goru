package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"goru/apps/coding/config"
	"goru/apps/coding/prompt"
	"goru/apps/coding/tasks"
	"goru/core/record"
	"goru/core/session"
	"goru/tools/fs"
	"goru/tools/shell"
)

const (
	derivedTitleMaxRunes = 60
	userTitleMaxRunes    = 200
)

func (r *Workspace) ListSessions() []SessionSummary {
	r.mu.Lock()
	entries := make([]*sessionEntry, 0, len(r.sessions))
	for _, e := range r.sessions {
		entries = append(entries, e)
	}
	r.mu.Unlock()

	cfg := r.config.Current()
	list := make([]SessionSummary, 0, len(entries))
	for _, e := range entries {
		list = append(list, r.sessionSummary(e, cfg))
	}
	slices.SortFunc(list, func(a, b SessionSummary) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return list
}

func (r *Workspace) CreateSession(ctx context.Context, model string) (SessionDetail, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	modelKey := strings.TrimSpace(model)
	if modelKey == "" {
		options, _, err := r.catalog.listOptions(ctx, cfg, gen, false)
		if err != nil {
			return SessionDetail{}, err
		}
		modelKey = defaultModelKey(cfg, options)
	} else if _, err := r.catalog.resolve(ctx, cfg, gen, modelKey); err != nil {
		return SessionDetail{}, err
	}

	now := time.Now().UTC()
	meta := SessionMeta{
		ID:        newSessionID(),
		Workdir:   r.workdir,
		Model:     modelKey,
		Shell:     "auto",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := r.saveSessionMeta(meta); err != nil {
		return SessionDetail{}, err
	}
	entry := &sessionEntry{meta: meta}
	if _, err := r.ensureSessionOpen(ctx, entry); err != nil {
		return SessionDetail{}, err
	}

	r.mu.Lock()
	r.sessions[meta.ID] = entry
	r.mu.Unlock()

	return r.sessionDetail(ctx, entry, cfg)
}

func (r *Workspace) GetSession(id string) (SessionDetail, error) {
	entry, err := r.lookupSession(id)
	if err != nil {
		return SessionDetail{}, err
	}
	return r.sessionDetail(r.bgCtx, entry, r.config.Current())
}

func (r *Workspace) PatchSession(ctx context.Context, id string, patch PatchSessionInput) (SessionSummary, error) {
	entry, err := r.lookupSession(id)
	if err != nil {
		return SessionSummary{}, err
	}
	cfg, gen := r.config.CurrentWithGeneration()

	r.mu.Lock()
	meta := entry.meta
	r.mu.Unlock()

	if patch.Title != nil {
		title := strings.TrimSpace(*patch.Title)
		if utf8.RuneCountInString(title) > userTitleMaxRunes {
			return SessionSummary{}, &ValidationError{Message: fmt.Sprintf("title must be <= %d characters", userTitleMaxRunes)}
		}
		meta.Title = title
	}
	if patch.Model != nil {
		modelKey := strings.TrimSpace(*patch.Model)
		if modelKey != "" {
			if _, err := r.catalog.resolve(ctx, cfg, gen, modelKey); err != nil {
				return SessionSummary{}, err
			}
		}
		meta.Model = modelKey
	}
	if patch.Shell != nil {
		shellVal := strings.TrimSpace(*patch.Shell)
		if shellVal == "" {
			shellVal = "auto"
		}
		if shellVal != "auto" {
			if _, err := r.shells.Resolve(shellVal); err != nil {
				return SessionSummary{}, &ValidationError{Message: fmt.Sprintf("shell %q is not available", shellVal)}
			}
		}
		meta.Shell = shellVal
	}
	meta.UpdatedAt = time.Now().UTC()
	if err := r.saveSessionMeta(meta); err != nil {
		return SessionSummary{}, err
	}

	r.mu.Lock()
	entry.meta = meta
	r.mu.Unlock()
	return r.sessionSummary(entry, cfg), nil
}

func (r *Workspace) DeleteSession(id string) error {
	r.mu.Lock()
	entry, ok := r.sessions[id]
	if !ok {
		r.mu.Unlock()
		return sessionNotFound(id)
	}
	sess := entry.sess
	delete(r.sessions, id)
	r.mu.Unlock()

	r.tasks.CancelByOwner(id)
	if sess != nil {
		sess.Close()
	}
	_ = os.Remove(filepath.Join(r.paths.SessionsDir(), id+".jsonl"))
	_ = os.Remove(filepath.Join(r.paths.SessionsDir(), id+".meta.json"))
	return nil
}

func (r *Workspace) StartChat(id, message string) (AcceptedInput, error) {
	if strings.TrimSpace(message) == "" {
		return AcceptedInput{}, &ValidationError{Message: "message is required"}
	}
	entry, err := r.lookupSession(id)
	if err != nil {
		return AcceptedInput{}, err
	}
	sess, err := r.ensureSessionOpen(r.bgCtx, entry)
	if err != nil {
		return AcceptedInput{}, err
	}
	r.mu.Lock()
	meta := entry.meta
	r.mu.Unlock()

	runCfg, err := r.buildUserRunConfig(r.bgCtx, meta)
	if err != nil {
		return AcceptedInput{}, err
	}
	acc, err := sess.Submit(r.bgCtx, session.Input{Kind: session.InputUser, Text: message}, runCfg)
	if err != nil {
		return AcceptedInput{}, err
	}
	r.touchUpdatedAt(entry)
	return acc, nil
}

func (r *Workspace) StartCompact(id, instructions string) (AcceptedInput, error) {
	entry, err := r.lookupSession(id)
	if err != nil {
		return AcceptedInput{}, err
	}
	sess, err := r.ensureSessionOpen(r.bgCtx, entry)
	if err != nil {
		return AcceptedInput{}, err
	}
	r.mu.Lock()
	meta := entry.meta
	r.mu.Unlock()

	cfg, gen := r.config.CurrentWithGeneration()
	modelKey := strings.TrimSpace(cfg.Agent.Compaction.Model)
	if modelKey == "" {
		modelKey = strings.TrimSpace(meta.Model)
	}
	if modelKey == "" {
		modelKey = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	resolved, err := r.catalog.resolve(r.bgCtx, cfg, gen, modelKey)
	if err != nil {
		return AcceptedInput{}, err
	}
	acc, err := sess.Compact(r.bgCtx, instructions, session.CompactConfig{
		Provider:         resolved.Provider,
		Model:            resolved.ModelID,
		SessionID:        meta.ID,
		KeepRecentTokens: cfg.Agent.Compaction.KeepRecentTokens,
		Redact:           func(s string) string { return r.redactRunText(cfg, s) },
	})
	if err != nil {
		return AcceptedInput{}, err
	}
	r.touchUpdatedAt(entry)
	return acc, nil
}

func (r *Workspace) CancelSession(id string) (bool, error) {
	r.mu.Lock()
	entry, ok := r.sessions[id]
	if !ok {
		r.mu.Unlock()
		return false, sessionNotFound(id)
	}
	sess := entry.sess
	r.mu.Unlock()

	r.tasks.CancelByOwner(id)
	if sess == nil {
		return false, nil
	}
	return sess.Cancel(), nil
}

func (r *Workspace) SubscribeSession(id string) (*SessionSubscription, error) {
	entry, err := r.lookupSession(id)
	if err != nil {
		return nil, err
	}
	sess, err := r.ensureSessionOpen(r.bgCtx, entry)
	if err != nil {
		return nil, err
	}
	sub, err := sess.Subscribe()
	if err != nil {
		return nil, err
	}
	snap := r.buildSessionDetailFromSnapshot(entry, sub.Snapshot, r.config.Current())
	return &SessionSubscription{
		Snapshot: snap,
		Events:   sub.Events,
		Close:    sub.Close,
	}, nil
}

func (r *Workspace) AnyRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.sessions {
		if e.sess != nil && e.sess.Status() == SessionStatusRunning {
			return true
		}
	}
	return false
}

func (r *Workspace) buildUserRunConfig(ctx context.Context, meta SessionMeta) (session.RunConfig, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	modelKey := strings.TrimSpace(meta.Model)
	if modelKey == "" {
		modelKey = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	resolved, err := r.catalog.resolve(ctx, cfg, gen, modelKey)
	if err != nil {
		return session.RunConfig{}, err
	}
	ctxWindow, ctxDefault := r.catalog.contextWindow(cfg, resolved.Key)
	sh, shellHint := r.resolveShell(meta.Shell)
	sysPrompt := prompt.Build(prompt.Options{
		Workdir:            meta.Workdir,
		HomeDir:            r.homeDir,
		Model:              resolved.ModelID,
		Shell:              shellHint,
		Depth:              0,
		MaxDepth:           cfg.Agent.Subagents.MaxDepth,
		Tools:              r.registry.Specs(),
		CustomSystemPrompt: cfg.Agent.SystemPrompt,
		AppendSystemPrompt: cfg.Agent.AppendSystemPrompt,
	})
	return session.RunConfig{
		Provider:             resolved.Provider,
		Model:                resolved.ModelID,
		SessionID:            meta.ID,
		Registry:             r.registry,
		MaxSteps:             cfg.Agent.MaxSteps,
		SystemPrompt:         sysPrompt,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: ctxDefault,
		Compaction:           r.buildCompactionConfig(ctx, cfg, gen, resolved.Provider, resolved.ModelID),
		Redact:               func(s string) string { return r.redactRunText(cfg, s) },
		ToolContext: func(tctx context.Context) context.Context {
			tctx = fs.WithWorkdir(tctx, meta.Workdir)
			tctx = shell.WithRunner(tctx, sh)
			tctx = tasks.WithCaller(tctx, tasks.Caller{
				ID:      meta.ID,
				Workdir: meta.Workdir,
				Shell:   meta.Shell,
				Model:   modelKey,
				Depth:   0,
			})
			return tctx
		},
	}, nil
}

func (r *Workspace) lookupSession(id string) (*sessionEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.sessions[id]
	if !ok {
		return nil, sessionNotFound(id)
	}
	return e, nil
}

func (r *Workspace) ensureSessionOpen(ctx context.Context, entry *sessionEntry) (*session.Session, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, session.ErrClosed
	}
	if entry.sess != nil {
		sess := entry.sess
		r.mu.Unlock()
		return sess, nil
	}
	id := entry.meta.ID
	r.mu.Unlock()

	st, err := r.sessionStoreFactory(id)
	if err != nil {
		return nil, err
	}
	sess, err := session.Open(ctx, st)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		sess.Close()
		return nil, session.ErrClosed
	}
	if entry.sess != nil {
		existing := entry.sess
		r.mu.Unlock()
		sess.Close()
		return existing, nil
	}
	entry.sess = sess
	r.mu.Unlock()
	return sess, nil
}

func (r *Workspace) touchUpdatedAt(entry *sessionEntry) {
	r.mu.Lock()
	entry.meta.UpdatedAt = time.Now().UTC()
	meta := entry.meta
	r.mu.Unlock()
	_ = r.saveSessionMeta(meta)
}

func (r *Workspace) sessionSummary(entry *sessionEntry, cfg config.Config) SessionSummary {
	r.mu.Lock()
	meta := entry.meta
	sess := entry.sess
	r.mu.Unlock()

	status := SessionStatusIdle
	title := meta.Title
	if sess != nil {
		status = sess.Status()
		if title == "" {
			title = deriveTitleFromRecords(sess.Records())
		}
	}
	return SessionSummary{
		ID:        meta.ID,
		Title:     r.redactRunText(cfg, title),
		Workdir:   meta.Workdir,
		Model:     meta.Model,
		Shell:     meta.Shell,
		Status:    status,
		CreatedAt: meta.CreatedAt,
		UpdatedAt: meta.UpdatedAt,
	}
}

func (r *Workspace) sessionDetail(ctx context.Context, entry *sessionEntry, cfg config.Config) (SessionDetail, error) {
	sess, err := r.ensureSessionOpen(ctx, entry)
	if err != nil {
		return SessionDetail{}, err
	}
	return r.buildSessionDetailFromSnapshot(entry, sess.Snapshot(), cfg), nil
}

func (r *Workspace) buildSessionDetailFromSnapshot(entry *sessionEntry, snap session.Snapshot, cfg config.Config) SessionDetail {
	r.mu.Lock()
	meta := entry.meta
	r.mu.Unlock()

	modelKey := strings.TrimSpace(meta.Model)
	if modelKey == "" {
		modelKey = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	ctxWindow, isDefault := r.catalog.contextWindow(cfg, modelKey)

	redact := func(s string) string { return r.redactRunText(cfg, s) }
	recs := make([]record.Record, 0, len(snap.Records))
	for _, rec := range snap.Records {
		recs = append(recs, session.RedactRecord(redact, rec))
	}
	title := meta.Title
	if title == "" {
		title = deriveTitleFromRecords(snap.Records)
	}
	return SessionDetail{
		ID:                   meta.ID,
		Title:                r.redactRunText(cfg, title),
		Workdir:              meta.Workdir,
		Model:                meta.Model,
		Shell:                meta.Shell,
		Status:               snap.Status,
		ActiveRun:            snap.ActiveRun,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		CreatedAt:            meta.CreatedAt,
		UpdatedAt:            meta.UpdatedAt,
		Records:              recs,
		QueuedInputs:         snap.QueuedInputs,
	}
}

func deriveTitleFromRecords(recs []record.Record) string {
	for _, rec := range recs {
		if rec.Kind == record.KindUser && rec.User != nil {
			text := strings.TrimSpace(strings.ReplaceAll(rec.User.Text, "\n", " "))
			if text == "" {
				continue
			}
			runes := []rune(text)
			if len(runes) > derivedTitleMaxRunes {
				return string(runes[:derivedTitleMaxRunes]) + "..."
			}
			return text
		}
	}
	return ""
}

func sessionNotFound(id string) error {
	return fmt.Errorf("%w: %s", ErrSessionNotFound, id)
}

func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return ErrInvalidInput }
