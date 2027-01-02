package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"goru/apps/coding/config"
	"goru/core/llm"
	"goru/core/session"
	"goru/core/tool"
)

const resultDeliveryNote = "When the subagent finishes, its result is delivered to you automatically as a system note."

func Tools(mgr *Manager, cfgMgr *config.ConfigManager) []tool.Tool {
	return []tool.Tool{
		&createTool{mgr: mgr, cfgMgr: cfgMgr},
		&sendTool{mgr: mgr},
		&stopTool{mgr: mgr},
		&listTool{mgr: mgr},
		&inspectTool{mgr: mgr},
	}
}

func callerFromCtx(ctx context.Context) (Caller, *tool.Result) {
	c, ok := CallerFromContext(ctx)
	if !ok {
		return Caller{}, &tool.Result{Output: "subagent tools are not available in this context", IsError: true}
	}
	return c, nil
}

type createTool struct {
	mgr    *Manager
	cfgMgr *config.ConfigManager
}

func (t *createTool) Spec() llm.ToolSpec {
	cfg := t.cfgMgr.Current()
	var subagentTypes strings.Builder
	subagentTypes.WriteString("Subagent type (default: general). Available agents:")
	for _, agent := range config.EffectiveSubagents(cfg) {
		fmt.Fprintf(&subagentTypes, "\n%s: %s", agent.Name, agent.Description)
	}
	return llm.ToolSpec{
		Name: "task_create",
		Description: fmt.Sprintf(
			"Start a background subagent task; it runs immediately and this call returns a task_id without waiting for it to finish. %s Use task_inspect to observe progress, task_send to deliver follow-up messages, and task_list to list tasks. The subagent has fresh context and no caller conversation history, so include all needed context in prompt. Subagent nesting is bounded by agent.subagents.max_depth (currently %d).",
			resultDeliveryNote,
			cfg.Agent.Subagents.MaxDepth,
		),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"description":   map[string]any{"type": "string", "description": "Short task description used as the task title."},
				"prompt":        map[string]any{"type": "string", "description": "Full instructions and all context the subagent needs (required)."},
				"subagent_type": map[string]any{"type": "string", "description": subagentTypes.String()},
				"workdir":       map[string]any{"type": "string", "description": "Optional working directory for the task. Defaults to the caller's workdir."},
				"shell":         map[string]any{"type": "string", "description": "Optional shell choice (for example auto, bash, or sh). Defaults to the caller's shell."},
				"model":         map[string]any{"type": "string", "description": "Optional model alias or provider/model reference. Defaults to the role or caller model."},
			},
			"required": []string{"description", "prompt"},
		},
	}
}

func (t *createTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args struct {
		Description  string  `json:"description"`
		Prompt       string  `json:"prompt"`
		SubagentType string  `json:"subagent_type"`
		Workdir      *string `json:"workdir"`
		Shell        *string `json:"shell"`
		Model        *string `json:"model"`
	}
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	desc := strings.TrimSpace(args.Description)
	if desc == "" {
		return tool.Result{Output: "description is required", IsError: true}
	}
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return tool.Result{Output: "prompt is required", IsError: true}
	}
	opt := func(name string, v *string) (string, *tool.Result) {
		if v == nil {
			return "", nil
		}
		s := strings.TrimSpace(*v)
		if s == "" {
			return "", &tool.Result{Output: name + " must not be empty", IsError: true}
		}
		return s, nil
	}
	workdir, res := opt("workdir", args.Workdir)
	if res != nil {
		return *res
	}
	shellVal, res := opt("shell", args.Shell)
	if res != nil {
		return *res
	}
	modelVal, res := opt("model", args.Model)
	if res != nil {
		return *res
	}
	caller, res := callerFromCtx(ctx)
	if res != nil {
		return *res
	}
	created, err := t.mgr.Create(ctx, caller, CreateRequest{
		Description:  desc,
		Prompt:       prompt,
		SubagentType: strings.TrimSpace(args.SubagentType),
		Workdir:      workdir,
		Shell:        shellVal,
		Model:        modelVal,
	})
	if err != nil {
		return tool.Result{Output: err.Error(), IsError: true}
	}
	return tool.Result{Output: strings.Join([]string{
		"task_id: " + created.ID,
		"workdir: " + created.Workdir,
		"shell: " + created.Shell,
		"model: " + created.Model,
		fmt.Sprintf("depth: %d/%d", created.Depth, created.MaxDepth),
	}, "\n")}
}

type sendTool struct{ mgr *Manager }

func (t *sendTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_send",
		Description: "Send a follow-up message to an existing subagent task by task_id. " + resultDeliveryNote,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Task ID returned by task_create or task_list."},
				"message": map[string]any{"type": "string", "description": "Message to deliver to the task."},
			},
			"required": []string{"task_id", "message"},
		},
	}
}

func (t *sendTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args struct {
		TaskID  string `json:"task_id"`
		Message string `json:"message"`
	}
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return tool.Result{Output: "task_id is required", IsError: true}
	}
	if strings.TrimSpace(args.Message) == "" {
		return tool.Result{Output: "message is required", IsError: true}
	}
	caller, res := callerFromCtx(ctx)
	if res != nil {
		return *res
	}
	if err := t.mgr.Send(ctx, caller, taskID, args.Message); err != nil {
		return tool.Result{Output: err.Error(), IsError: true}
	}
	return tool.Result{Output: fmt.Sprintf("message sent to subagent %s", taskID)}
}

type stopTool struct{ mgr *Manager }

func (t *stopTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_stop",
		Description: "Stop a running subagent task by task_id.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Task ID returned by task_create or task_list."},
			},
			"required": []string{"task_id"},
		},
	}
}

func (t *stopTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args struct {
		TaskID string `json:"task_id"`
	}
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return tool.Result{Output: "task_id is required", IsError: true}
	}
	caller, res := callerFromCtx(ctx)
	if res != nil {
		return *res
	}
	stopped, err := t.mgr.Stop(ctx, caller, taskID)
	if err != nil {
		return tool.Result{Output: err.Error(), IsError: true}
	}
	if stopped {
		return tool.Result{Output: fmt.Sprintf("stopped subagent %s", taskID)}
	}
	return tool.Result{Output: fmt.Sprintf("subagent %s is idle", taskID)}
}

type listTool struct{ mgr *Manager }

func (t *listTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_list",
		Description: "List your background subagent tasks with task ID, status (running or idle), agent type, and title. " + resultDeliveryNote,
		Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

func (t *listTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args struct{}
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	caller, res := callerFromCtx(ctx)
	if res != nil {
		return *res
	}
	list := t.mgr.List(ctx, caller)
	if len(list) == 0 {
		return tool.Result{Output: "No subagents"}
	}
	lines := make([]string, 0, len(list))
	for _, entry := range list {
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s", entry.ID, entry.Status, entry.Agent, entry.Title))
	}
	return tool.Result{Output: strings.Join(lines, "\n")}
}

type inspectTool struct{ mgr *Manager }

func (t *inspectTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "task_inspect",
		Description: "Show read-only progress and trace details for a background subagent task by task_id.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task_id": map[string]any{"type": "string", "description": "Task ID returned by task_create or task_list."},
			},
			"required": []string{"task_id"},
		},
	}
}

func (t *inspectTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args struct {
		TaskID string `json:"task_id"`
	}
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return tool.Result{Output: "task_id is required", IsError: true}
	}
	caller, res := callerFromCtx(ctx)
	if res != nil {
		return *res
	}
	insp, err := t.mgr.Inspect(ctx, caller, taskID)
	if err != nil {
		return tool.Result{Output: err.Error(), IsError: true}
	}
	lines := []string{
		"id: " + insp.ID,
		"agent: " + insp.Agent,
		"title: " + insp.Title,
		"status: " + insp.Status,
	}
	if insp.Workdir != "" {
		lines = append(lines, "workdir: "+insp.Workdir)
	}
	if insp.Shell != "" {
		lines = append(lines, "shell: "+insp.Shell)
	}
	if insp.Model != "" {
		lines = append(lines, "model: "+insp.Model)
	}
	if insp.MaxDepth > 0 {
		lines = append(lines, fmt.Sprintf("depth: %d/%d", insp.Depth, insp.MaxDepth))
	}
	if insp.Status == session.StatusRunning {
		step := fmt.Sprintf("%d", insp.Step)
		if insp.MaxSteps > 0 {
			step = fmt.Sprintf("%d/%d", insp.Step, insp.MaxSteps)
		}
		elapsed := "0s"
		if !insp.StartedAt.IsZero() {
			if d := time.Since(insp.StartedAt); d > 0 {
				elapsed = d.Round(time.Second).String()
			}
		}
		lines = append(lines,
			"step: "+step,
			"elapsed: "+elapsed,
			"activity: "+insp.Activity,
			fmt.Sprintf("pending_messages: %d", insp.PendingMessages),
		)
		if insp.InFlight != nil {
			lines = append(lines, fmt.Sprintf("in_flight: %s %s", insp.InFlight.Tool, insp.InFlight.Arguments))
		}
	} else {
		if !insp.LastActivity.IsZero() {
			lines = append(lines, "last_activity: "+insp.LastActivity.UTC().Format(time.RFC3339))
		}
		if insp.LastStatus != "" {
			lines = append(lines, "last_status: "+insp.LastStatus)
		}
		if insp.OutputBytes > 0 {
			lines = append(lines, fmt.Sprintf("output_bytes: %d", insp.OutputBytes))
		}
		if insp.LastError != "" {
			lines = append(lines, "last_error: "+insp.LastError)
		}
	}
	if len(insp.Trace) > 0 {
		lines = append(lines, "recent_trace:")
		for _, entry := range insp.Trace {
			line := fmt.Sprintf("  - step %d: %s", entry.Step, entry.Tool)
			if entry.Arguments != "" {
				line += " " + entry.Arguments
			}
			line += fmt.Sprintf(" -> %s (%dms)", entry.Outcome, entry.DurationMs)
			if entry.Snippet != "" {
				line += ": " + entry.Snippet
			}
			lines = append(lines, line)
		}
	}
	return tool.Result{Output: strings.Join(lines, "\n")}
}
