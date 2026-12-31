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

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

func (r *Runtime) subagentsClosed() bool {
	r.scheduler.mu.Lock()
	closed := r.scheduler.closed
	r.scheduler.mu.Unlock()
	return closed
}

func subagentsUnavailableError() error {
	return fmt.Errorf("%w: runtime is closed", tool.ErrSubagentsUnavailable)
}

func (r *Runtime) requireCallerSession(callerID string) (store.SessionMeta, error) {
	caller, err := r.lookup(callerID)
	if err != nil {
		return store.SessionMeta{}, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerID)
	}
	r.mu.RLock()
	blocked := r.blocked[callerID]
	r.mu.RUnlock()
	if blocked {
		return store.SessionMeta{}, fmt.Errorf("%w: caller session %q is being cancelled", tool.ErrSubagentNotFound, callerID)
	}
	caller.mu.Lock()
	meta := caller.meta
	caller.mu.Unlock()
	return meta, nil
}

func (r *Runtime) requireChildSession(callerID, taskID string) (*session, store.SessionMeta, error) {
	target, err := r.lookup(taskID)
	if err != nil {
		return nil, store.SessionMeta{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	target.mu.Lock()
	meta := target.meta
	target.mu.Unlock()
	if meta.ParentID != callerID {
		return nil, store.SessionMeta{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	return target, meta, nil
}

func (r *Runtime) canonicalSessionWorkdir(raw string) string {
	workdir := strings.TrimSpace(raw)
	if workdir == "" {
		workdir = r.workdir
	}
	if !filepath.IsAbs(workdir) {
		if filepath.IsAbs(r.workdir) {
			workdir = filepath.Join(r.workdir, workdir)
		} else if abs, err := filepath.Abs(workdir); err == nil {
			workdir = abs
		}
	}
	return filepath.Clean(workdir)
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
	var zero tool.ScheduleSubagentResult
	if r.subagentsClosed() {
		return zero, subagentsUnavailableError()
	}
	parentMeta, err := r.requireCallerSession(callerSessionID)
	if err != nil {
		return zero, err
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		return zero, fmt.Errorf("%w: description is required", ErrInvalidInput)
	}
	description = boundSubagentTitle(description)
	if strings.TrimSpace(req.Prompt) == "" {
		return zero, fmt.Errorf("%w: prompt is required", ErrInvalidInput)
	}
	prompt := req.Prompt
	cfg, gen := r.config.CurrentWithGeneration()
	maxDepth := cfg.Agent.Subagents.MaxDepth
	if parentMeta.Depth >= maxDepth {
		return zero, fmt.Errorf("%w: subagent depth limit reached (depth %d, max_depth %d)", ErrInvalidInput, parentMeta.Depth, maxDepth)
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
		}
	}
	if !found {
		return zero, tool.UnknownSubagentTypeError{Type: agentName, Available: available}
	}
	baseWorkdir := r.canonicalSessionWorkdir(parentMeta.Workdir)
	var workdir string
	if req.Workdir == "" {
		workdir, err = validateWorkdir(baseWorkdir, baseWorkdir)
		if err != nil {
			return zero, err
		}
	} else {
		rawWorkdir := strings.TrimSpace(req.Workdir)
		if rawWorkdir == "" {
			return zero, fmt.Errorf("%w: workdir must not be empty", ErrInvalidInput)
		}
		candidate := rawWorkdir
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(baseWorkdir, candidate)
		}
		workdir, err = validateWorkdir(candidate, rawWorkdir)
		if err != nil {
			return zero, err
		}
	}
	shell := normalizeSessionShell(parentMeta.Shell)
	if req.Shell != "" {
		rawShell := strings.TrimSpace(req.Shell)
		if rawShell == "" {
			return zero, fmt.Errorf("%w: shell must not be empty", ErrInvalidInput)
		}
		canonical, err := r.shells.ValidateChoice(rawShell)
		if err != nil {
			return zero, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		shell = canonical
	}
	modelKey := strings.TrimSpace(selected.Model)
	if req.Model != "" {
		rawModel := strings.TrimSpace(req.Model)
		if rawModel == "" {
			return zero, fmt.Errorf("%w: model must not be empty", ErrInvalidInput)
		}
		modelKey = rawModel
	}
	if modelKey == "" {
		modelKey = strings.TrimSpace(parentMeta.Model)
	}
	resolved, err := r.catalog.resolve(ctx, cfg, gen, modelKey)
	if err != nil {
		return zero, fmt.Errorf("resolve subagent model: %w", err)
	}
	modelKey = resolved.Key
	toolNames, err := r.subagentToolNames(selected)
	if err != nil {
		return zero, err
	}
	if _, err := childToolRegistry(r.registry, toolNames); err != nil {
		return zero, fmt.Errorf("subagent %q: %w", selected.Name, err)
	}
	now := time.Now().UTC()
	childMeta := store.SessionMeta{
		ID:        newSessionID(),
		Title:     description,
		Workdir:   workdir,
		Model:     modelKey,
		Shell:     shell,
		ParentID:  callerSessionID,
		Depth:     parentMeta.Depth + 1,
		Agent:     selected.Name,
		CreatedAt: now,
		UpdatedAt: now,
	}
	child := &session{
		meta:        childMeta,
		entries:     []store.MessageEntry{},
		compactions: []store.CompactionEntry{},
		loaded:      true,
	}
	if err := r.store.CreateSession(childMeta); err != nil {
		return zero, fmt.Errorf("persist session: %w", err)
	}
	if !r.registerChildSession(callerSessionID, child) {
		_ = r.store.DeleteSession(childMeta.ID)
		return zero, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerSessionID)
	}
	result, err := r.startChildJob(childMeta, prompt)
	if err != nil {
		r.unregisterSession(childMeta.ID, child)
		_ = r.store.DeleteSession(childMeta.ID)
		return zero, err
	}
	return result, nil
}

func (r *Runtime) registerChildSession(callerID string, child *session) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.sessions[callerID]; !ok || r.blocked[callerID] {
		return false
	}
	if r.blocked[child.meta.ID] {
		return false
	}
	r.sessions[child.meta.ID] = child
	return true
}

func (r *Runtime) unregisterSession(id string, sess *session) {
	r.mu.Lock()
	if r.sessions[id] == sess {
		delete(r.sessions, id)
	}
	r.mu.Unlock()
}

func (r *Runtime) startChildJob(meta store.SessionMeta, message string) (tool.ScheduleSubagentResult, error) {
	var zero tool.ScheduleSubagentResult
	cfg, _ := r.config.CurrentWithGeneration()
	concurrency := cfg.Agent.Subagents.Concurrency
	maxDepth := cfg.Agent.Subagents.MaxDepth
	s := r.scheduler
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return zero, subagentsUnavailableError()
	}
	if r.sessionBlocked(meta.ParentID) || r.sessionBlocked(meta.ID) || !r.sessionRegistered(meta.ID) {
		s.mu.Unlock()
		return zero, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, meta.ID)
	}
	now := time.Now().UTC()
	runID := newRunID()
	if err := r.store.AppendSubagentEvents(meta.ID, store.SubagentEvent{
		Type:      store.SubagentEventQueued,
		RunID:     runID,
		Message:   message,
		Timestamp: now,
	}); err != nil {
		s.mu.Unlock()
		return zero, fmt.Errorf("persist subagent queued event: %w", err)
	}
	state := s.ensureChildLocked(meta)
	job := &subagentJob{
		kind:     jobChildTurn,
		runID:    runID,
		target:   meta.ID,
		parent:   meta.ParentID,
		message:  message,
		queuedAt: now,
	}
	state.job = job
	s.queue = append(s.queue, job)
	s.signalLocked()
	s.ensureStarted(r)
	starts := r.dispatchLocked(concurrency)
	valid := job.running
	if !valid && !job.canceled {
		_, _, valid = s.queuePositionLocked(job)
	}
	if !valid {
		s.mu.Unlock()
		r.startScheduledJobs(starts)
		return zero, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, meta.ID)
	}
	result := s.scheduleResultLocked(meta, job, concurrency, maxDepth)
	s.mu.Unlock()
	r.startScheduledJobs(starts)
	return result, nil
}

func (r *Runtime) SendSubagentMessage(ctx context.Context, callerSessionID, taskID, message string) error {
	if r.subagentsClosed() {
		return subagentsUnavailableError()
	}
	if _, err := r.requireCallerSession(callerSessionID); err != nil {
		return err
	}
	_, meta, err := r.requireChildSession(callerSessionID, taskID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("%w: message is required", ErrInvalidInput)
	}
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return subagentsUnavailableError()
	}
	if r.sessionBlocked(callerSessionID) || r.sessionBlocked(meta.ID) || !r.sessionRegistered(meta.ID) {
		return fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	now := time.Now().UTC()
	runID := newRunID()
	if err := r.store.AppendSubagentEvents(meta.ID, store.SubagentEvent{
		Type:      store.SubagentEventQueued,
		RunID:     runID,
		Message:   message,
		Timestamp: now,
	}); err != nil {
		return fmt.Errorf("persist subagent queued event: %w", err)
	}
	state := s.ensureChildLocked(meta)
	if state.job != nil {
		state.mailbox = append(state.mailbox, queuedRun{
			runID:    runID,
			message:  message,
			queuedAt: now,
		})
	} else {
		job := &subagentJob{
			kind:     jobChildTurn,
			runID:    runID,
			target:   meta.ID,
			parent:   meta.ParentID,
			message:  message,
			queuedAt: now,
		}
		state.job = job
		s.queue = append(s.queue, job)
	}
	s.signalLocked()
	s.ensureStarted(r)
	return nil
}

func (r *Runtime) StopSubagent(ctx context.Context, callerSessionID, taskID string) (bool, error) {
	if r.subagentsClosed() {
		return false, subagentsUnavailableError()
	}
	if _, err := r.requireCallerSession(callerSessionID); err != nil {
		return false, err
	}
	if _, _, err := r.requireChildSession(callerSessionID, taskID); err != nil {
		return false, err
	}
	s := r.scheduler
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, subagentsUnavailableError()
	}
	if r.sessionBlocked(callerSessionID) || r.sessionBlocked(taskID) || !r.sessionRegistered(taskID) {
		s.mu.Unlock()
		return false, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	state := s.children[taskID]
	if state == nil || state.job == nil {
		s.mu.Unlock()
		return false, nil
	}
	now := time.Now().UTC()
	job := state.job
	job.canceled = true
	events := make([]store.SubagentEvent, 0, 1+len(state.mailbox)+len(state.pending))
	if job.runID != "" {
		events = append(events, store.SubagentEvent{
			Type:      store.SubagentEventFinished,
			RunID:     job.runID,
			Status:    store.SubagentStatusCanceled,
			Timestamp: now,
		})
	}
	for _, queued := range state.mailbox {
		if queued.runID != "" {
			events = append(events, store.SubagentEvent{
				Type:      store.SubagentEventFinished,
				RunID:     queued.runID,
				Status:    store.SubagentStatusCanceled,
				Timestamp: now,
			})
		}
	}
	for _, n := range state.pending {
		if n.runID != "" {
			events = append(events, store.SubagentEvent{
				Type:      store.SubagentEventDelivered,
				RunID:     n.runID,
				Timestamp: now,
			})
		}
	}
	state.job = nil
	state.mailbox = nil
	state.pending = nil
	state.lastStatus = store.SubagentStatusCanceled
	state.lastError = ""
	state.lastActivity = now
	var cancel context.CancelFunc
	if job.running {
		cancel = job.cancel
	} else {
		s.removeQueuedLocked(job)
	}
	s.notifyStateChangedLocked()
	s.signalLocked()
	s.mu.Unlock()
	if len(events) > 0 {
		_ = r.store.AppendSubagentEvents(taskID, events...)
	}
	if cancel != nil {
		cancel()
	}
	return true, nil
}

func (r *Runtime) childMetas(callerID string) []store.SessionMeta {
	r.mu.RLock()
	out := make([]store.SessionMeta, 0)
	for id, sess := range r.sessions {
		if r.blocked[id] {
			continue
		}
		sess.mu.Lock()
		meta := sess.meta
		sess.mu.Unlock()
		if meta.ParentID == callerID {
			out = append(out, meta)
		}
	}
	r.mu.RUnlock()
	slices.SortFunc(out, func(a, b store.SessionMeta) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func (r *Runtime) ListSubagents(ctx context.Context, callerSessionID string) (tool.SubagentList, error) {
	var empty tool.SubagentList
	if r.subagentsClosed() {
		return empty, subagentsUnavailableError()
	}
	if _, err := r.requireCallerSession(callerSessionID); err != nil {
		return empty, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	concurrency := cfg.Agent.Subagents.Concurrency
	metas := r.childMetas(callerSessionID)
	summaries := make([]tool.SubagentSummary, 0, len(metas))
	s := r.scheduler
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return empty, subagentsUnavailableError()
	}
	for _, meta := range metas {
		state := s.ensureChildLocked(meta)
		status := tool.SubagentIdle
		if state.job != nil {
			if state.job.running {
				status = tool.SubagentRunning
			} else {
				status = tool.SubagentQueued
			}
		}
		summaries = append(summaries, tool.SubagentSummary{
			ID:     meta.ID,
			Agent:  meta.Agent,
			Title:  meta.Title,
			Status: status,
		})
	}
	list := tool.SubagentList{
		Capacity: tool.SubagentCapacity{
			Active:      s.active,
			Concurrency: concurrency,
			Queued:      s.countQueuedLocked(),
		},
		Subagents: summaries,
	}
	s.mu.Unlock()
	return list, nil
}

func (r *Runtime) InspectSubagent(ctx context.Context, callerSessionID, taskID string, opts tool.InspectSubagentOptions) (tool.SubagentInspection, error) {
	if r.subagentsClosed() {
		return tool.SubagentInspection{}, subagentsUnavailableError()
	}
	if _, err := r.requireCallerSession(callerSessionID); err != nil {
		return tool.SubagentInspection{}, err
	}
	target, meta, err := r.requireChildSession(callerSessionID, taskID)
	if err != nil {
		return tool.SubagentInspection{}, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	concurrency := cfg.Agent.Subagents.Concurrency
	maxDepth := cfg.Agent.Subagents.MaxDepth
	s := r.scheduler
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return tool.SubagentInspection{}, subagentsUnavailableError()
	}
	if r.sessionBlocked(callerSessionID) || r.sessionBlocked(taskID) || !r.sessionRegistered(taskID) {
		s.mu.Unlock()
		return tool.SubagentInspection{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, taskID)
	}
	state := s.ensureChildLocked(meta)
	inspection, needLoad := s.snapshotChildLocked(meta, state, concurrency, maxDepth)
	s.mu.Unlock()

	metaUpdatedAt := meta.UpdatedAt
	var rawOutput string
	loadedEntries := false
	if needLoad || opts.IncludeOutput {
		if err := r.load(target); err == nil {
			target.mu.Lock()
			entries := slices.Clone(target.entries)
			metaUpdatedAt = target.meta.UpdatedAt
			target.mu.Unlock()
			loadedEntries = true
			rawOutput = rawLastAssistantContent(entries)
			loadedLast := lastAssistantContent(entries)
			if loadedLast != "" {
				loadedLast = trimTailUTF8(loadedLast, idleLastMaxBytes)
			}
			loadedTrace := reconstructTraceFromEntries(entries)
			s.mu.Lock()
			current := s.children[taskID]
			if current != nil && current.job == nil {
				if current.last == "" && loadedLast != "" {
					current.last = loadedLast
				}
				if len(current.trace) == 0 && len(loadedTrace) > 0 {
					current.trace = loadedTrace
				}
				if current.outputBytes == 0 && len(rawOutput) > 0 {
					current.outputBytes = len(rawOutput)
				}
			}
			if current != nil {
				inspection, _ = s.snapshotChildLocked(meta, current, concurrency, maxDepth)
			}
			s.mu.Unlock()
		}
	}
	if inspection.Status == tool.SubagentIdle && inspection.Idle != nil && inspection.Idle.LastActivity.IsZero() {
		inspection.Idle.LastActivity = metaUpdatedAt
	}
	if opts.IncludeOutput {
		if !loadedEntries {
			rawOutput = ""
		}
		inspection.Output = sliceOutputUTF8(rawOutput, opts.OutputOffset, opts.OutputLimit)
	}
	return inspection, nil
}

func rawLastAssistantContent(entries []store.MessageEntry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Role != llm.RoleAssistant {
			continue
		}
		return entry.Content
	}
	return ""
}

func lastAssistantContent(entries []store.MessageEntry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Role != llm.RoleAssistant {
			continue
		}
		if strings.TrimSpace(entry.Content) == "" {
			return emptySubagentResponse
		}
		return entry.Content
	}
	return ""
}
