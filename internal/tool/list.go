package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"goru/internal/llm"
)

type listTool struct{}

func NewListTool() Tool {
	return &listTool{}
}

func (t *listTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_list",
		Description: "List your direct child subagents with task ID, status (running or idle), agent type, and title. Returns No subagents when there are none. Use task_inspect to see details for one task; status listing is not a wait mechanism. " + SubagentResultDelivery,
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}
}

func (t *listTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args struct{}
	if res := decodeArgs(raw, &args); res != nil {
		return *res
	}
	svc, caller, res := subagentToolService(ctx)
	if res != nil {
		return *res
	}
	list, err := svc.ListSubagents(ctx, caller)
	if err != nil {
		return subagentToolError("", err)
	}
	if len(list.Subagents) == 0 {
		return Result{Output: "No subagents"}
	}
	lines := make([]string, 0, len(list.Subagents))
	for _, subagent := range list.Subagents {
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s", subagent.ID, subagent.Status, subagent.Agent, subagent.Title))
	}
	return Result{Output: strings.Join(lines, "\n")}
}
