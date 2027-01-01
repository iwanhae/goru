package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"goru/internal/llm"
)

type stopTool struct{}

func NewStopTool() Tool {
	return &stopTool{}
}

func (t *stopTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_stop",
		Description: "Stop a running subagent by task_id. Stopping cancels the child and its subtree; the child still settles with a canceled result that is delivered to the parent. Stopping an idle subagent has no effect.",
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

type stopArgs struct {
	TaskID string `json:"task_id"`
}

func (t *stopTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args stopArgs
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
	stopped, err := svc.StopSubagent(ctx, caller, taskID)
	if err != nil {
		return subagentToolError(taskID, err)
	}
	if stopped {
		return Result{Output: fmt.Sprintf("stopped subagent %s", taskID)}
	}
	return Result{Output: fmt.Sprintf("subagent %s is idle", taskID)}
}
