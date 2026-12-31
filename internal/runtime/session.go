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

func normalizeSessionDepth(meta store.SessionMeta) store.SessionMeta {
	return normalizeLegacySessionDepth(meta, 0)
}

func normalizeLegacySessionDepth(meta store.SessionMeta, fallback int) store.SessionMeta {
	if meta.ParentID == "" || meta.Depth != 0 {
		return meta
	}
	if fallback > 0 {
		meta.Depth = fallback
	} else {
		meta.Depth = 1
	}
	return meta
}

func resolveSessionDepths(metas []store.SessionMeta) []store.SessionMeta {
	byID := make(map[string]store.SessionMeta, len(metas))
	for _, meta := range metas {
		byID[meta.ID] = meta
	}
	cache := make(map[string]int, len(metas))
	visiting := make(map[string]bool)
	var depth func(id string) int
	depth = func(id string) int {
		if known, ok := cache[id]; ok {
			return known
		}
		meta, ok := byID[id]
		if !ok || meta.ParentID == "" {
			cache[id] = 0
			return 0
		}
		if meta.Depth > 0 {
			cache[id] = meta.Depth
			return meta.Depth
		}
		if visiting[id] {
			cache[id] = 1
			return 1
		}
		visiting[id] = true
		derived := depth(meta.ParentID) + 1
		delete(visiting, id)
		cache[id] = derived
		return derived
	}
	out := make([]store.SessionMeta, len(metas))
	for i, meta := range metas {
		meta.Depth = depth(meta.ID)
		out[i] = meta
	}
	return out
}

func (r *Runtime) effectiveWorkdir(workdir string) string {
	if trimmed := strings.TrimSpace(workdir); trimmed != "" {
		return trimmed
	}
	return r.workdir
}

func sessionSummaryFromMeta(meta store.SessionMeta) SessionSummary {
	meta = normalizeSessionDepth(meta)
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
	type listedSession struct {
		summary SessionSummary
		running bool
	}
	r.mu.RLock()
	entries := make([]listedSession, 0, len(r.sessions))
	for _, sess := range r.sessions {
		sess.mu.Lock()
		meta := sess.meta
		running := sess.running
		sess.mu.Unlock()
		entries = append(entries, listedSession{
			summary: sessionSummaryFromMeta(meta),
			running: running,
		})
	}
	r.mu.RUnlock()
	list := make([]SessionSummary, len(entries))
	for i, entry := range entries {
		summary := entry.summary
		summary.Status = r.sessionStatus(summary.ID, entry.running)
		list[i] = summary
	}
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
	detail := r.sessionDetail(sess, cfg)
	sess.mu.Unlock()
	detail.Status = r.sessionStatus(detail.ID, false)
	return detail, nil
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
	detail := r.sessionDetail(sess, cfg)
	running := sess.running
	sess.mu.Unlock()
	detail.Status = r.sessionStatus(id, running)
	return detail, nil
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
		sess.mu.Unlock()
		if errors.Is(err, fs.ErrNotExist) {
			return SessionSummary{}, sessionNotFound(id)
		}
		return SessionSummary{}, fmt.Errorf("persist session meta: %w", err)
	}
	sess.meta = meta
	running := sess.running
	sess.mu.Unlock()
	summary := sessionSummaryFromMeta(meta)
	summary.Status = r.sessionStatus(id, running)
	return summary, nil
}

func (r *Runtime) DeleteSession(id string) error {
	sess, err := r.lookup(id)
	if err != nil {
		return err
	}
	targets, orderedIDs, ok := r.blockSessionTree(id, sess)
	if !ok {
		return sessionNotFound(id)
	}
	for _, targetID := range orderedIDs {
		if err := r.store.DeleteSession(targetID); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.unblockSessions(orderedIDs)
			return fmt.Errorf("delete session file: %w", err)
		}
	}

	r.mu.Lock()
	for targetID, target := range targets {
		if r.sessions[targetID] == target {
			delete(r.sessions, targetID)
		}
		delete(r.blocked, targetID)
	}
	r.mu.Unlock()

	var cancellations []context.CancelFunc
	for _, target := range targets {
		target.mu.Lock()
		cancel := target.cancel
		target.mu.Unlock()
		if cancel != nil {
			cancellations = append(cancellations, cancel)
		}
	}
	cancellations = append(cancellations, r.purgeSubagentSessions(orderedIDs)...)
	for _, cancel := range cancellations {
		cancel()
	}
	return nil
}

func (r *Runtime) CancelSession(id string) (bool, error) {
	sess, err := r.lookup(id)
	if err != nil {
		return false, err
	}
	ids, ok := r.blockSessionTreeIDs(id, sess)
	if !ok {
		return false, sessionNotFound(id)
	}
	defer r.unblockSessions(ids)
	sess.mu.Lock()
	cancel, running := sess.cancel, sess.running
	sess.mu.Unlock()
	jobCancels := r.cancelSubagentWork(ids)
	if cancel != nil {
		cancel()
	}
	for _, jobCancel := range jobCancels {
		jobCancel()
	}
	return running, nil
}

func (r *Runtime) blockSessionTree(id string, expected *session) (map[string]*session, []string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[id] != expected {
		return nil, nil, false
	}
	targets := map[string]*session{id: expected}
	frontier := []string{id}
	for len(frontier) > 0 {
		parent := frontier[0]
		frontier = frontier[1:]
		for childID, child := range r.sessions {
			if _, seen := targets[childID]; seen {
				continue
			}
			child.mu.Lock()
			parentID := child.meta.ParentID
			child.mu.Unlock()
			if parentID == parent {
				targets[childID] = child
				frontier = append(frontier, childID)
			}
		}
	}
	ordered := []string{id}
	descendants := make([]string, 0, len(targets)-1)
	for targetID := range targets {
		if targetID != id {
			descendants = append(descendants, targetID)
		}
	}
	slices.Sort(descendants)
	ordered = append(ordered, descendants...)
	for _, targetID := range ordered {
		r.blocked[targetID] = true
	}
	return targets, ordered, true
}

func (r *Runtime) blockSessionTreeIDs(id string, expected *session) ([]string, bool) {
	_, ids, ok := r.blockSessionTree(id, expected)
	return ids, ok
}

func (r *Runtime) unblockSessions(ids []string) {
	r.mu.Lock()
	for _, id := range ids {
		delete(r.blocked, id)
	}
	r.mu.Unlock()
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
	loaded.Meta = normalizeLegacySessionDepth(loaded.Meta, sess.meta.Depth)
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
		ParentID:             s.meta.ParentID,
		Agent:                s.meta.Agent,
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
