package runtime

import (
	"fmt"
	"strings"
	"unicode/utf8"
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
	subagentNotificationNote   = "\n\n[... output truncated; full transcript in session %s ...]\n\n"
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
	note := fmt.Sprintf(subagentNotificationNote, childID)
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
