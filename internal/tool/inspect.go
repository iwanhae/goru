package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"goru/internal/llm"
)

type inspectTool struct{}

func NewInspectTool() Tool {
	return &inspectTool{}
}

func (t *inspectTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "inspect",
		Description: "Show details for one subagent by task_id: identity, status, queue position when queued, current step and latest activity when running, or last activity and error when idle. Use list to find task IDs.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Task ID returned by task or shown by list.",
				},
			},
			"required": []string{"task_id"},
		},
	}
}

type inspectArgs struct {
	TaskID string `json:"task_id"`
}

func (t *inspectTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args inspectArgs
	if res := decodeArgs(raw, &args); res != nil {
		return *res
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return Result{Output: "task_id is required", IsError: true}
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	inspection, err := svc.InspectSubagent(ctx, caller, taskID)
	if err != nil {
		return subagentToolError(taskID, err)
	}
	if !validSubagentInspection(inspection) {
		return Result{Output: "invalid subagent inspection state", IsError: true}
	}
	lines := []string{
		"id: " + inspection.ID,
		"agent: " + inspection.Agent,
		"title: " + inspection.Title,
		"status: " + string(inspection.Status),
	}
	switch inspection.Status {
	case SubagentQueued:
		queued := inspection.Queued
		lines = append(lines,
			fmt.Sprintf("queue_position: %d", queued.Position),
			fmt.Sprintf("ahead: %d", queued.Ahead),
			fmt.Sprintf("running: %d", queued.Running),
			fmt.Sprintf("concurrency: %d", queued.Concurrency),
		)
		if !queued.Since.IsZero() {
			lines = append(lines, "queued_since: "+queued.Since.UTC().Format(time.RFC3339))
		}
	case SubagentRunning:
		running := inspection.Running
		step := fmt.Sprintf("%d", running.Step)
		if running.MaxSteps > 0 {
			step = fmt.Sprintf("%d/%d", running.Step, running.MaxSteps)
		}
		elapsed := "0s"
		if !running.StartedAt.IsZero() && time.Since(running.StartedAt) > 0 {
			elapsed = time.Since(running.StartedAt).Round(time.Second).String()
		}
		lines = append(lines,
			"step: "+step,
			"elapsed: "+elapsed,
			"activity: "+running.Activity,
			"latest: "+running.Latest,
			fmt.Sprintf("pending_messages: %d", running.PendingMessages),
		)
	case SubagentIdle:
		idle := inspection.Idle
		if !idle.LastActivity.IsZero() {
			lines = append(lines, "last_activity: "+idle.LastActivity.UTC().Format(time.RFC3339))
		}
		if idle.LastStatus != "" {
			lines = append(lines, "last_status: "+idle.LastStatus)
		}
		lines = append(lines, "last: "+idle.Last)
		if idle.LastError != "" {
			lines = append(lines, "last_error: "+idle.LastError)
		}
	}
	return Result{Output: strings.Join(lines, "\n")}
}

func validSubagentInspection(inspection SubagentInspection) bool {
	states := 0
	if inspection.Queued != nil {
		states++
	}
	if inspection.Running != nil {
		states++
	}
	if inspection.Idle != nil {
		states++
	}
	if states != 1 {
		return false
	}
	switch inspection.Status {
	case SubagentQueued:
		return inspection.Queued != nil
	case SubagentRunning:
		return inspection.Running != nil
	case SubagentIdle:
		return inspection.Idle != nil
	default:
		return false
	}
}
