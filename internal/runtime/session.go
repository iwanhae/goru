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
	"unicode/utf8"

	"goru/internal/runner"
	"goru/internal/store"
)

const (
	derivedTitleMaxRunes = 60
	userTitleMaxRunes    = 200
)

type session struct {
	mu          sync.Mutex
	meta        store.SessionMeta
	entries     []store.MessageEntry
	compactions []store.CompactionEntry
	loaded      bool
	running     bool
	cancel      context.CancelFunc
}

func normalizeSessionShell(shell string) string {
	trimmed := strings.TrimSpace(shell)
	if trimmed == "" {
		return runner.AutoChoice
	}
	return trimmed
}

func (r *Runtime) ListSessions() []SessionSummary {
	r.mu.RLock()
	list := make([]SessionSummary, 0, len(r.sessions))
	for _, sess := range r.sessions {
		sess.mu.Lock()
		summary := sess.meta
		summary.Shell = normalizeSessionShell(summary.Shell)
		list = append(list, summary)
		sess.mu.Unlock()
	}
	r.mu.RUnlock()
	slices.SortFunc(list, func(a, b SessionSummary) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), b.CreatedAt.Compare(a.CreatedAt))
	})
	return list
}

func (r *Runtime) AnyRunning() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, sess := range r.sessions {
		sess.mu.Lock()
		running := sess.running
		sess.mu.Unlock()
		if running {
			return true
		}
	}
	return false
}

func (r *Runtime) CreateSession(ctx context.Context, model string) (SessionDetail, error) {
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
	sess := &session{
		meta: store.SessionMeta{
			ID:        newSessionID(),
			Workdir:   r.workdir,
			Model:     modelKey,
			Shell:     runner.AutoChoice,
			CreatedAt: now,
			UpdatedAt: now,
		},
		entries:     []store.MessageEntry{},
		compactions: []store.CompactionEntry{},
		loaded:      true,
	}
	if err := r.store.CreateSession(sess.meta); err != nil {
		return SessionDetail{}, fmt.Errorf("persist session: %w", err)
	}

	r.mu.Lock()
	r.sessions[sess.meta.ID] = sess
	r.mu.Unlock()

	sess.mu.Lock()
	defer sess.mu.Unlock()
	return r.sessionDetail(sess, cfg), nil
}

func (r *Runtime) GetSession(id string) (SessionDetail, error) {
	sess, err := r.lookup(id)
	if err != nil {
		return SessionDetail{}, err
	}
	if err := r.load(sess); err != nil {
		return SessionDetail{}, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return r.sessionDetail(sess, cfg), nil
}

func (r *Runtime) PatchSession(ctx context.Context, id string, patch PatchSessionInput) (SessionSummary, error) {
	sess, err := r.lookup(id)
	if err != nil {
		return SessionSummary{}, err
	}
	if patch.Title != nil {
		if utf8.RuneCountInString(strings.TrimSpace(*patch.Title)) > userTitleMaxRunes {
			return SessionSummary{}, fmt.Errorf("%w: title must be at most %d runes", ErrInvalidInput, userTitleMaxRunes)
		}
	}
	if patch.Model != nil {
		modelKey := strings.TrimSpace(*patch.Model)
		if modelKey != "" {
			cfg, gen := r.config.CurrentWithGeneration()
			if _, err := r.catalog.resolve(ctx, cfg, gen, modelKey); err != nil {
				return SessionSummary{}, err
			}
		}
		patch.Model = &modelKey
	}
	var shellChoice *string
	if patch.Shell != nil {
		canonical, err := r.shells.ValidateChoice(*patch.Shell)
		if err != nil {
			return SessionSummary{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		shellChoice = &canonical
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	meta := sess.meta
	if patch.Title != nil {
		meta.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Model != nil {
		meta.Model = *patch.Model
	}
	if shellChoice != nil {
		meta.Shell = *shellChoice
	}
	meta.Shell = normalizeSessionShell(meta.Shell)
	meta.UpdatedAt = time.Now().UTC()
	if err := r.store.UpdateSessionMeta(id, meta); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return SessionSummary{}, sessionNotFound(id)
		}
		return SessionSummary{}, fmt.Errorf("persist session meta: %w", err)
	}
	sess.meta = meta
	return meta, nil
}

func (r *Runtime) DeleteSession(id string) error {
	sess, err := r.lookup(id)
	if err != nil {
		return err
	}
	if err := r.store.DeleteSession(id); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete session file: %w", err)
	}

	r.mu.Lock()
	if r.sessions[id] == sess {
		delete(r.sessions, id)
	}
	r.mu.Unlock()

	sess.mu.Lock()
	cancel := sess.cancel
	sess.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (r *Runtime) CancelSession(id string) (bool, error) {
	sess, err := r.lookup(id)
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

func (r *Runtime) lookup(id string) (*session, error) {
	r.mu.RLock()
	sess, ok := r.sessions[id]
	r.mu.RUnlock()
	if !ok {
		return nil, sessionNotFound(id)
	}
	return sess, nil
}

func (r *Runtime) load(sess *session) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.loaded {
		return nil
	}
	loaded, err := r.store.LoadSession(sess.meta.ID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return sessionNotFound(sess.meta.ID)
		}
		return fmt.Errorf("load session %q: %w", sess.meta.ID, err)
	}
	loaded.Meta.Shell = normalizeSessionShell(loaded.Meta.Shell)
	sess.meta = loaded.Meta
	sess.entries = loaded.Messages
	sess.compactions = loaded.Compactions
	sess.loaded = true
	return nil
}

func (r *Runtime) sessionDetail(s *session, cfg store.Config) SessionDetail {
	key := strings.TrimSpace(s.meta.Model)
	if key == "" {
		key = strings.TrimSpace(cfg.Agent.DefaultModel)
	}
	ctxWindow, isDefault := r.catalog.contextWindow(cfg, key)
	return SessionDetail{
		ID:                   s.meta.ID,
		Title:                s.meta.Title,
		Workdir:              s.meta.Workdir,
		Model:                s.meta.Model,
		Shell:                normalizeSessionShell(s.meta.Shell),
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
	if len(runes) > derivedTitleMaxRunes {
		return string(runes[:derivedTitleMaxRunes]) + "..."
	}
	return single
}

func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
