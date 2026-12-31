package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"goru/internal/llm"
)

type taskTool struct {
	agents func() []SubagentAgent
}

func NewTaskTool(agents func() []SubagentAgent) (Tool, error) {
	if agents == nil {
		return nil, fmt.Errorf("task tool: agents catalog function is required")
	}
	return &taskTool{agents: agents}, nil
}

func (t *taskTool) Spec() llm.ToolSpec {
	var subagentTypes strings.Builder
	subagentTypes.WriteString("Subagent type for the child (default: general). Available agents:")
	for _, agent := range t.agents() {
		fmt.Fprintf(&subagentTypes, "\n%s: %s", agent.Name, agent.Description)
	}
	return llm.ToolSpec{
		Name:        "task_create",
		Description: "Start a direct child subagent in the background. Returns a task_id immediately; use task_wait to wait for results, task_inspect for progress or full output, and task_list to list subagents. The child has fresh context and no parent conversation history, so include all needed context in prompt. The description is used as the child session title.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"description": map[string]any{
					"type":        "string",
					"description": "Short task description used as the child session title.",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "Full instructions and all context the child needs; the child has no parent conversation history (required).",
				},
				"subagent_type": map[string]any{
					"type":        "string",
					"description": subagentTypes.String(),
				},
			},
			"required": []string{"description", "prompt"},
		},
	}
}

type taskArgs struct {
	Description  string `json:"description"`
	Prompt       string `json:"prompt"`
	SubagentType string `json:"subagent_type"`
}

func (t *taskTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args taskArgs
	if res := decodeArgs(raw, &args); res != nil {
		return *res
	}
	description := strings.TrimSpace(args.Description)
	if description == "" {
		return Result{Output: "description is required", IsError: true}
	}
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return Result{Output: "prompt is required", IsError: true}
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	taskID, err := svc.ScheduleSubagent(ctx, caller, ScheduleSubagentRequest{
		Description:  description,
		Prompt:       prompt,
		SubagentType: strings.TrimSpace(args.SubagentType),
	})
	if err != nil {
		return Result{Output: err.Error(), IsError: true}
	}
	return Result{Output: fmt.Sprintf("scheduled subagent %s", taskID)}
}
