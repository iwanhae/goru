package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"goru/core/llm"
)

type OutputCallback func(chunk string)

type outputCallbackKey struct{}

func WithOutputCallback(ctx context.Context, cb OutputCallback) context.Context {
	if cb == nil {
		return ctx
	}
	return context.WithValue(ctx, outputCallbackKey{}, cb)
}

func EmitOutput(ctx context.Context, chunk string) {
	if chunk == "" {
		return
	}
	if cb, ok := ctx.Value(outputCallbackKey{}).(OutputCallback); ok && cb != nil {
		cb(chunk)
	}
}

type Result struct {
	Output  string
	IsError bool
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
			return nil, fmt.Errorf("unknown tool %q; available tools: %s", name, joinOrNone(r.order))
		}
		subset.order = append(subset.order, name)
		subset.tools[name] = t
	}
	return subset, nil
}

func (r *Registry) Specs() []llm.ToolSpec {
	if r == nil {
		return nil
	}
	out := make([]llm.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name].Spec())
	}
	return out
}

func (r *Registry) Execute(ctx context.Context, name string, args json.RawMessage) Result {
	if r == nil {
		return Result{Output: fmt.Sprintf("unknown tool %q; available tools: none", name), IsError: true}
	}
	t, ok := r.tools[name]
	if !ok {
		return Result{
			Output:  fmt.Sprintf("unknown tool %q; available tools: %s", name, joinOrNone(r.order)),
			IsError: true,
		}
	}
	if len(strings.TrimSpace(string(args))) == 0 {
		args = json.RawMessage(`{}`)
	}
	return t.Execute(ctx, args)
}

func DecodeArgs(raw json.RawMessage, dst any) *Result {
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
		return &Result{Output: fmt.Sprintf("invalid arguments: unknown field %q (allowed: %s)", name, joinOrNone(jsonFieldNames(dst))), IsError: true}
	}
	if errors.Is(err, io.EOF) {
		return &Result{Output: "invalid arguments: malformed JSON", IsError: true}
	}
	return &Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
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
