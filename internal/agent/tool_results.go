package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"goru/internal/llm"
)

const (
	cancelledToolResult  = "[cancelled before it ran]"
	unrecordedToolResult = "[not run: the run ended before a result was recorded]"
)

func unansweredToolContent(err error) string {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return cancelledToolResult
	}
	return "[not run: " + err.Error() + "]"
}

func toolCallArguments(tc llm.ToolCall) string {
	if args := strings.TrimSpace(tc.Arguments); args != "" {
		return args
	}
	return "{}"
}

func appendCompletedToolResults(dst, history []llm.Message) []llm.Message {
	for i := 0; i < len(history); {
		msg := history[i]
		dst = append(dst, msg)
		i++
		if len(msg.ToolCalls) == 0 {
			continue
		}
		results := i
		for i < len(history) && history[i].Role == llm.RoleTool {
			dst = append(dst, history[i])
			i++
		}
		for _, call := range msg.ToolCalls {
			answered := slices.ContainsFunc(history[results:i], func(result llm.Message) bool {
				return result.ToolCallID == call.ID
			})
			if !answered {
				dst = append(dst, llm.Message{Role: llm.RoleTool, ToolCallID: call.ID, ToolName: call.Name, Content: unrecordedToolResult})
			}
		}
	}
	return dst
}
