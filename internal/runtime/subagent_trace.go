package runtime

import (
	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/tool"
)

const (
	subagentTraceMaxEntries = 10
	traceSnippetMaxBytes    = 160
)

func reconstructTraceFromEntries(entries []store.MessageEntry) []tool.SubagentTraceEntry {
	if len(entries) == 0 {
		return nil
	}
	startIdx := 0
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Role == llm.RoleUser {
			startIdx = i
			break
		}
	}
	type pendingCall struct {
		step int
		name string
		args string
	}
	calls := make(map[string]pendingCall)
	var trace []tool.SubagentTraceEntry
	step := 0
	for i := startIdx; i < len(entries); i++ {
		entry := entries[i]
		switch entry.Role {
		case llm.RoleAssistant:
			step++
			for _, tc := range entry.ToolCalls {
				calls[tc.ID] = pendingCall{
					step: step,
					name: tc.Name,
					args: compactTraceText(string(tc.Arguments), liveArgumentMaxBytes),
				}
			}
		case llm.RoleSystem, llm.RoleUser:
		case llm.RoleTool:
			call, ok := calls[entry.ToolCallID]
			toolName := entry.ToolName
			callStep := step
			args := ""
			if ok {
				if toolName == "" {
					toolName = call.name
				}
				callStep = call.step
				args = call.args
				delete(calls, entry.ToolCallID)
			}
			outcome := "ok"
			if entry.IsError {
				outcome = "error"
			}
			trace = appendTraceEntry(trace, tool.SubagentTraceEntry{
				Step:       callStep,
				Tool:       toolName,
				Arguments:  args,
				Outcome:    outcome,
				DurationMs: entry.DurationMs,
				Snippet:    compactTraceText(entry.Content, traceSnippetMaxBytes),
			})
		}
	}
	return trace
}
