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
	"unicode/utf8"

	"goru/internal/runner"
	"goru/internal/store"
)

const (
	derivedTitleMaxRunes = 60
	userTitleMaxRunes    = 200
)

func normalizeSessionShell(shell string) string {
	trimmed := strings.TrimSpace(shell)
	if trimmed == "" {
		return runner.AutoChoice
	}
	return trimmed
}

func sessionSummaryFromMeta(meta store.SessionMeta) SessionSummary {
	meta.Shell = normalizeSessionShell(meta.Shell)
	return SessionSummary{
		ID:        meta.ID,
		Title:     meta.Title,
		Workdir:   meta.Workdir,
		Model:     meta.Model,
		Shell:     meta.Shell,
		ParentID:  meta.ParentID,
		Agent:     meta.Agent,
		CreatedAt: meta.CreatedAt,
		UpdatedAt: meta.UpdatedAt,
	}
}

func (r *Runtime) ListSessions() []SessionSummary {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := make([]SessionSummary, 0, len(r.sessions))
	for _, sess := range r.sessions {
		if sess.deleting {
			continue
		}
		summary := sessionSummaryFromMeta(sess.meta)
		summary.Status = r.sessionStatusLocked(sess)
		list = append(list, summary)
	}
	slices.SortFunc(list, func(a, b SessionSummary) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return list
}

func (r *Runtime) AnyRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, sess := range r.sessions {
		if sess.active != nil {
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
	meta := store.SessionMeta{
		ID:        newSessionID(),
		Workdir:   r.workdir,
		Model:     modelKey,
		Shell:     runner.AutoChoice,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := r.store.CreateSession(meta); err != nil {
		return SessionDetail{}, fmt.Errorf("persist session: %w", err)
	}
	sess := &session{
		meta:     meta,
		entries:  []store.MessageEntry{},
		turns:    []*turn{},
		consumed: make(map[store.ResultRef]struct{}),
		loaded:   true,
	}
	r.mu.Lock()
	r.sessions[meta.ID] = sess
	detail := r.sessionDetailLocked(sess, cfg)
	r.mu.Unlock()
	return detail, nil
}

func (r *Runtime) GetSession(id string) (SessionDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sess, err := r.lookupLoadedLocked(id)
	if err != nil {
		return SessionDetail{}, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	return r.sessionDetailLocked(sess, cfg), nil
}

func (r *Runtime) PatchSession(ctx context.Context, id string, patch PatchSessionInput) (SessionSummary, error) {
	if patch.Title != nil {
		if utf8.RuneCountInString(strings.TrimSpace(*patch.Title)) > userTitleMaxRunes {
			return SessionSummary{}, fmt.Errorf("%w: title must be at most %d runes", ErrInvalidInput, userTitleMaxRunes)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sess, err := r.lookupLoadedLocked(id)
	if err != nil {
		return SessionSummary{}, err
	}
	if sess.deleting {
		return SessionSummary{}, sessionNotFound(id)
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
	if err := r.appendCommitLocked(sess, store.Commit{Meta: &meta}); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return SessionSummary{}, sessionNotFound(id)
		}
		return SessionSummary{}, fmt.Errorf("persist session meta: %w", err)
	}
	summary := sessionSummaryFromMeta(sess.meta)
	summary.Status = r.sessionStatusLocked(sess)
	return summary, nil
}

func (r *Runtime) DeleteSession(id string) error {
	r.mu.Lock()
	sess, err := r.lookupLoadedLocked(id)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	if sess.deleting {
		r.mu.Unlock()
		return sessionNotFound(id)
	}
	tree := r.sessionTreeLocked(id)
	ids := make([]string, len(tree))
	for i, node := range tree {
		ids[i] = node.meta.ID
	}
	if err := r.store.DeleteSessions(ids); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.mu.Unlock()
		return fmt.Errorf("delete session file: %w", err)
	}
	var cancels []context.CancelFunc
	for _, node := range tree {
		if !node.loaded {
			_ = r.loadLocked(node)
		}
		node.deleting = true
		if node.active != nil {
			node.active.cancelRequested = true
			if node.active.cancel != nil {
				cancels = append(cancels, node.active.cancel)
			}
		}
		for sub := range r.subs[node.meta.ID] {
			r.detachSubscriptionLocked(sub)
		}
		delete(r.sessions, node.meta.ID)
	}
	r.notifyChangedLocked()
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return nil
}

func (r *Runtime) CancelSession(id string) (bool, error) {
	r.mu.Lock()
	sess, err := r.lookupLoadedLocked(id)
	if err != nil {
		r.mu.Unlock()
		return false, err
	}
	if sess.deleting {
		r.mu.Unlock()
		return false, sessionNotFound(id)
	}
	cancelled, firstCancel, cancelErr := r.cancelSessionLocked(sess, true)
	r.mu.Unlock()
	if firstCancel != nil {
		firstCancel()
	}
	if cancelErr != nil {
		return cancelled, cancelErr
	}
	return cancelled, nil
}

func (r *Runtime) lookup(id string) (*session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sess, err := r.lookupLocked(id)
	if err != nil {
		return nil, err
	}
	if err := r.loadLocked(sess); err != nil {
		return nil, err
	}
	return sess, nil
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
