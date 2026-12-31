package runtime

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"goru/internal/tool"
)

const (
	emptySubagentResponse      = "(empty response)"
	interruptedSubagentMessage = "subagent run interrupted by restart"
	notificationMaxBytes       = 2000
	liveLatestMaxBytes         = 400
	liveActivityMaxBytes       = 240
	liveArgumentMaxBytes       = 160
	idleLastMaxBytes           = 500
	idleErrorMaxBytes          = 1000
	subagentNotificationNote   = "\n\n[Output truncated; %d bytes total. Call task_inspect with task_id=%q, include_output=true, output_offset=0 to read the full output.]\n\n"
	subagentToolActivityFormat = "tool %s: %s"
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

func truncateNotificationContent(s string, childID string) (string, bool) {
	if len(s) <= notificationMaxBytes {
		return s, false
	}
	note := fmt.Sprintf(subagentNotificationNote, len(s), childID)
	budget := notificationMaxBytes - len(note)
	if budget < 2 {
		return note, true
	}
	headBytes := budget / 2
	tailBytes := budget - headBytes
	return trimHeadUTF8(s, headBytes) + note + trimTailUTF8(s, tailBytes), true
}

func boundSubagentTitle(value string) string {
	if utf8.RuneCountInString(value) <= userTitleMaxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:userTitleMaxRunes-3]) + "..."
}

func compactTraceText(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	trimmed := trimHeadUTF8(s, maxBytes*2)
	compact := strings.Join(strings.Fields(trimmed), " ")
	if compact == "" {
		return ""
	}
	return trimHeadUTF8(compact, maxBytes)
}

func formatToolActivity(name, arguments string) string {
	summary := compactTraceText(arguments, liveArgumentMaxBytes)
	if summary == "" {
		return trimTailUTF8(fmt.Sprintf("tool %s", name), liveActivityMaxBytes)
	}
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

func sliceOutputUTF8(s string, offset, limit int) *tool.SubagentOutputSlice {
	total := len(s)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 16384
	}
	if offset >= total {
		return &tool.SubagentOutputSlice{
			Content:    "",
			TotalBytes: total,
			Offset:     offset,
			Returned:   0,
			HasMore:    false,
		}
	}
	for offset < total && !utf8.RuneStart(s[offset]) {
		offset++
	}
	if offset >= total {
		return &tool.SubagentOutputSlice{
			Content:    "",
			TotalBytes: total,
			Offset:     offset,
			Returned:   0,
			HasMore:    false,
		}
	}
	end := min(offset+limit, total)
	if end < total {
		for end > offset && !utf8.RuneStart(s[end]) {
			end--
		}
		if end == offset {
			_, size := utf8.DecodeRuneInString(s[offset:])
			end = min(offset+size, total)
		}
	}
	content := s[offset:end]
	return &tool.SubagentOutputSlice{
		Content:    content,
		TotalBytes: total,
		Offset:     offset,
		Returned:   len(content),
		HasMore:    end < total,
	}
}
