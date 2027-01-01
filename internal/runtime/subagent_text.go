package runtime

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"goru/internal/textutil"
)

const (
	emptySubagentResponse      = "(empty response)"
	liveLatestMaxBytes         = 400
	liveActivityMaxBytes       = 240
	liveArgumentMaxBytes       = 160
	idleLastMaxBytes           = 500
	idleErrorMaxBytes          = 1000
	subagentToolActivityFormat = "tool %s: %s"
)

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
