package runtime

import (
	"goru/internal/record"
	"goru/internal/tool"
)

const (
	subagentTraceMaxEntries = 10
	traceSnippetMaxBytes    = 160
)

func isTraceBoundary(rec record.Record) bool {
	switch rec.Kind {
	case record.KindUser:
		return true
	case record.KindSystem:
		return rec.System != nil && (rec.System.Variant == record.SystemCompactRequest || rec.System.Variant == record.SystemSubagentResult)
	default:
		return false
	}
}

func reconstructTraceFromRecords(records []record.Record) []tool.SubagentTraceEntry {
	if len(records) == 0 {
		return nil
	}
	startIdx := 0
	for i := len(records) - 1; i >= 0; i-- {
		if isTraceBoundary(records[i]) {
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
	for i := startIdx; i < len(records); i++ {
		rec := records[i]
		switch rec.Kind {
		case record.KindMeta, record.KindUser, record.KindCompaction, record.KindSystem:
			continue
		case record.KindModel:
			if rec.Model == nil {
				continue
			}
			step++
			for _, call := range rec.Model.ToolCalls {
				calls[call.ID] = pendingCall{
					step: step,
					name: call.Name,
					args: compactTraceText(call.Arguments, liveArgumentMaxBytes),
				}
			}
		case record.KindTool:
			if rec.Tool == nil {
				continue
			}
			call, ok := calls[rec.Tool.CallID]
			toolName := rec.Tool.Name
			callStep := step
			args := ""
			if ok {
				if toolName == "" {
					toolName = call.name
				}
				callStep = call.step
				args = call.args
				delete(calls, rec.Tool.CallID)
			}
			outcome := "ok"
			if rec.Tool.IsError {
				outcome = "error"
			}
			trace = appendTraceEntry(trace, tool.SubagentTraceEntry{
				Step:       callStep,
				Tool:       toolName,
				Arguments:  args,
				Outcome:    outcome,
				DurationMs: rec.Tool.DurationMs,
				Snippet:    compactTraceText(rec.Tool.Content, traceSnippetMaxBytes),
			})
		}
	}
	return trace
}
