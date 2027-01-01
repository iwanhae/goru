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
		Name:        "task_inspect",
		Description: "Show read-only details for one direct child subagent by task_id: identity, status, current step, in-flight tool, and recent tool trace when running, or last activity, last status, output size, recent trace, and error when idle. Use it to observe what a long-running child is doing; it is not a wait mechanism, because result content is delivered to the parent separately when the child run finishes. Use task_list to find task IDs.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Task ID returned by task_create or shown by task_list.",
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
	lines := formatSubagentInspectionLines(inspection)
	return Result{Output: strings.Join(lines, "\n")}
}

func formatSubagentInspectionLines(inspection SubagentInspection) []string {
	lines := []string{
		"id: " + inspection.ID,
		"agent: " + inspection.Agent,
		"title: " + inspection.Title,
		"status: " + string(inspection.Status),
	}
	lines = formatSubagentContextLines(lines, inspection)
	switch inspection.Status {
	case SubagentRunning:
		running := inspection.Running
		step := fmt.Sprintf("%d", running.Step)
		if running.MaxSteps > 0 {
			step = fmt.Sprintf("%d/%d", running.Step, running.MaxSteps)
		}
		lines = append(lines,
			"step: "+step,
			"elapsed: "+formatElapsedDuration(running.StartedAt),
			"activity: "+running.Activity,
			"latest: "+running.Latest,
			fmt.Sprintf("pending_messages: %d", running.PendingMessages),
		)
		if running.InFlight != nil {
			lines = append(lines, "in_flight: "+formatInFlightTool(running.InFlight))
		}
		lines = append(lines, formatTraceLines(running.Trace)...)
	case SubagentIdle:
		idle := inspection.Idle
		if !idle.LastActivity.IsZero() {
			lines = append(lines, "last_activity: "+idle.LastActivity.UTC().Format(time.RFC3339))
		}
		if idle.LastStatus != "" {
			lines = append(lines, "last_status: "+string(idle.LastStatus))
		}
		if idle.OutputBytes > 0 {
			lines = append(lines, fmt.Sprintf("output_bytes: %d", idle.OutputBytes))
		}
		if idle.LastError != "" {
			lines = append(lines, "last_error: "+idle.LastError)
		}
		lines = append(lines, formatTraceLines(idle.Trace)...)
	}
	return lines
}

func formatSubagentContextLines(lines []string, inspection SubagentInspection) []string {
	if inspection.Workdir != "" {
		lines = append(lines, "workdir: "+inspection.Workdir)
	}
	if inspection.Shell != "" {
		lines = append(lines, "shell: "+inspection.Shell)
	}
	if inspection.Model != "" {
		lines = append(lines, "model: "+inspection.Model)
	}
	if inspection.MaxDepth > 0 {
		lines = append(lines, fmt.Sprintf("depth: %d/%d", inspection.Depth, inspection.MaxDepth))
	}
	return lines
}

func formatElapsedDuration(since time.Time) string {
	if since.IsZero() {
		return "0s"
	}
	d := time.Since(since)
	if d <= 0 {
		return "0s"
	}
	return d.Round(time.Second).String()
}

func formatInFlightTool(inFlight *SubagentToolInFlight) string {
	elapsed := formatElapsedDuration(inFlight.StartedAt)
	if inFlight.Arguments != "" {
		return fmt.Sprintf("%s %s (elapsed %s)", inFlight.Tool, inFlight.Arguments, elapsed)
	}
	return fmt.Sprintf("%s (elapsed %s)", inFlight.Tool, elapsed)
}

func formatTraceLines(trace []SubagentTraceEntry) []string {
	if len(trace) == 0 {
		return nil
	}
	lines := make([]string, 0, len(trace)+1)
	lines = append(lines, "recent_trace:")
	for _, entry := range trace {
		var b strings.Builder
		fmt.Fprintf(&b, "  - step %d: %s", entry.Step, entry.Tool)
		if entry.Arguments != "" {
			b.WriteByte(' ')
			b.WriteString(entry.Arguments)
		}
		outcome := entry.Outcome
		if outcome == "" {
			outcome = "ok"
		}
		fmt.Fprintf(&b, " -> %s (%dms)", outcome, entry.DurationMs)
		if entry.Snippet != "" {
			b.WriteString(": ")
			b.WriteString(entry.Snippet)
		}
		lines = append(lines, b.String())
	}
	return lines
}

func validSubagentInspection(inspection SubagentInspection) bool {
	states := 0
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
	case SubagentRunning:
		return inspection.Running != nil
	case SubagentIdle:
		return inspection.Idle != nil
	default:
		return false
	}
}
