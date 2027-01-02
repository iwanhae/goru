package shell

import (
	"context"
	"strings"
	"unicode/utf8"

	"goru/core/tool"
)

const (
	defaultMaxLines = 2000
	defaultMaxBytes = 50 * 1024
)

type runnerKey struct{}

func WithRunner(ctx context.Context, r Runner) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, runnerKey{}, r)
}

func RunnerFromContext(ctx context.Context) Runner {
	r, _ := ctx.Value(runnerKey{}).(Runner)
	return r
}

func truncateTail(s string, maxLines, maxBytes int) (out string, truncated bool, keptLines int, totalLines int) {
	lines := tool.SplitLines(s)
	totalLines = len(lines)
	if totalLines == 0 {
		return "", false, 0, 0
	}

	totalBytes := 0
	start := totalLines
	for i := totalLines - 1; i >= 0; i-- {
		if maxLines > 0 && keptLines >= maxLines {
			truncated = true
			break
		}
		addBytes := len(lines[i])
		if keptLines > 0 {
			addBytes++
		}
		if maxBytes > 0 && totalBytes+addBytes > maxBytes {
			truncated = true
			if keptLines == 0 {
				return tool.TrimTailUTF8(lines[i], maxBytes), true, 1, totalLines
			}
			break
		}
		totalBytes += addBytes
		keptLines++
		start = i
	}
	return strings.Join(lines[start:], "\n"), truncated, keptLines, totalLines
}

func utf8PrefixLen(p []byte, force bool) int {
	cut := len(p)
	if force {
		return cut
	}
	for cut > 0 && !utf8.Valid(p[:cut]) {
		if len(p)-cut >= 3 {
			return len(p)
		}
		cut--
	}
	return cut
}
