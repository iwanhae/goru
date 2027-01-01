package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"goru/internal/llm"
)

const (
	defaultWaitTimeoutSeconds = 60
	minWaitTimeoutSeconds     = 1
	maxWaitTimeoutSeconds     = 600
)

type waitTool struct{}

func NewWaitTool() Tool {
	return &waitTool{}
}

func (t *waitTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_wait",
		Description: "Wait for one or more direct child subagents to settle without polling. Returns settled subagent results immediately when the wait condition is met, or a live progress snapshot with timed_out: true when timeout_seconds expires. A settled result returned when the wait condition is met is consumed so it is not delivered again later. A timeout snapshot is a metadata-only projection (status, byte counts, and trace only; no result content or error text) that does not consume final results; use task_inspect with include_output=true or wait again to consume them. Use task_inspect to paginate large outputs.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Non-empty list of direct child task IDs returned by task_create or shown by task_list.",
				},
				"mode": map[string]any{
					"type":        "string",
					"enum":        []string{"any", "all"},
					"description": `Wait condition: "any" returns as soon as at least one listed task settles; "all" waits until every listed task settles (default: "any").`,
				},
				"timeout_seconds": map[string]any{
					"type":        "integer",
					"description": fmt.Sprintf("Maximum seconds to wait before returning a live snapshot (default: %d, range: %d..%d).", defaultWaitTimeoutSeconds, minWaitTimeoutSeconds, maxWaitTimeoutSeconds),
				},
			},
			"required": []string{"task_ids"},
		},
	}
}

type waitArgs struct {
	TaskIDs        []string `json:"task_ids"`
	Mode           string   `json:"mode"`
	TimeoutSeconds *int     `json:"timeout_seconds"`
}

func (t *waitTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args waitArgs
	if res := decodeArgs(raw, &args); res != nil {
		return *res
	}
	if len(args.TaskIDs) == 0 {
		return Result{Output: "task_ids is required", IsError: true}
	}
	seen := make(map[string]struct{}, len(args.TaskIDs))
	taskIDs := make([]string, 0, len(args.TaskIDs))
	for _, rawID := range args.TaskIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return Result{Output: "task_ids must not contain empty values", IsError: true}
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		taskIDs = append(taskIDs, id)
	}
	mode := WaitModeAny
	if m := strings.TrimSpace(args.Mode); m != "" {
		switch WaitSubagentMode(m) {
		case WaitModeAny, WaitModeAll:
			mode = WaitSubagentMode(m)
		default:
			return Result{Output: fmt.Sprintf("invalid mode %q; allowed: any, all", m), IsError: true}
		}
	}
	timeoutSec := defaultWaitTimeoutSeconds
	if args.TimeoutSeconds != nil {
		timeoutSec = *args.TimeoutSeconds
		if timeoutSec < minWaitTimeoutSeconds || timeoutSec > maxWaitTimeoutSeconds {
			return Result{Output: fmt.Sprintf("timeout_seconds must be between %d and %d", minWaitTimeoutSeconds, maxWaitTimeoutSeconds), IsError: true}
		}
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	waitRes, err := svc.WaitSubagents(ctx, caller, WaitSubagentsRequest{
		TaskIDs: taskIDs,
		Mode:    mode,
		Timeout: time.Duration(timeoutSec) * time.Second,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return Result{Output: "[Wait cancelled]", IsError: true}
		}
		if errors.Is(err, ErrSubagentNotFound) {
			return Result{Output: fmt.Sprintf("%s; call task_list to see your subagents", err.Error()), IsError: true}
		}
		return Result{Output: err.Error(), IsError: true}
	}
	var consumed []ResultRef
	for _, item := range waitRes.Items {
		consumed = append(consumed, item.Inspection.Consumed...)
	}
	return Result{Output: formatWaitResult(waitRes, timeoutSec), Consumed: consumed}
}

func formatWaitResult(res WaitSubagentsResult, timeoutSec int) string {
	lines := []string{
		"mode: " + string(res.Mode),
		fmt.Sprintf("timed_out: %t", res.TimedOut),
	}
	if res.TimedOut {
		lines = append(lines, fmt.Sprintf("timeout_seconds: %d", timeoutSec))
	}
	for _, item := range res.Items {
		lines = append(lines, "")
		if res.TimedOut || !item.Settled {
			lines = append(lines, formatSubagentInspectionLines(item.Inspection)...)
			continue
		}
		lines = append(lines,
			"id: "+item.Inspection.ID,
			"agent: "+item.Inspection.Agent,
			"title: "+item.Inspection.Title,
			"status: "+string(item.Inspection.Status),
		)
		lines = formatSubagentContextLines(lines, item.Inspection)
		if item.Status != "" {
			lines = append(lines, "result_status: "+string(item.Status))
		}
		if item.Error != "" {
			lines = append(lines, "error: "+item.Error)
		}
		if item.Output != nil {
			lines = append(lines, formatSubagentOutputLines(item.Inspection.ID, item.Output)...)
		}
	}
	if res.TimedOut {
		lines = append(lines, fmt.Sprintf("[Wait timed out after %ds]", timeoutSec))
	}
	return strings.Join(lines, "\n")
}
