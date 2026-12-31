package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"goru/internal/llm"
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

type SubagentResult struct {
	TaskID      string
	Agent       string
	Title       string
	Status      string
	Content     string
	OutputBytes int
	Truncated   bool
	IsError     bool
}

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

func projectHistory(entries []HistoryEntry) []llm.Message {
	out := make([]llm.Message, len(entries))
	for i, entry := range entries {
		out[i] = projectHistoryEntry(entry)
	}
	return out
}

func boundWireAttr(value string) string {
	sanitized := strings.TrimSpace(wireAttrReplacer.Replace(value))
	if len(sanitized) <= wireAttrMaxBytes {
		return sanitized
	}
	n := wireAttrMaxBytes
	for n > 0 && !utf8.RuneStart(sanitized[n]) {
		n--
	}
	return sanitized[:n]
}

func formatSubagentResultWire(res *SubagentResult) string {
	content := res.Content
	if res.IsError && strings.TrimSpace(content) == "" {
		content = "subagent failed"
	}
	var attrs strings.Builder
	fmt.Fprintf(&attrs, `task_id="%s" agent="%s" title="%s" status="%s"`,
		boundWireAttr(res.TaskID),
		boundWireAttr(res.Agent),
		boundWireAttr(res.Title),
		boundWireAttr(res.Status),
	)
	if res.Truncated {
		fmt.Fprintf(&attrs, ` truncated="true" output_bytes="%d"`, res.OutputBytes)
	}
	if res.IsError {
		attrs.WriteString(` is_error="true"`)
	}
	return fmt.Sprintf("<subagent-result %s>\n%s\n</subagent-result>", attrs.String(), content)
}
