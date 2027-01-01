package runtime

import (
	"context"

	"goru/internal/record"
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

type childSnapshot struct {
	Inspection tool.SubagentInspection
	Status     record.SubagentResultStatus
	ErrText    string
	Results    []childResult
	Settled    bool
}

func (r *Runtime) snapshotChildLocked(child *session, maxDepth, concurrency int, metadataOnly bool) childSnapshot {
	meta := child.meta
	snap := childSnapshot{
		Settled: r.childQuiescentLocked(child),
		Inspection: tool.SubagentInspection{
			ID:       meta.ID,
			Agent:    meta.Agent,
			Title:    meta.Title,
			Workdir:  meta.Workdir,
			Shell:    normalizeSessionShell(meta.Shell),
			Model:    meta.Model,
			Depth:    meta.Depth,
			MaxDepth: maxDepth,
		},
	}
	last := lastTerminalTurn(child)
	if last != nil {
		if status, ok := turnResultStatus(last.rec.State); ok {
			snap.Status = status
		}
		if !metadataOnly && (last.rec.State == store.TurnFailed || last.rec.State == store.TurnInterrupted) {
			snap.ErrText = boundLastError(last.rec.Error)
		}
	}
	if child.active != nil {
		t := child.active
		snap.Inspection.Status = tool.SubagentRunning
		snap.Inspection.Running = &tool.SubagentRunningState{
			Step:            t.step,
			MaxSteps:        t.maxSteps,
			StartedAt:       t.rec.StartedAt,
			Activity:        t.activity,
			Latest:          t.latest,
			InFlight:        cloneInFlight(t.inFlight),
			Trace:           cloneTrace(t.trace),
			PendingMessages: countQueuedTurns(child),
		}
		return snap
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
		snap.Inspection.Status = tool.SubagentQueued
		snap.Inspection.Queued = &tool.SubagentQueuedState{
			Position:    position,
			Ahead:       ahead,
			Running:     r.childActive,
			Concurrency: concurrency,
			Queued:      r.queuedChildCountLocked(),
			Since:       queued.rec.QueuedAt,
		}
		return snap
	}
	idle := &tool.SubagentIdleState{}
	if last != nil {
		idle.LastActivity = last.rec.EndedAt
		idle.LastStatus = snap.Status
		if metadataOnly {
			if outputBytes, ok := r.latestResultOutputBytesLocked(child); ok {
				idle.OutputBytes = outputBytes
			}
		} else {
			idle.LastError = snap.ErrText
			snap.Results = r.settledChildResultsLocked(child)
			if len(snap.Results) > 0 {
				res := snap.Results[len(snap.Results)-1]
				idle.OutputBytes = res.OutputBytes
				idle.Last = textutil.TrimTailUTF8(res.RawContent, idleLastMaxBytes)
			}
		}
	}
	if idle.LastActivity.IsZero() {
		idle.LastActivity = meta.UpdatedAt
	}
	idle.Trace = reconstructTraceFromEntries(child.entries)
	snap.Inspection.Status = tool.SubagentIdle
	snap.Inspection.Idle = idle
	return snap
}

func (r *Runtime) InspectSubagent(ctx context.Context, callerSessionID, taskID string, opts tool.InspectSubagentOptions) (tool.SubagentInspection, error) {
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
	snap := r.snapshotChildLocked(child, cfg.Agent.Subagents.MaxDepth, cfg.Agent.Subagents.Concurrency, false)
	inspection := snap.Inspection
	if opts.IncludeOutput && snap.Settled {
		results := snap.Results
		raw := ""
		if len(results) > 0 {
			raw = results[len(results)-1].RawContent
		}
		inspection.Output = sliceOutputUTF8(raw, opts.OutputOffset, opts.OutputLimit)
		if len(results) > 0 && inspection.Output != nil && inspection.Output.Returned > 0 {
			inspection.Consumed = resultConsumptionRefs(results)
		}
	}
	return inspection, nil
}
