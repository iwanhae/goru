package agent

import (
	"fmt"
	"strings"

	"goru/internal/llm"
)

func toolCallArguments(tc llm.ToolCall) string {
	if args := strings.TrimSpace(tc.Arguments); args != "" {
		return args
	}
	return "{}"
}

func validateToolHistory(messages []llm.Message) error {
	for i := 0; i < len(messages); {
		msg := messages[i]
		if msg.Role == llm.RoleTool {
			return fmt.Errorf("history: tool result %q has no preceding assistant tool call", msg.ToolCallID)
		}
		if len(msg.ToolCalls) == 0 {
			i++
			continue
		}
		callMsg := i
		calls := msg.ToolCalls
		seen := make(map[string]bool, len(calls))
		for _, call := range calls {
			if strings.TrimSpace(call.ID) == "" {
				return fmt.Errorf("history: assistant tool call %q at message %d has no id", call.Name, callMsg)
			}
			if seen[call.ID] {
				return fmt.Errorf("history: assistant tool calls share id %q at message %d", call.ID, callMsg)
			}
			seen[call.ID] = true
		}
		i++
		answered := make(map[string]int, len(calls))
		for ; i < len(messages) && messages[i].Role == llm.RoleTool; i++ {
			result := messages[i]
			if strings.TrimSpace(result.ToolCallID) == "" {
				return fmt.Errorf("history: tool result for %q at message %d has no tool_call_id", result.ToolName, i)
			}
			if !seen[result.ToolCallID] {
				return fmt.Errorf("history: tool result %q at message %d does not match any assistant tool call", result.ToolCallID, i)
			}
			answered[result.ToolCallID]++
			if answered[result.ToolCallID] > 1 {
				return fmt.Errorf("history: tool call %q is answered more than once", result.ToolCallID)
			}
		}
		for _, call := range calls {
			if answered[call.ID] == 0 {
				return fmt.Errorf("history: assistant tool call %q (%s) at message %d has no matching tool result", call.ID, call.Name, callMsg)
			}
		}
	}
	return nil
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

func unusedToolCallID(base string, held, recorded map[string]bool) string {
	id := base
	for suffix := 2; held[id] || recorded[id]; suffix++ {
		id = fmt.Sprintf("%s_%d", base, suffix)
	}
	return id
}
