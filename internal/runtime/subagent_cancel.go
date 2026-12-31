package runtime

import (
	"context"
	"fmt"
	"time"

	"goru/internal/store"
	"goru/internal/tool"
)

func (r *Runtime) cancelSubagentWork(ids []string) ([]context.CancelFunc, error) {
	s := r.scheduler
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	var cancels []context.CancelFunc
	seen := make(map[*subagentJob]struct{})
	addCancel := func(job *subagentJob) {
		if job == nil {
			return
		}
		job.canceled = true
		if _, ok := seen[job]; ok {
			return
		}
		seen[job] = struct{}{}
		if job.running && job.cancel != nil {
			cancels = append(cancels, job.cancel)
			job.cancel = nil
		}
	}
	now := time.Now().UTC()
	eventsByChild := make(map[string][]store.SubagentEvent)
	addCanceledRun := func(childID, runID string) {
		if childID == "" || runID == "" {
			return
		}
		eventsByChild[childID] = append(eventsByChild[childID], store.SubagentEvent{
			Type:      store.SubagentEventFinished,
			RunID:     runID,
			Status:    store.SubagentStatusCanceled,
			Timestamp: now,
		})
	}
	addDiscardedNotif := func(n pendingNotification) {
		if n.runID == "" || n.result.TaskID == "" {
			return
		}
		eventsByChild[n.result.TaskID] = append(eventsByChild[n.result.TaskID], store.SubagentEvent{
			Type:      store.SubagentEventDelivered,
			RunID:     n.runID,
			Timestamp: now,
		})
	}

	s.mu.Lock()
	kept := s.queue[:0]
	for _, job := range s.queue {
		if _, ok := idSet[job.target]; ok {
			addCancel(job)
			continue
		}
		kept = append(kept, job)
	}
	s.queue = kept
	for _, id := range ids {
		if state := s.children[id]; state != nil {
			hadWork := state.job != nil || len(state.mailbox) > 0
			if state.job != nil {
				addCanceledRun(id, state.job.runID)
				addCancel(state.job)
			}
			for _, queued := range state.mailbox {
				addCanceledRun(id, queued.runID)
			}
			for _, n := range state.pending {
				addDiscardedNotif(n)
			}
			state.job = nil
			state.mailbox = nil
			state.pending = nil
			if hadWork {
				state.lastStatus = store.SubagentStatusCanceled
				state.lastError = ""
				state.lastActivity = now
			}
		}
		if job := s.resumeJobs[id]; job != nil {
			addCancel(job)
			for _, n := range job.claimed {
				addDiscardedNotif(n)
			}
			job.claimed = nil
			delete(s.resumeJobs, id)
		}
		for _, n := range s.inbox[id] {
			addDiscardedNotif(n)
		}
		s.inbox[id] = nil
	}
	s.notifyStateChangedLocked()
	s.signalLocked()
	s.mu.Unlock()

	var persistErr error
	for childID, events := range eventsByChild {
		if err := r.store.AppendSubagentEvents(childID, events...); err != nil && persistErr == nil {
			persistErr = fmt.Errorf("persist cancelled subagent events for %s: %w", childID, err)
		}
	}
	return cancels, persistErr
}

func (r *Runtime) purgeSubagentSessions(ids []string) []context.CancelFunc {
	s := r.scheduler
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	var cancels []context.CancelFunc
	seen := make(map[*subagentJob]struct{})
	addCancel := func(job *subagentJob) {
		if job == nil {
			return
		}
		job.canceled = true
		if _, ok := seen[job]; ok {
			return
		}
		seen[job] = struct{}{}
		if job.cancel != nil {
			cancels = append(cancels, job.cancel)
			job.cancel = nil
		}
	}
	s.mu.Lock()
	kept := s.queue[:0]
	for _, job := range s.queue {
		if _, ok := idSet[job.target]; ok {
			job.canceled = true
			if job.running {
				addCancel(job)
			}
			continue
		}
		kept = append(kept, job)
	}
	s.queue = kept
	for _, id := range ids {
		if state := s.children[id]; state != nil {
			addCancel(state.job)
			delete(s.children, id)
		}
		if job := s.resumeJobs[id]; job != nil {
			addCancel(job)
			delete(s.resumeJobs, id)
		}
		delete(s.inbox, id)
	}
	s.notifyStateChangedLocked()
	s.signalLocked()
	s.mu.Unlock()
	return cancels
}

func (r *Runtime) sessionStatus(id string, running bool) string {
	if running {
		return string(tool.SubagentRunning)
	}
	s := r.scheduler
	s.mu.Lock()
	defer s.mu.Unlock()
	if state := s.children[id]; state != nil && state.job != nil {
		if state.job.running {
			return string(tool.SubagentRunning)
		}
		return string(tool.SubagentQueued)
	}
	if s.resumeJobs[id] != nil {
		return string(tool.SubagentQueued)
	}
	return string(tool.SubagentIdle)
}
