package runtime

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
)

const maxSessionTitleRunes = 60

type session struct {
	mu          sync.Mutex
	meta        store.SessionMeta
	entries     []store.MessageEntry
	compactions []store.CompactionEntry
	loaded      bool
	running     bool
	cancel      context.CancelFunc
}

type SessionManagerConfig struct {
	Agent   *agent.Agent
	Store   *store.Store
	Catalog *ModelCatalog
	Config  func() (store.Config, uint64)
	Workdir string
}

type SessionManager struct {
	agent   *agent.Agent
	store   *store.Store
	catalog *ModelCatalog
	config  func() (store.Config, uint64)
	workdir string

	mu       sync.RWMutex
	sessions map[string]*session
}

func NewSessionManager(cfg SessionManagerConfig) (*SessionManager, error) {
	switch {
	case cfg.Agent == nil:
		return nil, fmt.Errorf("runtime: agent is required")
	case cfg.Store == nil:
		return nil, fmt.Errorf("runtime: store is required")
	case cfg.Catalog == nil:
		return nil, fmt.Errorf("runtime: model catalog is required")
	case cfg.Config == nil:
		return nil, fmt.Errorf("runtime: config source is required")
	}
	metas, err := cfg.Store.ListSessions()
	if err != nil {
		return nil, fmt.Errorf("runtime: list persisted sessions: %w", err)
	}
	sm := &SessionManager{
		agent:    cfg.Agent,
		store:    cfg.Store,
		catalog:  cfg.Catalog,
		config:   cfg.Config,
		workdir:  cfg.Workdir,
		sessions: make(map[string]*session, len(metas)),
	}
	for _, meta := range metas {
		sm.sessions[meta.ID] = &session{meta: meta}
	}
	return sm, nil
}

func (m *SessionManager) ListSessions() []SessionSummary {
	m.mu.RLock()
	list := make([]SessionSummary, 0, len(m.sessions))
	for _, sess := range m.sessions {
		sess.mu.Lock()
		list = append(list, sess.meta)
		sess.mu.Unlock()
	}
	m.mu.RUnlock()
	slices.SortFunc(list, func(a, b SessionSummary) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), b.CreatedAt.Compare(a.CreatedAt))
	})
	return list
}

func (m *SessionManager) CreateSession(ctx context.Context, model string) (SessionDetail, error) {
	cfg, gen := m.config()
	modelKey := strings.TrimSpace(model)
	if modelKey == "" {
		options, err := m.catalog.ListOptions(ctx, cfg, gen, false)
		if err != nil {
			return SessionDetail{}, err
		}
		modelKey = defaultModelKey(cfg, options)
	} else if _, err := m.catalog.Resolve(ctx, cfg, gen, modelKey); err != nil {
		return SessionDetail{}, err
	}

	now := time.Now().UTC()
	sess := &session{
		meta: store.SessionMeta{
			ID:        newSessionID(),
			Workdir:   m.workdir,
			Model:     modelKey,
			CreatedAt: now,
			UpdatedAt: now,
		},
		entries:     []store.MessageEntry{},
		compactions: []store.CompactionEntry{},
		loaded:      true,
	}
	if err := m.store.CreateSession(sess.meta); err != nil {
		return SessionDetail{}, fmt.Errorf("persist session: %w", err)
	}

	m.mu.Lock()
	m.sessions[sess.meta.ID] = sess
	m.mu.Unlock()

	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.detailLocked(cfg), nil
}

func (m *SessionManager) GetSession(id string) (SessionDetail, error) {
	sess, err := m.lookup(id)
	if err != nil {
		return SessionDetail{}, err
	}
	if err := m.load(sess); err != nil {
		return SessionDetail{}, err
	}
	cfg, _ := m.config()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.detailLocked(cfg), nil
}

func (m *SessionManager) PatchSession(ctx context.Context, id string, patch PatchSessionInput) (SessionSummary, error) {
	sess, err := m.lookup(id)
	if err != nil {
		return SessionSummary{}, err
	}
	if patch.Model != nil {
		modelKey := strings.TrimSpace(*patch.Model)
		if modelKey != "" {
			cfg, gen := m.config()
			if _, err := m.catalog.Resolve(ctx, cfg, gen, modelKey); err != nil {
				return SessionSummary{}, err
			}
		}
		patch.Model = &modelKey
	}

	sess.mu.Lock()
	if patch.Title != nil {
		sess.meta.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Model != nil {
		sess.meta.Model = *patch.Model
	}
	sess.meta.UpdatedAt = time.Now().UTC()
	meta := sess.meta
	sess.mu.Unlock()

	if err := m.store.UpdateSessionMeta(id, meta); err != nil {
		return SessionSummary{}, fmt.Errorf("persist session meta: %w", err)
	}
	return meta, nil
}

func (m *SessionManager) DeleteSession(id string) error {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if !ok {
		return sessionNotFound(id)
	}

	sess.mu.Lock()
	cancel := sess.cancel
	sess.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	if err := m.store.DeleteSession(id); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete session file: %w", err)
	}
	return nil
}

func (m *SessionManager) CancelSession(id string) (bool, error) {
	sess, err := m.lookup(id)
	if err != nil {
		return false, err
	}
	sess.mu.Lock()
	cancel, running := sess.cancel, sess.running
	sess.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return running, nil
}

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
	baseline := usageBaseline(sess.entries, offset)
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
	baseline := usageBaseline(sess.entries, offset)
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

func (m *SessionManager) lookup(id string) (*session, error) {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, sessionNotFound(id)
	}
	return sess, nil
}

func (m *SessionManager) load(sess *session) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.loaded {
		return nil
	}
	loaded, err := m.store.LoadSession(sess.meta.ID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return sessionNotFound(sess.meta.ID)
		}
		return fmt.Errorf("load session %q: %w", sess.meta.ID, err)
	}
	sess.meta = loaded.Meta
	sess.entries = loaded.Messages
	sess.compactions = loaded.Compactions
	sess.loaded = true
	return nil
}

func (s *session) detailLocked(cfg store.Config) SessionDetail {
	key := strings.TrimSpace(s.meta.Model)
	if key == "" {
		key = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	ctxWindow, isDefault := resolveContextWindow(cfg, key)
	return SessionDetail{
		ID:                   s.meta.ID,
		Title:                s.meta.Title,
		Workdir:              s.meta.Workdir,
		Model:                s.meta.Model,
		ContextWindow:        ctxWindow,
		ContextWindowDefault: isDefault,
		CreatedAt:            s.meta.CreatedAt,
		UpdatedAt:            s.meta.UpdatedAt,
		Messages:             slices.Clone(s.entries),
		Compactions:          slices.Clone(s.compactions),
	}
}

func releaseRun(sess *session) {
	sess.mu.Lock()
	sess.running = false
	sess.cancel = nil
	sess.mu.Unlock()
}

func sessionNotFound(id string) error {
	return fmt.Errorf("%w: %q", ErrSessionNotFound, id)
}

func sessionRunning(id string) error {
	return fmt.Errorf("%w: %q", ErrSessionRunning, id)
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

func usageBaseline(entries []store.MessageEntry, from int) *agent.UsageBaseline {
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

func deriveSessionTitle(message string) string {
	single := strings.Join(strings.Fields(message), " ")
	runes := []rune(single)
	if len(runes) > maxSessionTitleRunes {
		return string(runes[:maxSessionTitleRunes]) + "..."
	}
	return single
}

func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
