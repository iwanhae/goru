package tool

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func subagentToolService(ctx context.Context) (SubagentService, string, *Result) {
	svc := subagentServiceFromContext(ctx)
	caller := callerSessionIDFromContext(ctx)
	if svc == nil || strings.TrimSpace(caller) == "" {
		return nil, "", &Result{Output: "subagents are not available", IsError: true}
	}
	return svc, caller, nil
}

func subagentToolError(taskID string, err error) Result {
	if errors.Is(err, ErrSubagentNotFound) {
		return Result{
			Output:  fmt.Sprintf("unknown subagent %q; call task_list to see your subagents", taskID),
			IsError: true,
		}
	}
	return Result{Output: err.Error(), IsError: true}
}
