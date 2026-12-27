package agent

import (
	"context"
	"errors"
	"fmt"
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
		i++
		if len(msg.ToolCalls) == 0 {
			dst = append(dst, msg)
			continue
		}
		start := i
		for i < len(history) && history[i].Role == llm.RoleTool {
			i++
		}
		results := history[start:i]
		msg.ToolCalls = withRecordedToolCallIDs(msg.ToolCalls, results)
		dst = append(dst, msg)
		dst = append(dst, results...)
		for _, call := range msg.ToolCalls {
			answered := slices.ContainsFunc(results, func(result llm.Message) bool {
				return result.ToolCallID == call.ID
			})
			if !answered {
				dst = append(dst, llm.Message{Role: llm.RoleTool, ToolCallID: call.ID, ToolName: call.Name, Content: unrecordedToolResult})
			}
		}
	}
	return dst
}

func withRecordedToolCallIDs(calls []llm.ToolCall, results []llm.Message) []llm.ToolCall {
	if !slices.ContainsFunc(calls, func(call llm.ToolCall) bool { return call.ID == "" }) {
		return calls
	}
	filled := slices.Clone(calls)
	for i := range filled {
		if filled[i].ID != "" {
			continue
		}
		if i < len(results) && results[i].ToolCallID != "" {
			filled[i].ID = results[i].ToolCallID
		} else {
			filled[i].ID = fmt.Sprintf("call_%d", i+1)
		}
	}
	return filled
}
