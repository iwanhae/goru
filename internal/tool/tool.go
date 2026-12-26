package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"goru/internal/llm"
)

const (
	DefaultMaxLines = 2000
	DefaultMaxBytes = 50 * 1024
)

// OutputCallback receives incremental output chunks emitted while a tool runs.
type OutputCallback func(chunk string)

type outputCallbackKey struct{}

// WithOutputCallback attaches an OutputCallback to ctx for streaming tool output.
func WithOutputCallback(ctx context.Context, cb OutputCallback) context.Context {
	if cb == nil {
		return ctx
	}
	return context.WithValue(ctx, outputCallbackKey{}, cb)
}

// EmitOutput delivers an incremental output chunk to the callback stored in ctx, if any.
func EmitOutput(ctx context.Context, chunk string) {
	if chunk == "" {
		return
	}
	if cb, ok := ctx.Value(outputCallbackKey{}).(OutputCallback); ok && cb != nil {
		cb(chunk)
	}
}

// Result is the output returned by executing a tool.
type Result struct {
	Output  string
	IsError bool
}

// Tool defines an executable agent tool.
type Tool interface {
	Spec() llm.ToolSpec
	Execute(ctx context.Context, args json.RawMessage) Result
}

// Registry stores and dispatches registered tools in insertion order.
type Registry struct {
	order []string
	tools map[string]Tool
}

// NewRegistry creates a Registry initialized with the given tools.
func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{
		tools: make(map[string]Tool, len(tools)),
	}
	for _, t := range tools {
		r.Register(t)
	}
	return r
}

// Register adds or replaces a tool in the registry.
func (r *Registry) Register(t Tool) {
	name := t.Spec().Name
	if _, exists := r.tools[name]; !exists {
		r.order = append(r.order, name)
	}
	r.tools[name] = t
}

// Names returns registered tool names in registration order.
func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// Specs returns tool specifications in registration order.
func (r *Registry) Specs() []llm.ToolSpec {
	out := make([]llm.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name].Spec())
	}
	return out
}

// Execute invokes a registered tool by name.
func (r *Registry) Execute(ctx context.Context, name string, args json.RawMessage) Result {
	t, ok := r.tools[name]
	if !ok {
		return Result{
			Output:  fmt.Sprintf("unknown tool: %q", name),
			IsError: true,
		}
	}
	if len(strings.TrimSpace(string(args))) == 0 {
		args = json.RawMessage(`{}`)
	}
	return t.Execute(ctx, args)
}

// ResolvePath expands a leading ~ or ~/ and resolves relative paths against workdir.
// No path restriction/sandboxing is applied.
func ResolvePath(workdir, p string) string {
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

// splitLines splits s into lines preserving logical line count (empty string has 0 lines).
// A trailing newline does not create an extra empty line.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Split(trimmed, "\n")
}

// trimPrefixUTF8 trims s to at most maxBytes without splitting a UTF-8 rune.
func trimPrefixUTF8(s string, maxBytes int) string {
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

// trimSuffixUTF8 keeps at most the last maxBytes of s without splitting a UTF-8 rune.
func trimSuffixUTF8(s string, maxBytes int) string {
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

// TruncateHead keeps up to maxLines and maxBytes from the beginning of s.
// It avoids cutting in the middle of a line unless the very first line alone exceeds maxBytes.
func TruncateHead(s string, maxLines, maxBytes int) (out string, truncated bool, shownLines int, totalLines int) {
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
			addBytes++ // newline separator
		}
		if maxBytes > 0 && b.Len()+addBytes > maxBytes {
			if i == 0 {
				// First line alone exceeds byte budget; trim safely on UTF-8 boundary.
				return trimPrefixUTF8(line, maxBytes), true, 1, totalLines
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

// TruncateTail keeps up to maxLines and maxBytes from the end of s.
// It avoids cutting in the middle of a line unless the very last line alone exceeds maxBytes.
func TruncateTail(s string, maxLines, maxBytes int) (out string, truncated bool, keptLines int, totalLines int) {
	lines := splitLines(s)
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
			addBytes++ // newline separator
		}
		if maxBytes > 0 && totalBytes+addBytes > maxBytes {
			truncated = true
			if keptLines == 0 {
				// Last line alone exceeds byte budget; keep its trailing UTF-8-safe slice.
				return trimSuffixUTF8(lines[i], maxBytes), true, 1, totalLines
			}
			break
		}
		totalBytes += addBytes
		keptLines++
		start = i
	}

	return strings.Join(lines[start:], "\n"), truncated, keptLines, totalLines
}
