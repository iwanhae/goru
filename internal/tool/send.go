package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"goru/internal/llm"
)

type sendTool struct{}

func NewSendTool() Tool {
	return &sendTool{}
}

func (t *sendTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_send",
		Description: "Queue a message for an existing subagent by task_id. Use task_list to see task IDs and task_inspect to check activity.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "Task ID returned by task_create or shown by task_list.",
				},
				"message": map[string]any{
					"type":        "string",
					"description": "Message to queue for the subagent.",
				},
			},
			"required": []string{"task_id", "message"},
		},
	}
}

type sendArgs struct {
	TaskID  string `json:"task_id"`
	Message string `json:"message"`
}

func (t *sendTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args sendArgs
	if res := decodeArgs(raw, &args); res != nil {
		return *res
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return Result{Output: "task_id is required", IsError: true}
	}
	if strings.TrimSpace(args.Message) == "" {
		return Result{Output: "message is required", IsError: true}
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	if err := svc.SendSubagentMessage(ctx, caller, taskID, args.Message); err != nil {
		return subagentToolError(taskID, err)
	}
	return Result{Output: fmt.Sprintf("queued message for subagent %s", taskID)}
}
