package runtime

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"goru/internal/store"
	"goru/internal/tool"
)

func (r *Runtime) subagentsClosed() bool {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	return closed
}

func subagentsUnavailableError() error {
	return fmt.Errorf("%w: runtime is closed", tool.ErrSubagentsUnavailable)
}

func (r *Runtime) requireCallerSessionLocked(callerID string) (*session, store.SessionMeta, error) {
	caller, err := r.lookupLoadedLocked(callerID)
	if err != nil || caller.deleting {
		return nil, store.SessionMeta{}, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerID)
	}
	return caller, caller.meta, nil
}

func (r *Runtime) requireChildSessionLocked(callerID, taskID string) (*session, store.SessionMeta, error) {
	target, err := r.lookupLoadedLocked(taskID)
	if err != nil || target.deleting {
		return nil, store.SessionMeta{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	if target.meta.ParentID != callerID {
		return nil, store.SessionMeta{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	return target, target.meta, nil
}

func (r *Runtime) canonicalSessionWorkdir(raw string) (string, error) {
	workdir := strings.TrimSpace(raw)
	if workdir == "" {
		return "", fmt.Errorf("%w: session workdir is required", ErrInvalidInput)
	}
	if !filepath.IsAbs(workdir) {
		if !filepath.IsAbs(r.workdir) {
			return "", fmt.Errorf("%w: runtime workdir %q is not absolute", ErrInvalidInput, r.workdir)
		}
		workdir = filepath.Join(r.workdir, workdir)
	}
	return filepath.Clean(workdir), nil
}

func validateWorkdir(path, label string) (string, error) {
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("%w: workdir %q: %w", ErrInvalidInput, label, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: workdir %q is not a directory", ErrInvalidInput, label)
	}
	return path, nil
}

func (r *Runtime) ScheduleSubagent(ctx context.Context, callerSessionID string, req tool.ScheduleSubagentRequest) (tool.ScheduleSubagentResult, error) {
	type plan struct {
		parentMeta  store.SessionMeta
		selected    store.EffectiveSubagent
		modelKey    string
		description string
		prompt      string
		workdir     string
		shell       string
		maxDepth    int
	}
	planValue, err := func() (plan, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed {
			return plan{}, subagentsUnavailableError()
		}
		_, parentMeta, err := r.requireCallerSessionLocked(callerSessionID)
		if err != nil {
			return plan{}, err
		}
		description := strings.TrimSpace(req.Description)
		if description == "" {
			return plan{}, fmt.Errorf("%w: description is required", ErrInvalidInput)
		}
		description = boundSubagentTitle(description)
		if strings.TrimSpace(req.Prompt) == "" {
			return plan{}, fmt.Errorf("%w: prompt is required", ErrInvalidInput)
		}
		cfg, _ := r.config.CurrentWithGeneration()
		maxDepth := cfg.Agent.Subagents.MaxDepth
		if parentMeta.Depth >= maxDepth {
			return plan{}, fmt.Errorf("%w: subagent depth limit reached (depth %d, max_depth %d)", ErrInvalidInput, parentMeta.Depth, maxDepth)
		}
		effective := store.EffectiveSubagents(cfg)
		agentName := strings.TrimSpace(req.SubagentType)
		if agentName == "" {
			agentName = store.GeneralSubagentName
		}
		var selected store.EffectiveSubagent
		found := false
		available := make([]string, len(effective))
		for i, candidate := range effective {
			available[i] = candidate.Name
			if candidate.Name == agentName {
				selected = candidate
				found = true
				break
			}
		}
		if !found {
			return plan{}, tool.UnknownSubagentTypeError{Type: agentName, Available: available}
		}
		baseWorkdir, err := r.canonicalSessionWorkdir(parentMeta.Workdir)
		if err != nil {
			return plan{}, err
		}
		var workdir string
		if req.Workdir == "" {
			workdir, err = validateWorkdir(baseWorkdir, baseWorkdir)
			if err != nil {
				return plan{}, err
			}
		} else {
			rawWorkdir := strings.TrimSpace(req.Workdir)
			if rawWorkdir == "" {
				return plan{}, fmt.Errorf("%w: workdir must not be empty", ErrInvalidInput)
			}
			candidate := rawWorkdir
			if !filepath.IsAbs(candidate) {
				candidate = filepath.Join(baseWorkdir, candidate)
			}
			workdir, err = validateWorkdir(candidate, rawWorkdir)
			if err != nil {
				return plan{}, err
			}
		}
		shell := normalizeSessionShell(parentMeta.Shell)
		if req.Shell != "" {
			rawShell := strings.TrimSpace(req.Shell)
			if rawShell == "" {
				return plan{}, fmt.Errorf("%w: shell must not be empty", ErrInvalidInput)
			}
			canonical, err := r.shells.ValidateChoice(rawShell)
			if err != nil {
				return plan{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			shell = canonical
		}
		modelKey := strings.TrimSpace(selected.Model)
		if req.Model != "" {
			rawModel := strings.TrimSpace(req.Model)
			if rawModel == "" {
				return plan{}, fmt.Errorf("%w: model must not be empty", ErrInvalidInput)
			}
			modelKey = rawModel
		}
		if modelKey == "" {
			modelKey = strings.TrimSpace(parentMeta.Model)
		}
		toolNames, err := r.subagentToolNames(selected)
		if err != nil {
			return plan{}, err
		}
		if _, err := childToolRegistry(r.registry, toolNames); err != nil {
			return plan{}, fmt.Errorf("subagent %q: %w", selected.Name, err)
		}
		return plan{
			parentMeta:  parentMeta,
			selected:    selected,
			modelKey:    modelKey,
			description: description,
			prompt:      req.Prompt,
			workdir:     workdir,
			shell:       shell,
			maxDepth:    maxDepth,
		}, nil
	}()
	if err != nil {
		return tool.ScheduleSubagentResult{}, err
	}
	cfg, gen := r.config.CurrentWithGeneration()
	resolved, err := r.catalog.resolve(ctx, cfg, gen, planValue.modelKey)
	if err != nil {
		return tool.ScheduleSubagentResult{}, fmt.Errorf("resolve subagent model: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return tool.ScheduleSubagentResult{}, subagentsUnavailableError()
	}
	if err := ctx.Err(); err != nil {
		return tool.ScheduleSubagentResult{}, err
	}
	caller, callerMeta, err := r.requireCallerSessionLocked(callerSessionID)
	if err != nil {
		return tool.ScheduleSubagentResult{}, err
	}
	if caller.active != nil && caller.active.cancelRequested {
		return tool.ScheduleSubagentResult{}, context.Canceled
	}
	currentCfg, _ := r.config.CurrentWithGeneration()
	if callerMeta.Depth >= currentCfg.Agent.Subagents.MaxDepth {
		return tool.ScheduleSubagentResult{}, fmt.Errorf("%w: subagent depth limit reached (depth %d, max_depth %d)", ErrInvalidInput, callerMeta.Depth, currentCfg.Agent.Subagents.MaxDepth)
	}
	modelKey := resolved.Key
	now := time.Now().UTC()
	childMeta := store.SessionMeta{
		ID:        newSessionID(),
		Title:     planValue.description,
		Workdir:   planValue.workdir,
		Model:     modelKey,
		Shell:     planValue.shell,
		ParentID:  callerSessionID,
		Depth:     planValue.parentMeta.Depth + 1,
		Agent:     planValue.selected.Name,
		CreatedAt: now,
		UpdatedAt: now,
	}
	child := &session{
		meta:     childMeta,
		entries:  []store.MessageEntry{},
		turns:    []*turn{},
		consumed: make(map[store.ResultRef]struct{}),
		loaded:   true,
	}
	if err := r.store.CreateSession(childMeta); err != nil {
		return tool.ScheduleSubagentResult{}, fmt.Errorf("persist session: %w", err)
	}
	r.sessions[childMeta.ID] = child
	rec := store.TurnRecord{
		ID:       newTurnID(),
		Kind:     store.TurnChild,
		State:    store.TurnQueued,
		Input:    planValue.prompt,
		QueuedAt: now,
	}
	t := &turn{rec: rec}
	child.turns = append(child.turns, t)
	if err := r.appendCommitLocked(child, store.Commit{Turn: &rec}); err != nil {
		delete(r.sessions, childMeta.ID)
		_ = r.store.DeleteSession(childMeta.ID)
		return tool.ScheduleSubagentResult{}, fmt.Errorf("persist subagent queued turn: %w", err)
	}
	r.notifyChangedLocked()
	r.publishLocked(child.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
	r.startReadyChildTurnsLocked()
	r.wakeDispatcherLocked()
	return r.scheduleResultLocked(child, planValue.maxDepth), nil
}

func (r *Runtime) scheduleResultLocked(child *session, maxDepth int) tool.ScheduleSubagentResult {
	concurrency := r.childConcurrencyLocked()
	result := tool.ScheduleSubagentResult{
		ID:          child.meta.ID,
		Status:      tool.SubagentQueued,
		Active:      r.childActive,
		Concurrency: concurrency,
		Queued:      r.queuedChildCountLocked(),
		Workdir:     child.meta.Workdir,
		Shell:       normalizeSessionShell(child.meta.Shell),
		Model:       child.meta.Model,
		Depth:       child.meta.Depth,
		MaxDepth:    maxDepth,
	}
	if child.active != nil {
		result.Status = tool.SubagentRunning
		return result
	}
	queue := r.runnableQueueLocked()
	if queued := firstQueuedTurn(child); queued != nil {
		for i, t := range queue {
			if t == queued {
				result.QueuePosition = i + 1
				result.Ahead = i
				break
			}
		}
	}
	return result
}

func (r *Runtime) SendSubagentMessage(ctx context.Context, callerSessionID, taskID, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return subagentsUnavailableError()
	}
	if _, _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
		return err
	}
	child, _, err := r.requireChildSessionLocked(callerSessionID, taskID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("%w: message is required", ErrInvalidInput)
	}
	now := time.Now().UTC()
	rec := store.TurnRecord{
		ID:       newTurnID(),
		Kind:     store.TurnChild,
		State:    store.TurnQueued,
		Input:    message,
		QueuedAt: now,
	}
	if err := r.appendCommitLocked(child, store.Commit{Turn: &rec}); err != nil {
		return fmt.Errorf("persist subagent queued turn: %w", err)
	}
	t := findTurn(child, rec.ID)
	if t == nil {
		return fmt.Errorf("persist subagent queued turn: missing turn %s", rec.ID)
	}
	r.notifyChangedLocked()
	r.publishLocked(child.meta.ID, SessionEvent{Type: "turn", Turn: t.view()})
	r.startReadyChildTurnsLocked()
	r.wakeDispatcherLocked()
	return nil
}

func (r *Runtime) StopSubagent(ctx context.Context, callerSessionID, taskID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false, subagentsUnavailableError()
	}
	if _, _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
		return false, err
	}
	child, _, err := r.requireChildSessionLocked(callerSessionID, taskID)
	if err != nil {
		return false, err
	}
	tree := r.sessionTreeLocked(child.meta.ID)
	hasWork := false
	for _, node := range tree {
		if !node.loaded {
			if err := r.loadLocked(node); err != nil {
				return false, err
			}
		}
		if node.active != nil || hasQueuedTurn(node) {
			hasWork = true
		}
	}
	if !hasWork {
		return false, nil
	}
	_, firstCancel, cancelErr := r.cancelSessionLocked(child, true)
	if firstCancel != nil {
		firstCancel()
	}
	r.wakeDispatcherLocked()
	if cancelErr != nil {
		return true, cancelErr
	}
	return true, nil
}

func (r *Runtime) ListSubagents(ctx context.Context, callerSessionID string) (tool.SubagentList, error) {
	var empty tool.SubagentList
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return empty, subagentsUnavailableError()
	}
	if _, _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
		return empty, err
	}
	concurrency := r.childConcurrencyLocked()
	metas := make([]store.SessionMeta, 0)
	for _, sess := range r.sessions {
		if sess.deleting || sess.meta.ParentID != callerSessionID {
			continue
		}
		metas = append(metas, sess.meta)
	}
	slices.SortFunc(metas, func(a, b store.SessionMeta) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	summaries := make([]tool.SubagentSummary, 0, len(metas))
	for _, meta := range metas {
		sess := r.sessions[meta.ID]
		status := tool.SubagentIdle
		if sess.active != nil {
			status = tool.SubagentRunning
		} else if hasQueuedTurn(sess) {
			status = tool.SubagentQueued
		}
		summaries = append(summaries, tool.SubagentSummary{
			ID:     meta.ID,
			Agent:  meta.Agent,
			Title:  meta.Title,
			Status: status,
		})
	}
	return tool.SubagentList{
		Capacity: tool.SubagentCapacity{
			Active:      r.childActive,
			Concurrency: concurrency,
			Queued:      r.queuedChildCountLocked(),
		},
		Subagents: summaries,
	}, nil
}
