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
	if errors.Is(err, context.Canceled) {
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
	held := heldToolCallIDs(calls)
	recorded := make(map[string]bool, len(results))
	for _, result := range results {
		recorded[result.ToolCallID] = true
	}
	filled := slices.Clone(calls)
	for i := range filled {
		if filled[i].ID != "" {
			continue
		}
		id, ok := adoptableToolCallID(i, results, held)
		if !ok {
			id = unusedToolCallID(fmt.Sprintf("call_%d", i+1), held, recorded)
		}
		filled[i].ID = id
		held[id] = true
	}
	return filled
}

func fillMissingToolCallIDs(step int, calls []llm.ToolCall) {
	held := heldToolCallIDs(calls)
	for i := range calls {
		if calls[i].ID != "" {
			continue
		}
		calls[i].ID = unusedToolCallID(fmt.Sprintf("call_%d_%d", step, i+1), held, nil)
		held[calls[i].ID] = true
	}
}

func heldToolCallIDs(calls []llm.ToolCall) map[string]bool {
	held := make(map[string]bool, len(calls))
	for _, call := range calls {
		held[call.ID] = true
	}
	return held
}

func adoptableToolCallID(i int, results []llm.Message, held map[string]bool) (string, bool) {
	if i >= len(results) || results[i].ToolCallID == "" || held[results[i].ToolCallID] {
		return "", false
	}
	return results[i].ToolCallID, true
}

func unusedToolCallID(base string, held, recorded map[string]bool) string {
	id := base
	for suffix := 2; held[id] || recorded[id]; suffix++ {
		id = fmt.Sprintf("%s_%d", base, suffix)
	}
	return id
}
