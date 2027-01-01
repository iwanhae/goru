package runtime

import (
	"context"

	"goru/internal/store"
	"goru/internal/textutil"
	"goru/internal/tool"
)

func lastTerminalTurn(sess *session) *turn {
	for i := len(sess.turns) - 1; i >= 0; i-- {
		if sess.turns[i].rec.State.Terminal() {
			return sess.turns[i]
		}
	}
	return nil
}

func (r *Runtime) inspectChildLocked(child *session, maxDepth, concurrency int) tool.SubagentInspection {
	meta := child.meta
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
	if child.active != nil {
		t := child.active
		inspection.Status = tool.SubagentRunning
		inspection.Running = &tool.SubagentRunningState{
			Step:            t.step,
			MaxSteps:        t.maxSteps,
			StartedAt:       t.rec.StartedAt,
			Activity:        t.activity,
			Latest:          t.latest,
			InFlight:        cloneInFlight(t.inFlight),
			Trace:           cloneTrace(t.trace),
			PendingMessages: countQueuedTurns(child),
		}
		return inspection
	}
	if queued := firstQueuedTurn(child); queued != nil {
		position, ahead := 0, 0
		for i, t := range r.runnableQueueLocked() {
			if t == queued {
				position = i + 1
				ahead = i
				break
			}
		}
		inspection.Status = tool.SubagentQueued
		inspection.Queued = &tool.SubagentQueuedState{
			Position:    position,
			Ahead:       ahead,
			Running:     r.childActive,
			Concurrency: concurrency,
			Queued:      r.queuedChildCountLocked(),
			Since:       queued.rec.QueuedAt,
		}
		return inspection
	}
	last := lastTerminalTurn(child)
	idle := &tool.SubagentIdleState{}
	if last != nil {
		idle.LastActivity = last.rec.EndedAt
		if status, ok := resultStatusForTurn(last.rec.State); ok {
			idle.LastStatus = string(status)
		} else if last.rec.State == store.TurnCanceled {
			idle.LastStatus = string(store.SubagentStatusCanceled)
		}
		if last.rec.State == store.TurnFailed || last.rec.State == store.TurnInterrupted {
			idle.LastError = boundLastError(last.rec.Error)
		}
		if res, ok := r.resultForTurnLocked(child, last); ok && last.rec.State == store.TurnCompleted {
			idle.OutputBytes = len(res.RawContent)
			idle.Last = textutil.TrimTailUTF8(res.RawContent, idleLastMaxBytes)
		}
	}
	if idle.LastActivity.IsZero() {
		idle.LastActivity = meta.UpdatedAt
	}
	idle.Trace = reconstructTraceFromEntries(child.entries)
	inspection.Status = tool.SubagentIdle
	inspection.Idle = idle
	return inspection
}

func (r *Runtime) InspectSubagent(ctx context.Context, callerSessionID, taskID string, opts tool.InspectSubagentOptions) (tool.SubagentInspection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return tool.SubagentInspection{}, subagentsUnavailableError()
	}
	if _, _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
		return tool.SubagentInspection{}, err
	}
	child, _, err := r.requireChildSessionLocked(callerSessionID, taskID)
	if err != nil {
		return tool.SubagentInspection{}, err
	}
	cfg, _ := r.config.CurrentWithGeneration()
	inspection := r.inspectChildLocked(child, cfg.Agent.Subagents.MaxDepth, cfg.Agent.Subagents.Concurrency)
	if opts.IncludeOutput && r.childQuiescentLocked(child) {
		raw := ""
		var last *turn
		if lastTurn := lastTerminalTurn(child); lastTurn != nil {
			if res, ok := r.resultForTurnLocked(child, lastTurn); ok {
				raw = res.RawContent
				last = lastTurn
			}
		}
		inspection.Output = sliceOutputUTF8(raw, opts.OutputOffset, opts.OutputLimit)
		if last != nil && inspection.Output != nil && inspection.Output.Returned > 0 {
			inspection.Consumed = []tool.ResultRef{{ChildID: child.meta.ID, TurnID: last.rec.ID}}
		}
	}
	return inspection, nil
}
