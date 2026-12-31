package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"goru/internal/llm"
)

type taskTool struct {
	agents   func() []SubagentAgent
	maxDepth func() int
}

func NewTaskTool(agents func() []SubagentAgent, maxDepth func() int) (Tool, error) {
	if agents == nil {
		return nil, fmt.Errorf("task tool: agents catalog function is required")
	}
	if maxDepth == nil {
		return nil, fmt.Errorf("task tool: max depth function is required")
	}
	return &taskTool{agents: agents, maxDepth: maxDepth}, nil
}

func (t *taskTool) Spec() llm.ToolSpec {
	var subagentTypes strings.Builder
	subagentTypes.WriteString("Subagent type for the child (default: general). Available agents:")
	for _, agent := range t.agents() {
		fmt.Fprintf(&subagentTypes, "\n%s: %s", agent.Name, agent.Description)
	}
	return llm.ToolSpec{
		Name: "task_create",
		Description: fmt.Sprintf(
			"Start a direct child subagent in the background. Returns a task_id immediately; use task_wait to wait for results, task_inspect for progress or full output, and task_list to list subagents. The child has fresh context and no parent conversation history, so include all needed context in prompt. The description is used as the child session title. Subagent nesting is bounded by agent.subagents.max_depth (currently %d); sessions at the maximum depth cannot create subagents.",
			t.maxDepth(),
		),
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
				"workdir": map[string]any{
					"type":        "string",
					"description": "Optional working directory for the child, relative to the caller's workdir or absolute. Must be an existing directory. Defaults to the caller's workdir.",
				},
				"shell": map[string]any{
					"type":        "string",
					"description": "Optional shell choice for the child (for example auto, bash, or sh). Must be available. Defaults to the caller's shell.",
				},
				"model": map[string]any{
					"type":        "string",
					"description": "Optional model alias or provider/model reference for the child. Must resolve. Defaults to the subagent type's configured model, then the caller's model.",
				},
			},
			"required": []string{"description", "prompt"},
		},
	}
}

type taskArgs struct {
	Description  string  `json:"description"`
	Prompt       string  `json:"prompt"`
	SubagentType string  `json:"subagent_type"`
	Workdir      *string `json:"workdir"`
	Shell        *string `json:"shell"`
	Model        *string `json:"model"`
}

func optionalTaskArg(name string, raw *string) (string, *Result) {
	if raw == nil {
		return "", nil
	}
	value := strings.TrimSpace(*raw)
	if value == "" {
		return "", &Result{Output: name + " must not be empty", IsError: true}
	}
	return value, nil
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
	workdir, res := optionalTaskArg("workdir", args.Workdir)
	if res != nil {
		return *res
	}
	shell, res := optionalTaskArg("shell", args.Shell)
	if res != nil {
		return *res
	}
	model, res := optionalTaskArg("model", args.Model)
	if res != nil {
		return *res
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	scheduled, err := svc.ScheduleSubagent(ctx, caller, ScheduleSubagentRequest{
		Description:  description,
		Prompt:       prompt,
		SubagentType: strings.TrimSpace(args.SubagentType),
		Workdir:      workdir,
		Shell:        shell,
		Model:        model,
	})
	if err != nil {
		return Result{Output: err.Error(), IsError: true}
	}
	return Result{Output: formatScheduledSubagent(scheduled)}
}

func formatScheduledSubagent(res ScheduleSubagentResult) string {
	lines := []string{
		"task_id: " + res.ID,
		"status: " + string(res.Status),
	}
	if res.Status == SubagentQueued {
		lines = append(lines,
			fmt.Sprintf("queue_position: %d", res.QueuePosition),
			fmt.Sprintf("ahead: %d", res.Ahead),
		)
	}
	lines = append(lines,
		fmt.Sprintf("active: %d/%d", res.Active, res.Concurrency),
		fmt.Sprintf("queued: %d", res.Queued),
		"workdir: "+res.Workdir,
		"shell: "+res.Shell,
		"model: "+res.Model,
		fmt.Sprintf("depth: %d/%d", res.Depth, res.MaxDepth),
	)
	return strings.Join(lines, "\n")
}
