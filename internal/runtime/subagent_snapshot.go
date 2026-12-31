package runtime

import (
	"goru/internal/store"
	"goru/internal/tool"
)

func (s *subagentScheduler) countQueuedLocked() int {
	count := 0
	for _, job := range s.queue {
		if !job.canceled {
			count++
		}
	}
	return count
}

func (s *subagentScheduler) queuePositionLocked(job *subagentJob) (position, ahead int, found bool) {
	for _, queued := range s.queue {
		if queued == job {
			return ahead + 1, ahead, true
		}
		if queued.canceled || queued.waiting {
			continue
		}
		ahead++
	}
	return 0, 0, false
}

func (s *subagentScheduler) scheduleResultLocked(meta store.SessionMeta, job *subagentJob, concurrency, maxDepth int) tool.ScheduleSubagentResult {
	result := tool.ScheduleSubagentResult{
		ID:          meta.ID,
		Status:      tool.SubagentQueued,
		Active:      s.active,
		Concurrency: concurrency,
		Queued:      s.countQueuedLocked(),
		Workdir:     meta.Workdir,
		Shell:       normalizeSessionShell(meta.Shell),
		Model:       meta.Model,
		Depth:       meta.Depth,
		MaxDepth:    maxDepth,
	}
	if job.running {
		result.Status = tool.SubagentRunning
		return result
	}
	if pos, ahead, found := s.queuePositionLocked(job); found {
		result.QueuePosition = pos
		result.Ahead = ahead
	}
	return result
}

func (s *subagentScheduler) snapshotChildLocked(meta store.SessionMeta, state *childState, concurrency, maxDepth int) (tool.SubagentInspection, bool) {
	inspection := tool.SubagentInspection{
		ID:       meta.ID,
		Agent:    meta.Agent,
		Title:    meta.Title,
		Workdir:  meta.Workdir,
		Shell:    normalizeSessionShell(meta.Shell),
		Model:    meta.Model,
		Depth:    meta.Depth,
		MaxDepth: maxDepth,
	}
	if state.job != nil {
		job := state.job
		if job.running {
			inspection.Status = tool.SubagentRunning
			inspection.Running = &tool.SubagentRunningState{
				Step:            job.step,
				MaxSteps:        job.maxSteps,
				StartedAt:       job.startedAt,
				Activity:        job.activity,
				Latest:          job.latest,
				InFlight:        cloneInFlight(job.inFlight),
				Trace:           cloneTrace(job.trace),
				PendingMessages: len(state.mailbox),
			}
			return inspection, false
		}
		position, ahead, _ := s.queuePositionLocked(job)
		inspection.Status = tool.SubagentQueued
		inspection.Queued = &tool.SubagentQueuedState{
			Position:    position,
			Ahead:       ahead,
			Running:     s.active,
			Concurrency: concurrency,
			Queued:      s.countQueuedLocked(),
			Since:       job.queuedAt,
		}
		return inspection, false
	}
	inspection.Status = tool.SubagentIdle
	inspection.Idle = &tool.SubagentIdleState{
		LastActivity: state.lastActivity,
		LastStatus:   string(state.lastStatus),
		Last:         state.last,
		LastError:    state.lastError,
		OutputBytes:  state.outputBytes,
		Trace:        cloneTrace(state.trace),
	}
	needLoad := (state.last == "" && state.lastStatus == "") || len(state.trace) == 0 || (state.outputBytes == 0 && state.lastStatus != store.SubagentStatusFailed && state.lastStatus != store.SubagentStatusInterrupted)
	return inspection, needLoad
}
