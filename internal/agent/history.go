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

type HistoryEntry struct {
	Message        llm.Message
	SubagentResult *SubagentResult
}

func MessagesHistory(msgs ...llm.Message) []HistoryEntry {
	out := make([]HistoryEntry, len(msgs))
	for i, m := range msgs {
		out[i] = HistoryEntry{Message: m}
	}
	return out
}

func projectHistoryEntry(entry HistoryEntry) llm.Message {
	if entry.SubagentResult != nil {
		return llm.Message{
			Role:    llm.RoleUser,
			Content: formatSubagentResultWire(entry.SubagentResult),
		}
	}
	return entry.Message
}

func projectHistory(entries []HistoryEntry) ([]llm.Message, error) {
	out := make([]llm.Message, len(entries))
	for i, entry := range entries {
		out[i] = projectHistoryEntry(entry)
	}
	if err := validateToolHistory(out); err != nil {
		return nil, err
	}
	return out, nil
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
		boundWireAttr(res.TaskID),
		boundWireAttr(res.Agent),
		boundWireAttr(res.Title),
		boundWireAttr(string(res.Status)),
	)
	if res.Truncated {
		fmt.Fprintf(&attrs, ` truncated="true" output_bytes="%d"`, res.OutputBytes)
	}
	if res.IsError() {
		attrs.WriteString(` is_error="true"`)
	}
	return fmt.Sprintf("<subagent-result %s>\n%s\n</subagent-result>", attrs.String(), content)
}
