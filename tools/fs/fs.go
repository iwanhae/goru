package fs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	defaultMaxLines = 2000
	defaultMaxBytes = 50 * 1024
)

type workdirKey struct{}

func WithWorkdir(ctx context.Context, dir string) context.Context {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, workdirKey{}, dir)
}

func WorkdirFromContext(ctx context.Context, fallback string) string {
	if dir, ok := ctx.Value(workdirKey{}).(string); ok && dir != "" {
		return dir
	}
	return fallback
}

func resolvePath(workdir, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		if workdir != "" {
			return filepath.Clean(workdir)
		}
		return "."
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if workdir != "" {
		return filepath.Clean(filepath.Join(workdir, p))
	}
	return filepath.Clean(p)
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Split(trimmed, "\n")
}

func trimHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func truncateHead(s string, maxLines, maxBytes int) (out string, truncated bool, shownLines int, totalLines int) {
	lines := splitLines(s)
	totalLines = len(lines)
	if totalLines == 0 {
		return "", false, 0, 0
	}

	var b strings.Builder
	for i, line := range lines {
		if maxLines > 0 && i >= maxLines {
			return b.String(), true, i, totalLines
		}
		addBytes := len(line)
		if i > 0 {
			addBytes++
		}
		if maxBytes > 0 && b.Len()+addBytes > maxBytes {
			if i == 0 {
				return trimHeadUTF8(line, maxBytes), true, 1, totalLines
			}
			return b.String(), true, i, totalLines
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		shownLines = i + 1
	}
	return b.String(), false, shownLines, totalLines
}
