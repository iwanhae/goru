package runtime

import (
	"context"
	"fmt"
	"slices"
	"time"

	"goru/internal/store"
	"goru/internal/tool"
)

const waitOutputMaxBytes = 16384

type waitTarget struct {
	id   string
	sess *session
	meta store.SessionMeta
}

func (r *Runtime) WaitSubagents(ctx context.Context, callerSessionID string, req tool.WaitSubagentsRequest) (tool.WaitSubagentsResult, error) {
	if r.subagentsClosed() {
		return tool.WaitSubagentsResult{}, subagentsUnavailableError()
	}
	if _, err := r.requireCallerSession(callerSessionID); err != nil {
		return tool.WaitSubagentsResult{}, err
	}
	if len(req.TaskIDs) == 0 {
		return tool.WaitSubagentsResult{}, fmt.Errorf("%w: task_ids is required", ErrInvalidInput)
	}
	mode := req.Mode
	if mode == "" {
		mode = tool.WaitModeAny
	}
	if mode != tool.WaitModeAny && mode != tool.WaitModeAll {
		return tool.WaitSubagentsResult{}, fmt.Errorf("%w: invalid mode %q", ErrInvalidInput, mode)
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	targets := make([]waitTarget, 0, len(req.TaskIDs))
	for _, taskID := range req.TaskIDs {
		sess, meta, err := r.requireChildSession(callerSessionID, taskID)
		if err != nil {
			return tool.WaitSubagentsResult{}, err
		}
		targets = append(targets, waitTarget{id: taskID, sess: sess, meta: meta})
	}

	cfg, _ := r.config.CurrentWithGeneration()
	concurrency := cfg.Agent.Subagents.Concurrency
	maxDepth := cfg.Agent.Subagents.MaxDepth

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	s := r.scheduler
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return tool.WaitSubagentsResult{}, subagentsUnavailableError()
		}
		if r.sessionBlocked(callerSessionID) || !r.sessionRegistered(callerSessionID) {
			s.mu.Unlock()
			return tool.WaitSubagentsResult{}, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerSessionID)
		}

		settledSet := make(map[string]struct{}, len(targets))
		for _, target := range targets {
			if r.sessionBlocked(target.id) || !r.sessionRegistered(target.id) {
				s.mu.Unlock()
				return tool.WaitSubagentsResult{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, target.id)
			}
			state := s.ensureChildLocked(target.meta)
			if state.job == nil && len(state.mailbox) == 0 {
				settledSet[target.id] = struct{}{}
			}
		}

		satisfied := false
		if mode == tool.WaitModeAny {
			satisfied = len(settledSet) > 0
		} else {
			satisfied = len(settledSet) == len(targets)
		}

		if satisfied {
			consumed := s.consumeParentNotificationsLocked(callerSessionID, settledSet)
			items := make([]tool.SubagentWaitItem, len(targets))
			for i, target := range targets {
				state := s.ensureChildLocked(target.meta)
				inspection, _ := s.snapshotChildLocked(target.meta, state, concurrency, maxDepth)
				_, isSettled := settledSet[target.id]
				items[i] = tool.SubagentWaitItem{
					Inspection: inspection,
					Settled:    isSettled,
					Status:     string(state.lastStatus),
					Error:      state.lastError,
				}
			}
			s.mu.Unlock()

			if err := r.populateWaitOutputs(targets, items); err != nil {
				r.restoreChatNotifications(callerSessionID, consumed)
				return tool.WaitSubagentsResult{}, err
			}
			if err := r.markNotificationsDelivered(consumed); err != nil {
				r.restoreChatNotifications(callerSessionID, consumed)
				return tool.WaitSubagentsResult{}, err
			}
			return tool.WaitSubagentsResult{
				Mode:     mode,
				TimedOut: false,
				Items:    items,
			}, nil
		}

		ch := s.stateChanged
		s.mu.Unlock()

		select {
		case <-ch:
			continue
		case <-timer.C:
			return r.buildWaitTimeoutResult(callerSessionID, mode, targets, concurrency, maxDepth)
		case <-ctx.Done():
			return tool.WaitSubagentsResult{}, ctx.Err()
		}
	}
}

func (s *subagentScheduler) consumeParentNotificationsLocked(parentID string, settledSet map[string]struct{}) []pendingNotification {
	if len(settledSet) == 0 {
		return nil
	}
	inbox := s.inbox[parentID]
	var consumed []pendingNotification
	if len(inbox) > 0 {
		remaining := make([]pendingNotification, 0, len(inbox))
		for _, n := range inbox {
			if _, ok := settledSet[n.result.TaskID]; ok {
				consumed = append(consumed, n)
			} else {
				remaining = append(remaining, n)
			}
		}
		if len(remaining) == 0 {
			s.inbox[parentID] = nil
		} else {
			s.inbox[parentID] = remaining
		}
	}
	if job := s.resumeJobs[parentID]; job != nil && len(s.inbox[parentID]) == 0 && !job.running {
		job.canceled = true
		s.removeQueuedLocked(job)
		delete(s.resumeJobs, parentID)
	}
	return consumed
}

func (r *Runtime) populateWaitOutputs(targets []waitTarget, items []tool.SubagentWaitItem) error {
	for i, target := range targets {
		if !items[i].Settled {
			continue
		}
		if err := r.load(target.sess); err != nil {
			return fmt.Errorf("load subagent %s: %w", target.id, err)
		}
		target.sess.mu.Lock()
		entries := slices.Clone(target.sess.entries)
		metaUpdatedAt := target.sess.meta.UpdatedAt
		target.sess.mu.Unlock()

		rawOutput := rawLastAssistantContent(entries)
		items[i].Output = sliceOutputUTF8(rawOutput, 0, waitOutputMaxBytes)
		if items[i].Inspection.Idle != nil {
			if items[i].Inspection.Idle.LastActivity.IsZero() {
				items[i].Inspection.Idle.LastActivity = metaUpdatedAt
			}
			if items[i].Inspection.Idle.OutputBytes == 0 && len(rawOutput) > 0 {
				items[i].Inspection.Idle.OutputBytes = len(rawOutput)
			}
			if len(items[i].Inspection.Idle.Trace) == 0 {
				items[i].Inspection.Idle.Trace = reconstructTraceFromEntries(entries)
			}
		}
	}
	return nil
}

func (r *Runtime) buildWaitTimeoutResult(callerSessionID string, mode tool.WaitSubagentMode, targets []waitTarget, concurrency, maxDepth int) (tool.WaitSubagentsResult, error) {
	s := r.scheduler
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return tool.WaitSubagentsResult{}, subagentsUnavailableError()
	}
	if r.sessionBlocked(callerSessionID) || !r.sessionRegistered(callerSessionID) {
		s.mu.Unlock()
		return tool.WaitSubagentsResult{}, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerSessionID)
	}
	items := make([]tool.SubagentWaitItem, len(targets))
	for i, target := range targets {
		if r.sessionBlocked(target.id) || !r.sessionRegistered(target.id) {
			s.mu.Unlock()
			return tool.WaitSubagentsResult{}, fmt.Errorf("%w: %q", tool.ErrSubagentNotFound, target.id)
		}
		state := s.ensureChildLocked(target.meta)
		inspection, _ := s.snapshotChildLocked(target.meta, state, concurrency, maxDepth)
		items[i] = tool.SubagentWaitItem{
			Inspection: inspection,
			Settled:    state.job == nil && len(state.mailbox) == 0,
			Status:     string(state.lastStatus),
			Error:      state.lastError,
		}
	}
	s.mu.Unlock()
	return tool.WaitSubagentsResult{
		Mode:     mode,
		TimedOut: true,
		Items:    items,
	}, nil
}
