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
		Description: "List your subagents with task ID, status, agent type, and title. Returns No subagents when there are none. Use task_inspect to see details for one task.",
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
	lines := []string{
		fmt.Sprintf("active: %d/%d, queued: %d", list.Capacity.Active, list.Capacity.Concurrency, list.Capacity.Queued),
	}
	if len(list.Subagents) == 0 {
		lines = append(lines, "No subagents")
		return Result{Output: strings.Join(lines, "\n")}
	}
	for _, subagent := range list.Subagents {
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s", subagent.ID, subagent.Status, subagent.Agent, subagent.Title))
	}
	return Result{Output: strings.Join(lines, "\n")}
}
