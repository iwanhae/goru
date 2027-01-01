package agent

import (
	"fmt"
	"strings"

	"goru/internal/llm"
	"goru/internal/record"
	"goru/internal/textutil"
)

const wireAttrMaxBytes = 160

var wireAttrReplacer = strings.NewReplacer(
	"&", "&amp;",
	`"`, "&quot;",
	"<", "&lt;",
	">", "&gt;",
	"\r", " ",
	"\n", " ",
	"\t", " ",
)

type SubagentResult = record.SubagentResult

type historyItem struct {
	Message        llm.Message
	Seq            int
	SubagentResult *SubagentResult
}

func convertToolCalls(calls []record.ToolCall) []llm.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]llm.ToolCall, len(calls))
	for i, call := range calls {
		out[i] = llm.ToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments}
	}
	return out
}

func recordToolCalls(calls []llm.ToolCall) []record.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]record.ToolCall, len(calls))
	for i, call := range calls {
		out[i] = record.ToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments}
	}
	return out
}

func projectRecord(rec record.Record, seq int) (historyItem, bool, error) {
	switch rec.Kind {
	case record.KindMeta, record.KindCompaction:
		return historyItem{}, false, nil
	case record.KindUser:
		return historyItem{
			Message: llm.Message{Role: llm.RoleUser, Content: rec.User.Text},
			Seq:     seq,
		}, true, nil
	case record.KindModel:
		return historyItem{
			Message: llm.Message{
				Role:      llm.RoleAssistant,
				Content:   rec.Model.Text,
				Reasoning: rec.Model.Reasoning,
				ToolCalls: convertToolCalls(rec.Model.ToolCalls),
			},
			Seq: seq,
		}, true, nil
	case record.KindTool:
		return historyItem{
			Message: llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: rec.Tool.CallID,
				ToolName:   rec.Tool.Name,
				Content:    rec.Tool.Content,
			},
			Seq: seq,
		}, true, nil
	case record.KindSystem:
		if rec.System.Variant != record.SystemSubagentResult {
			return historyItem{}, false, nil
		}
		result := *rec.System.Result
		return historyItem{
			Message: llm.Message{
				Role:    llm.RoleUser,
				Content: formatSubagentResultWire(&result),
			},
			Seq:            seq,
			SubagentResult: &result,
		}, true, nil
	default:
		return historyItem{}, false, fmt.Errorf("history: unknown record kind %q at seq %d", string(rec.Kind), seq)
	}
}

func projectItems(records []record.Record, baseSeq int, previous *CompactionResult, validate bool) ([]historyItem, error) {
	items := make([]historyItem, 0, len(records))
	for i, rec := range records {
		seq := baseSeq + i
		if err := rec.Validate(); err != nil {
			return nil, fmt.Errorf("history: invalid record at seq %d: %w", seq, err)
		}
		item, ok, err := projectRecord(rec, seq)
		if err != nil {
			return nil, err
		}
		if ok {
			items = append(items, item)
		}
	}
	items = prependCompactionCheckpoint(items, previous)
	if validate {
		if err := validateToolHistory(historyMessages(items)); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func projectRecords(records []record.Record, baseSeq int) ([]historyItem, error) {
	return projectItems(records, baseSeq, nil, true)
}

func prependCompactionCheckpoint(items []historyItem, previous *CompactionResult) []historyItem {
	if previous == nil {
		return items
	}
	checkpoint := historyItem{
		Message: llm.Message{
			Role:    llm.RoleUser,
			Content: formatCompactionCheckpoint(previous.Summary),
		},
		Seq: -1,
	}
	out := make([]historyItem, 0, len(items)+1)
	out = append(out, checkpoint)
	out = append(out, items...)
	return out
}

func projectHistory(records []record.Record, baseSeq int, previous *CompactionResult) ([]historyItem, error) {
	return projectItems(records, baseSeq, previous, true)
}

func historyMessages(items []historyItem) []llm.Message {
	out := make([]llm.Message, len(items))
	for i, item := range items {
		out[i] = item.Message
	}
	return out
}

func boundWireAttr(value string) string {
	sanitized := strings.TrimSpace(wireAttrReplacer.Replace(value))
	return textutil.TrimHeadUTF8(sanitized, wireAttrMaxBytes)
}

func formatSubagentResultWire(res *SubagentResult) string {
	content := res.Content
	if res.IsError() && strings.TrimSpace(content) == "" {
		content = "subagent failed"
	}
	var attrs strings.Builder
	fmt.Fprintf(&attrs, `task_id="%s" agent="%s" title="%s" status="%s"`,
		boundWireAttr(res.Child),
		boundWireAttr(res.Agent),
		boundWireAttr(res.Title),
		boundWireAttr(string(res.Status)),
	)
	if res.IsError() {
		attrs.WriteString(` is_error="true"`)
	}
	return fmt.Sprintf("<subagent-result %s>\n%s\n</subagent-result>", attrs.String(), content)
}
