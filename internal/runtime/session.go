package runtime

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"goru/internal/agent"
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

func sessionNotFound(id string) error {
	return fmt.Errorf("%w: %q", ErrSessionNotFound, id)
}

func sessionRunning(id string) error {
	return fmt.Errorf("%w: %q", ErrSessionRunning, id)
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
