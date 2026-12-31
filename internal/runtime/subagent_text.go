package runtime

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	emptySubagentResponse      = "(empty response)"
	subagentResultKind         = "subagent_result"
	notificationMaxBytes       = 2000
	notificationAttrMaxBytes   = 160
	liveLatestMaxBytes         = 400
	liveActivityMaxBytes       = 240
	liveArgumentMaxBytes       = 160
	idleLastMaxBytes           = 500
	idleErrorMaxBytes          = 1000
	subagentNotificationNote   = "\n\n[... output truncated; full transcript in session %s ...]\n\n"
	subagentToolActivityFormat = "tool %s: %s"
)

var subagentAttrReplacer = strings.NewReplacer(
	"&", "&amp;",
	`"`, "&quot;",
	"<", "&lt;",
	">", "&gt;",
	"\r", " ",
	"\n", " ",
	"\t", " ",
)

func trimHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func trimTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func truncateHeadTail(s string, maxBytes int, childID string) string {
	if len(s) <= maxBytes {
		return s
	}
	note := fmt.Sprintf(subagentNotificationNote, childID)
	budget := maxBytes - len(note)
	if budget < 2 {
		return note
	}
	headBytes := budget / 2
	tailBytes := budget - headBytes
	return trimHeadUTF8(s, headBytes) + note + trimTailUTF8(s, tailBytes)
}

func sanitizeSubagentAttr(value string) string {
	return strings.TrimSpace(subagentAttrReplacer.Replace(value))
}

func boundSubagentAttr(value string) string {
	sanitized := sanitizeSubagentAttr(value)
	if len(sanitized) <= notificationAttrMaxBytes {
		return sanitized
	}
	return trimHeadUTF8(sanitized, notificationAttrMaxBytes)
}

func boundSubagentTitle(value string) string {
	if utf8.RuneCountInString(value) <= userTitleMaxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:userTitleMaxRunes-3]) + "..."
}

func formatSubagentNotification(childID, agent, title, content string, isError bool) string {
	if isError && strings.TrimSpace(content) == "" {
		content = "subagent failed"
	}
	content = truncateHeadTail(content, notificationMaxBytes, childID)
	errorAttr := ""
	if isError {
		errorAttr = ` is_error="true"`
	}
	return fmt.Sprintf(
		"<subagent-result task_id=\"%s\" agent=\"%s\" title=\"%s\"%s>\n%s\n</subagent-result>",
		boundSubagentAttr(childID),
		boundSubagentAttr(agent),
		boundSubagentAttr(title),
		errorAttr,
		content,
	)
}

func formatToolActivity(name, arguments string) string {
	arguments = trimHeadUTF8(arguments, liveArgumentMaxBytes*2)
	summary := strings.Join(strings.Fields(arguments), " ")
	if summary == "" {
		return trimTailUTF8(fmt.Sprintf("tool %s", name), liveActivityMaxBytes)
	}
	summary = trimHeadUTF8(summary, liveArgumentMaxBytes)
	activity := fmt.Sprintf(subagentToolActivityFormat, name, summary)
	if len(activity) > liveActivityMaxBytes {
		activity = trimHeadUTF8(activity, liveActivityMaxBytes)
	}
	return activity
}

func formatToolFinished(name string) string {
	return trimTailUTF8(fmt.Sprintf("tool %s finished", name), liveActivityMaxBytes)
}

func boundLastError(text string) string {
	return trimTailUTF8(text, idleErrorMaxBytes)
}
