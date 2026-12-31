package runtime

import (
	"fmt"
	"slices"
	"time"

	"goru/internal/store"
)

func notificationEntries(notifications []pendingNotification, now time.Time) []store.MessageEntry {
	if len(notifications) == 0 {
		return []store.MessageEntry{}
	}
	entries := make([]store.MessageEntry, len(notifications))
	for i, notification := range notifications {
		res := notification.result
		entries[i] = store.MessageEntry{
			Kind:           store.MessageKindSubagentResult,
			SubagentResult: &res,
			Timestamp:      now,
		}
	}
	return entries
}

func (r *Runtime) markNotificationsDelivered(notifications []pendingNotification) error {
	if len(notifications) == 0 {
		return nil
	}
	now := time.Now().UTC()
	byChild := make(map[string][]store.SubagentEvent)
	for _, n := range notifications {
		if n.runID == "" || n.result.TaskID == "" {
			continue
		}
		byChild[n.result.TaskID] = append(byChild[n.result.TaskID], store.SubagentEvent{
			Type:      store.SubagentEventDelivered,
			RunID:     n.runID,
			Timestamp: now,
		})
	}
	for childID, events := range byChild {
		if err := r.store.AppendSubagentEvents(childID, events...); err != nil {
			return fmt.Errorf("persist delivered subagent events for %s: %w", childID, err)
		}
	}
	return nil
}

func (s *subagentScheduler) ensureChildLocked(meta store.SessionMeta) *childState {
	state := s.children[meta.ID]
	if state == nil {
		state = &childState{
			id:       meta.ID,
			parentID: meta.ParentID,
			agent:    meta.Agent,
			title:    meta.Title,
		}
		s.children[meta.ID] = state
		return state
	}
	state.agent = meta.Agent
	state.title = meta.Title
	return state
}

func (s *subagentScheduler) flushPendingLocked(r *Runtime, state *childState) {
	if len(state.pending) == 0 {
		return
	}
	pending := state.pending
	state.pending = nil
	if !r.sessionRegistered(state.parentID) {
		return
	}
	for _, notification := range pending {
		notification.result.TaskID = state.id
		notification.result.Agent = state.agent
		notification.result.Title = state.title
		s.inbox[state.parentID] = append(s.inbox[state.parentID], notification)
	}
	s.ensureResumeLocked(r, state.parentID)
}

func (s *subagentScheduler) ensureResumeLocked(r *Runtime, parentID string) {
	if s.closed || s.resumeJobs[parentID] != nil {
		return
	}
	if !r.sessionRegistered(parentID) {
		return
	}
	job := &subagentJob{
		kind:     jobParentResume,
		target:   parentID,
		queuedAt: time.Now().UTC(),
	}
	s.resumeJobs[parentID] = job
	s.queue = append(s.queue, job)
	s.signalLocked()
}

func (s *subagentScheduler) rescheduleResumeLocked(r *Runtime, parentID string, waiting bool) {
	if s.closed || s.resumeJobs[parentID] != nil {
		return
	}
	if !r.sessionRegistered(parentID) {
		return
	}
	job := &subagentJob{
		kind:     jobParentResume,
		target:   parentID,
		queuedAt: time.Now().UTC(),
		waiting:  waiting,
	}
	if waiting {
		if exists, busy := r.sessionState(parentID); !exists || !busy {
			job.waiting = false
		}
	}
	s.resumeJobs[parentID] = job
	s.queue = append(s.queue, job)
	s.signalLocked()
}

func (r *Runtime) claimParentNotificationsForChat(parentID string) []pendingNotification {
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	var notifications []pendingNotification
	notifications = append(notifications, s.inbox[parentID]...)
	s.inbox[parentID] = nil
	if job := s.resumeJobs[parentID]; job != nil {
		job.canceled = true
		if len(job.claimed) > 0 {
			notifications = append(slices.Clone(job.claimed), notifications...)
			job.claimed = nil
		}
		s.removeQueuedLocked(job)
		delete(s.resumeJobs, parentID)
	}
	return notifications
}

func (r *Runtime) restoreChatNotifications(parentID string, notifications []pendingNotification) {
	if len(notifications) == 0 {
		return
	}
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !r.sessionRegistered(parentID) {
		return
	}
	existing := s.inbox[parentID]
	s.inbox[parentID] = append(slices.Clone(notifications), existing...)
	s.ensureResumeLocked(r, parentID)
	s.signalLocked()
}

func (r *Runtime) restoreParentClaim(job *subagentJob, rescheduleBusy bool) {
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		job.claimed = nil
		return
	}
	claimed := job.claimed
	job.claimed = nil
	if len(claimed) == 0 || job.canceled {
		return
	}
	parentID := job.target
	if s.resumeJobs[parentID] == job {
		delete(s.resumeJobs, parentID)
	}
	if !r.sessionRegistered(parentID) {
		return
	}
	existing := s.inbox[parentID]
	s.inbox[parentID] = append(slices.Clone(claimed), existing...)
	if rescheduleBusy {
		s.rescheduleResumeLocked(r, parentID, true)
	} else {
		job.suppressResume = true
	}
	s.signalLocked()
}

func (r *Runtime) releaseParentClaim(job *subagentJob) {
	s := r.scheduler
	s.mu.Lock()
	job.claimed = nil
	s.mu.Unlock()
}
