package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"goru/internal/llm"
)

const (
	defaultInspectOutputLimit = 16384
	maxInspectOutputLimit     = 65536
)

type inspectTool struct{}

func NewInspectTool() Tool {
	return &inspectTool{}
}

func (t *inspectTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_inspect",
		Description: "Show details for one subagent by task_id: identity, status, queue position when queued, current step, in-flight tool, and recent tool trace when running, or last activity, trace, and error when idle. Set include_output=true (or output_offset/output_limit) to retrieve the subagent's full final response with byte-range pagination. Setting include_output=true shows and consumes a finished subagent's final result when the returned slice contains bytes so it is not delivered again later; further pages remain readable, and metadata-only inspection does not consume the result. Use task_list to find task IDs and task_wait to wait for completion.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Task ID returned by task_create or shown by task_list.",
				},
				"include_output": map[string]any{
					"type":        "boolean",
					"description": "Include the subagent's final response text (default: false). Automatically enabled when output_offset or output_limit is set.",
				},
				"output_offset": map[string]any{
					"type":        "integer",
					"description": "Byte offset into the subagent's final response (default: 0, minimum: 0).",
				},
				"output_limit": map[string]any{
					"type":        "integer",
					"description": fmt.Sprintf("Maximum bytes of the final response to return (default: %d, maximum: %d).", defaultInspectOutputLimit, maxInspectOutputLimit),
				},
			},
			"required": []string{"task_id"},
		},
	}
}

type inspectArgs struct {
	TaskID        string `json:"task_id"`
	IncludeOutput bool   `json:"include_output"`
	OutputOffset  *int   `json:"output_offset"`
	OutputLimit   *int   `json:"output_limit"`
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
	opts := InspectSubagentOptions{
		IncludeOutput: args.IncludeOutput || args.OutputOffset != nil || args.OutputLimit != nil,
	}
	if args.OutputOffset != nil {
		if *args.OutputOffset < 0 {
			return Result{Output: "output_offset must be >= 0", IsError: true}
		}
		opts.OutputOffset = *args.OutputOffset
	}
	if args.OutputLimit != nil {
		if *args.OutputLimit <= 0 {
			return Result{Output: "output_limit must be > 0", IsError: true}
		}
		if *args.OutputLimit > maxInspectOutputLimit {
			return Result{Output: fmt.Sprintf("output_limit must be <= %d", maxInspectOutputLimit), IsError: true}
		}
		opts.OutputLimit = *args.OutputLimit
	} else if opts.IncludeOutput {
		opts.OutputLimit = defaultInspectOutputLimit
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	inspection, err := svc.InspectSubagent(ctx, caller, taskID, opts)
	if err != nil {
		return subagentToolError(taskID, err)
	}
	if !validSubagentInspection(inspection) {
		return Result{Output: "invalid subagent inspection state", IsError: true}
	}
	lines := formatSubagentInspectionLines(inspection)
	if inspection.Output != nil {
		lines = append(lines, formatSubagentOutputLines(inspection.ID, inspection.Output)...)
	}
	return Result{Output: strings.Join(lines, "\n"), Consumed: inspection.Consumed}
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
	case SubagentQueued:
		queued := inspection.Queued
		lines = append(lines,
			fmt.Sprintf("queue_position: %d", queued.Position),
			fmt.Sprintf("ahead: %d", queued.Ahead),
			fmt.Sprintf("running: %d", queued.Running),
			fmt.Sprintf("concurrency: %d", queued.Concurrency),
			fmt.Sprintf("queued: %d", queued.Queued),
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
		if idle.Last != "" {
			lines = append(lines, "last: "+idle.Last)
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

func formatSubagentOutputLines(taskID string, out *SubagentOutputSlice) []string {
	lines := []string{
		fmt.Sprintf("output_bytes: %d", out.TotalBytes),
		fmt.Sprintf("output_offset: %d", out.Offset),
		fmt.Sprintf("output_returned: %d", out.Returned),
		fmt.Sprintf("output_more: %t", out.HasMore),
	}
	if out.TotalBytes == 0 {
		lines = append(lines, "output: (no output)")
		return lines
	}
	lines = append(lines, "output:", out.Content)
	if out.HasMore {
		nextOffset := out.Offset + out.Returned
		lines = append(lines, fmt.Sprintf("[Output truncated; showing bytes %d..%d of %d. Call task_inspect with task_id=%q, include_output=true, output_offset=%d to read more.]",
			out.Offset, nextOffset, out.TotalBytes, taskID, nextOffset))
	}
	return lines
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
