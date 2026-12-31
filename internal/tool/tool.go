package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"

	"goru/internal/llm"
	"goru/internal/runner"
)

const (
	defaultMaxLines = 2000
	defaultMaxBytes = 50 * 1024
)

type OutputCallback func(chunk string)

type outputCallbackKey struct{}

func WithOutputCallback(ctx context.Context, cb OutputCallback) context.Context {
	if cb == nil {
		return ctx
	}
	return context.WithValue(ctx, outputCallbackKey{}, cb)
}

func emitOutput(ctx context.Context, chunk string) {
	if chunk == "" {
		return
	}
	if cb, ok := ctx.Value(outputCallbackKey{}).(OutputCallback); ok && cb != nil {
		cb(chunk)
	}
}

type workdirKey struct{}

func WithWorkdir(ctx context.Context, dir string) context.Context {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, workdirKey{}, dir)
}

func workdirFromContext(ctx context.Context, fallback string) string {
	if dir, ok := ctx.Value(workdirKey{}).(string); ok && dir != "" {
		return dir
	}
	return fallback
}

type runnerKey struct{}

func WithRunner(ctx context.Context, r runner.Runner) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, runnerKey{}, r)
}

func runnerFromContext(ctx context.Context) runner.Runner {
	r, _ := ctx.Value(runnerKey{}).(runner.Runner)
	return r
}

type Result struct {
	Output   string
	IsError  bool
	Consumed []ResultRef
}

type Tool interface {
	Spec() llm.ToolSpec
	Execute(ctx context.Context, args json.RawMessage) Result
}

type Registry struct {
	order []string
	tools map[string]Tool
}

func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{
		tools: make(map[string]Tool, len(tools)),
	}
	for _, t := range tools {
		r.Register(t)
	}
	return r
}

func (r *Registry) Register(t Tool) {
	name := t.Spec().Name
	if _, exists := r.tools[name]; !exists {
		r.order = append(r.order, name)
	}
	r.tools[name] = t
}

func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

func (r *Registry) Subset(names []string) (*Registry, error) {
	if r == nil {
		return nil, errors.New("cannot subset a nil tool registry")
	}
	subset := &Registry{
		tools: make(map[string]Tool, len(names)),
	}
	for _, name := range names {
		if name == "" {
			return nil, errors.New("tool name must not be empty")
		}
		if _, exists := subset.tools[name]; exists {
			return nil, fmt.Errorf("duplicate tool name %q", name)
		}
		t, ok := r.tools[name]
		if !ok {
			available := strings.Join(r.order, ", ")
			if available == "" {
				available = "none"
			}
			return nil, fmt.Errorf("unknown tool %q; available tools: %s", name, available)
		}
		subset.order = append(subset.order, name)
		subset.tools[name] = t
	}
	return subset, nil
}

func (r *Registry) Specs() []llm.ToolSpec {
	out := make([]llm.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name].Spec())
	}
	return out
}

func (r *Registry) Execute(ctx context.Context, name string, args json.RawMessage) Result {
	t, ok := r.tools[name]
	if !ok {
		available := strings.Join(r.order, ", ")
		if available == "" {
			available = "none"
		}
		return Result{
			Output:  fmt.Sprintf("unknown tool %q; available tools: %s", name, available),
			IsError: true,
		}
	}
	if len(strings.TrimSpace(string(args))) == 0 {
		args = json.RawMessage(`{}`)
	}
	return t.Execute(ctx, args)
}

func decodeArgs(raw json.RawMessage, dst any) *Result {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return &Result{Output: fmt.Sprintf("invalid arguments: malformed JSON at byte %d", len(raw)), IsError: true}
		}
		return invalidArgsResult(dst, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return &Result{Output: "invalid arguments: malformed JSON", IsError: true}
	}
	return nil
}

func invalidArgsResult(dst any, err error) *Result {
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return &Result{Output: fmt.Sprintf("invalid arguments: malformed JSON at byte %d", syntaxErr.Offset), IsError: true}
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field == "" {
			return &Result{Output: "invalid arguments: expected a JSON object", IsError: true}
		}
		return &Result{Output: fmt.Sprintf("invalid arguments: %s must be %s", typeErr.Field, jsonTypeName(typeErr.Type)), IsError: true}
	}
	const unknownPrefix = `json: unknown field "`
	if rest, ok := strings.CutPrefix(err.Error(), unknownPrefix); ok {
		name, _, _ := strings.Cut(rest, `"`)
		allowed := strings.Join(jsonFieldNames(dst), ", ")
		if allowed == "" {
			allowed = "none"
		}
		return &Result{Output: fmt.Sprintf("invalid arguments: unknown field %q (allowed: %s)", name, allowed), IsError: true}
	}
	if errors.Is(err, io.EOF) {
		return &Result{Output: "invalid arguments: malformed JSON", IsError: true}
	}
	return &Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
}

func jsonTypeName(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return "valid"
	}
	switch t.Kind() {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "an integer"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Map, reflect.Struct:
		return "an object"
	default:
		return t.String()
	}
}

func jsonFieldNames(dst any) []string {
	t := reflect.TypeOf(dst)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	names := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		names = append(names, name)
	}
	return names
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

func truncateTail(s string, maxLines, maxBytes int) (out string, truncated bool, keptLines int, totalLines int) {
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
			addBytes++
		}
		if maxBytes > 0 && totalBytes+addBytes > maxBytes {
			truncated = true
			if keptLines == 0 {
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
