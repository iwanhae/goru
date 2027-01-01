package runtime

import (
	"context"

	"goru/internal/textutil"
	"goru/internal/tool"
)

func countPendingUserMailbox(sess *session) int {
	count := 0
	for _, item := range sess.mailbox {
		if item.kind == mailboxUser {
			count++
		}
	}
	return count
}

func (r *Runtime) InspectSubagent(ctx context.Context, callerSessionID, taskID string) (tool.SubagentInspection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return tool.SubagentInspection{}, subagentsUnavailableError()
	}
	if _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
		return tool.SubagentInspection{}, err
	}
	child, err := r.requireChildSessionLocked(callerSessionID, taskID)
	if err != nil {
		return tool.SubagentInspection{}, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	meta := child.meta
	inspection := tool.SubagentInspection{
		ID:       meta.ID,
		Agent:    meta.Agent,
		Title:    r.sessionTitleLocked(cfg, child),
		Workdir:  meta.Workdir,
		Shell:    meta.Shell,
		Model:    meta.Model,
		Depth:    meta.Depth,
		MaxDepth: cfg.Agent.Subagents.MaxDepth,
	}
	if child.active != nil {
		run := child.active
		inspection.Status = tool.SubagentRunning
		inspection.Running = &tool.SubagentRunningState{
			Step:            run.step,
			MaxSteps:        run.maxSteps,
			StartedAt:       run.startedAt,
			Activity:        run.activity,
			Latest:          run.latest,
			InFlight:        cloneInFlight(run.inFlight),
			Trace:           cloneTrace(run.trace),
			PendingMessages: countPendingUserMailbox(child),
		}
		return inspection, nil
	}
	inspection.Status = tool.SubagentIdle
	idle := &tool.SubagentIdleState{
		LastActivity: meta.UpdatedAt,
		Trace:        reconstructTraceFromRecords(child.records),
	}
	_, results := analyzeRuns(child.records)
	if len(results) > 0 {
		last := results[len(results)-1]
		idle.LastStatus = last.Status
		idle.OutputBytes = len(last.Content)
		idle.Last = textutil.TrimTailUTF8(last.Content, idleLastMaxBytes)
		if last.Status.IsError() {
			idle.LastError = boundLastError(last.Content)
		}
	}
	if idle.LastActivity.IsZero() && len(child.records) > 0 {
		idle.LastActivity = child.records[len(child.records)-1].TS
	}
	inspection.Idle = idle
	return inspection, nil
}
