package runtime

import (
	"context"
	"fmt"
	"time"

	"goru/internal/store"
	"goru/internal/tool"
)

const waitOutputMaxBytes = 16384

func (r *Runtime) WaitSubagents(ctx context.Context, callerSessionID string, req tool.WaitSubagentsRequest) (tool.WaitSubagentsResult, error) {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return tool.WaitSubagentsResult{}, subagentsUnavailableError()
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
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return tool.WaitSubagentsResult{}, subagentsUnavailableError()
		}
		if _, _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
			r.mu.Unlock()
			return tool.WaitSubagentsResult{}, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerSessionID)
		}
		cfg, _ := r.config.CurrentWithGeneration()
		concurrency := cfg.Agent.Subagents.Concurrency
		maxDepth := cfg.Agent.Subagents.MaxDepth
		items := make([]tool.SubagentWaitItem, len(req.TaskIDs))
		settledCount := 0
		for i, taskID := range req.TaskIDs {
			child, _, err := r.requireChildSessionLocked(callerSessionID, taskID)
			if err != nil {
				r.mu.Unlock()
				return tool.WaitSubagentsResult{}, err
			}
			inspection := r.inspectChildLocked(child, maxDepth, concurrency)
			settled := r.childQuiescentLocked(child)
			var output *tool.SubagentOutputSlice
			if settled {
				settledCount++
				if last := lastTerminalTurn(child); last != nil {
					if res, ok := r.resultForTurnLocked(child, last); ok {
						output = sliceOutputUTF8(res.RawContent, 0, waitOutputMaxBytes)
						inspection.Consumed = []tool.ResultRef{{ChildID: child.meta.ID, TurnID: last.rec.ID}}
					}
				}
			}
			status, errText := childIdleStatus(child)
			items[i] = tool.SubagentWaitItem{
				Inspection: inspection,
				Settled:    settled,
				Status:     status,
				Error:      errText,
				Output:     output,
			}
		}
		satisfied := mode == tool.WaitModeAny && settledCount > 0
		if mode == tool.WaitModeAll {
			satisfied = settledCount == len(req.TaskIDs)
		}
		if satisfied {
			r.mu.Unlock()
			return tool.WaitSubagentsResult{Mode: mode, TimedOut: false, Items: items}, nil
		}
		changed := r.changed
		r.mu.Unlock()
		select {
		case <-changed:
			continue
		case <-timer.C:
			return r.waitTimeout(callerSessionID, mode, req.TaskIDs)
		case <-ctx.Done():
			return tool.WaitSubagentsResult{}, ctx.Err()
		}
	}
}

func childIdleStatus(child *session) (string, string) {
	last := lastTerminalTurn(child)
	if last == nil {
		return "", ""
	}
	status := ""
	if st, ok := resultStatusForTurn(last.rec.State); ok {
		status = string(st)
	} else if last.rec.State == store.TurnCanceled {
		status = string(store.SubagentStatusCanceled)
	}
	errText := ""
	if last.rec.State == store.TurnFailed || last.rec.State == store.TurnInterrupted {
		errText = boundLastError(last.rec.Error)
	}
	return status, errText
}

func (r *Runtime) waitTimeout(callerSessionID string, mode tool.WaitSubagentMode, taskIDs []string) (tool.WaitSubagentsResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return tool.WaitSubagentsResult{}, subagentsUnavailableError()
	}
	if _, _, err := r.requireCallerSessionLocked(callerSessionID); err != nil {
		return tool.WaitSubagentsResult{}, fmt.Errorf("%w: caller session %q", tool.ErrSubagentNotFound, callerSessionID)
	}
	cfg, _ := r.config.CurrentWithGeneration()
	concurrency := cfg.Agent.Subagents.Concurrency
	maxDepth := cfg.Agent.Subagents.MaxDepth
	items := make([]tool.SubagentWaitItem, len(taskIDs))
	for i, taskID := range taskIDs {
		child, _, err := r.requireChildSessionLocked(callerSessionID, taskID)
		if err != nil {
			return tool.WaitSubagentsResult{}, err
		}
		inspection := r.inspectChildLocked(child, maxDepth, concurrency)
		settled := r.childQuiescentLocked(child)
		if settled && inspection.Idle != nil {
			inspection.Idle.Last = ""
			inspection.Idle.LastError = ""
		}
		status, errText := childIdleStatus(child)
		items[i] = tool.SubagentWaitItem{
			Inspection: inspection,
			Settled:    settled,
			Status:     status,
			Error:      errText,
		}
	}
	return tool.WaitSubagentsResult{Mode: mode, TimedOut: true, Items: items}, nil
}
