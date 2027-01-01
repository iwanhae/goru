package runtime

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"goru/internal/textutil"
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
	return textutil.TrimHeadUTF8(s, headBytes) + note + textutil.TrimTailUTF8(s, tailBytes), true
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
	trimmed := textutil.TrimHeadUTF8(s, maxBytes*2)
	compact := strings.Join(strings.Fields(trimmed), " ")
	if compact == "" {
		return ""
	}
	return textutil.TrimHeadUTF8(compact, maxBytes)
}

func formatToolActivity(name, arguments string) string {
	summary := compactTraceText(arguments, liveArgumentMaxBytes)
	if summary == "" {
		return textutil.TrimTailUTF8(fmt.Sprintf("tool %s", name), liveActivityMaxBytes)
	}
	activity := fmt.Sprintf(subagentToolActivityFormat, name, summary)
	if len(activity) > liveActivityMaxBytes {
		activity = textutil.TrimHeadUTF8(activity, liveActivityMaxBytes)
	}
	return activity
}

func formatToolFinished(name string) string {
	return textutil.TrimTailUTF8(fmt.Sprintf("tool %s finished", name), liveActivityMaxBytes)
}

func boundLastError(text string) string {
	return textutil.TrimTailUTF8(text, idleErrorMaxBytes)
}

func sliceOutputUTF8(s string, offset, limit int) *tool.SubagentOutputSlice {
	total := len(s)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 16384
	}
	content, start, end := textutil.SliceUTF8(s, offset, limit)
	return &tool.SubagentOutputSlice{
		Content:    content,
		TotalBytes: total,
		Offset:     start,
		Returned:   len(content),
		HasMore:    end < total,
	}
}
