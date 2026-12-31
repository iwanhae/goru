package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTruncateHeadAndTail(t *testing.T) {
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%d", i+1)
	}
	input := strings.Join(lines, "\n") + "\n"

	out, trunc, shown, total := truncateHead(input, 3, 1024)
	if !trunc || shown != 3 || total != 10 {
		t.Fatalf("truncateHead lines: trunc=%v shown=%d total=%d", trunc, shown, total)
	}
	if out != "line-1\nline-2\nline-3" {
		t.Fatalf("unexpected head output: %q", out)
	}

	out, trunc, kept, total := truncateTail(input, 3, 1024)
	if !trunc || kept != 3 || total != 10 {
		t.Fatalf("truncateTail lines: trunc=%v kept=%d total=%d", trunc, kept, total)
	}
	if out != "line-8\nline-9\nline-10" {
		t.Fatalf("unexpected tail output: %q", out)
	}

	korean := strings.Repeat("가나다라마", 10)
	head, trunc, _, _ := truncateHead(korean, 10, 10)
	if !trunc || !utf8.ValidString(head) {
		t.Fatalf("truncateHead produced invalid UTF-8: %q", head)
	}
	tail, trunc, _, _ := truncateTail(korean, 10, 10)
	if !trunc || !utf8.ValidString(tail) {
		t.Fatalf("truncateTail produced invalid UTF-8: %q", tail)
	}
}

func TestReadTool(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, []byte("a\nb\nc\nd\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	rt := NewReadTool(dir)

	res := rt.Execute(context.Background(), json.RawMessage(`{"path":"sample.txt","offset":2,"limit":2}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}
	if !strings.Contains(res.Output, "2: b\n3: c") || !strings.Contains(res.Output, "Use offset=4 to continue") {
		t.Fatalf("unexpected read output:\n%s", res.Output)
	}

	dirRes := rt.Execute(context.Background(), json.RawMessage(`{"path":"."}`))
	if dirRes.IsError {
		t.Fatalf("unexpected dir error: %s", dirRes.Output)
	}
	if !strings.Contains(dirRes.Output, "sample.txt") || !strings.Contains(dirRes.Output, "subdir/") {
		t.Fatalf("unexpected dir listing:\n%s", dirRes.Output)
	}
	dirOffset := rt.Execute(context.Background(), json.RawMessage(`{"path":".","offset":99}`))
	if !dirOffset.IsError || !strings.Contains(dirOffset.Output, "exceeds total entries") {
		t.Fatalf("expected a directory offset beyond its entries to fail, got %+v", dirOffset)
	}

	miss := rt.Execute(context.Background(), json.RawMessage(`{"path":"missing.txt"}`))
	if !miss.IsError {
		t.Fatalf("expected error for missing file")
	}
	empty := rt.Execute(context.Background(), json.RawMessage(`{"path":"   "}`))
	if !empty.IsError || !strings.Contains(empty.Output, "path is required") {
		t.Fatalf("expected error for blank path, got %+v", empty)
	}
}

func TestRegistryUnknownToolReturnsError(t *testing.T) {
	reg := NewRegistry(NewReadTool(t.TempDir()))
	res := reg.Execute(context.Background(), "nonexistent_tool", json.RawMessage(`{"x":1}`))
	if !res.IsError || !strings.Contains(res.Output, `unknown tool "nonexistent_tool"`) || !strings.Contains(res.Output, "available tools: read") {
		t.Fatalf("expected an unknown-tool error with available tools, got %+v", res)
	}
}

func TestRegistrySubsetFiltersAndIsolatesRegistrations(t *testing.T) {
	dir := t.TempDir()
	original := NewRegistry(NewReadTool(dir), NewWriteTool(dir), NewEditTool(dir))

	subset, err := original.Subset([]string{"edit", "read"})
	if err != nil {
		t.Fatalf("subset: %v", err)
	}
	if got := subset.Names(); !slices.Equal(got, []string{"edit", "read"}) {
		t.Fatalf("subset names = %v, want [edit read]", got)
	}
	specNames := make([]string, 0, len(subset.Specs()))
	for _, spec := range subset.Specs() {
		specNames = append(specNames, spec.Name)
	}
	if !slices.Equal(specNames, []string{"edit", "read"}) {
		t.Fatalf("subset specs = %v, want [edit read]", specNames)
	}
	if res := subset.Execute(context.Background(), "write", json.RawMessage(`{}`)); !res.IsError || !strings.Contains(res.Output, "available tools: edit, read") {
		t.Fatalf("subset exposed an unrequested tool: %+v", res)
	}

	subset.Register(NewRGTool(dir, ""))
	if got := original.Names(); !slices.Equal(got, []string{"read", "write", "edit"}) {
		t.Fatalf("subset registration changed original: %v", got)
	}
	shell, err := NewShellToolWithOptions(ShellOptions{
		DefaultTimeoutSec: func() int { return 30 },
		MaxTimeoutSec:     func() int { return 60 },
	})
	if err != nil {
		t.Fatal(err)
	}
	original.Register(shell)
	if got := subset.Names(); !slices.Equal(got, []string{"edit", "read", "rg"}) {
		t.Fatalf("original registration changed subset: %v", got)
	}
}

func TestRegistrySubsetRejectsInvalidInput(t *testing.T) {
	reg := NewRegistry(NewReadTool(t.TempDir()), NewWriteTool(t.TempDir()))
	cases := []struct {
		name  string
		reg   *Registry
		names []string
		want  []string
	}{
		{"nil registry", nil, []string{"read"}, []string{"nil"}},
		{"empty name", reg, []string{"read", ""}, []string{"tool name must not be empty"}},
		{"duplicate name", reg, []string{"read", "read"}, []string{`duplicate tool name "read"`}},
		{"unknown name", reg, []string{"read", "bogus"}, []string{`unknown tool "bogus"`, "available tools: read, write"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.reg.Subset(tc.names)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestBuiltInToolSpecs(t *testing.T) {
	shell, err := NewShellToolWithOptions(ShellOptions{
		DefaultTimeoutSec: func() int { return 120 },
		MaxTimeoutSec:     func() int { return 600 },
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := NewTaskTool(func() []SubagentAgent {
		return []SubagentAgent{{Name: "general", Description: "General-purpose agent."}}
	}, taskTestMaxDepth)
	if err != nil {
		t.Fatal(err)
	}
	tools := []Tool{
		NewReadTool(""),
		NewWriteTool(""),
		NewEditTool(""),
		NewRGTool("", ""),
		shell,
		task,
		NewSendTool(),
		NewStopTool(),
		NewListTool(),
		NewInspectTool(),
		NewWaitTool(),
	}
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		spec := tool.Spec()
		if spec.Name == "" || names[spec.Name] {
			t.Errorf("tool name %q is empty or duplicated", spec.Name)
		}
		names[spec.Name] = true
		if strings.TrimSpace(spec.Description) == "" {
			t.Errorf("%s: empty description", spec.Name)
		}
		if spec.Parameters["type"] != "object" {
			t.Errorf("%s: parameters type = %v, want object", spec.Name, spec.Parameters["type"])
		}
		props, ok := spec.Parameters["properties"].(map[string]any)
		if !ok {
			t.Errorf("%s: properties must be a map", spec.Name)
			continue
		}
		if spec.Name == "task_list" {
			if len(props) != 0 {
				t.Errorf("%s: properties must be empty", spec.Name)
			}
			if _, exists := spec.Parameters["required"]; exists {
				t.Errorf("%s: required must be omitted", spec.Name)
			}
			continue
		}
		if len(props) == 0 {
			t.Errorf("%s: properties must be a non-empty map", spec.Name)
			continue
		}
		for name, rawProp := range props {
			prop, ok := rawProp.(map[string]any)
			if !ok {
				t.Errorf("%s.%s: property must be a map", spec.Name, name)
				continue
			}
			if typ, _ := prop["type"].(string); typ == "" {
				t.Errorf("%s.%s: missing type", spec.Name, name)
			}
			if desc, _ := prop["description"].(string); strings.TrimSpace(desc) == "" {
				t.Errorf("%s.%s: missing description", spec.Name, name)
			}
		}
		required, ok := spec.Parameters["required"].([]string)
		if !ok || len(required) == 0 {
			t.Errorf("%s: required must be a non-empty []string", spec.Name)
		}
		for _, name := range required {
			if _, exists := props[name]; !exists {
				t.Errorf("%s: required parameter %q is not in properties", spec.Name, name)
			}
		}
	}
}

func TestToolArgumentValidation(t *testing.T) {
	rt := NewReadTool(t.TempDir())
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"malformed JSON", `{"path":`, "invalid arguments: malformed JSON at byte "},
		{"wrong type", `{"path":"a.txt","offset":"two"}`, "invalid arguments: offset must be an integer"},
		{"unknown field", `{"path":"a.txt","bogus":true}`, `invalid arguments: unknown field "bogus" (allowed: path, offset, limit)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := rt.Execute(context.Background(), json.RawMessage(tc.raw))
			if !res.IsError || !strings.Contains(res.Output, tc.want) {
				t.Fatalf("expected %q, got %+v", tc.want, res)
			}
		})
	}
}

func TestWriteAndEditTools(t *testing.T) {
	dir := t.TempDir()
	wt := NewWriteTool(dir)
	et := NewEditTool(dir)

	res := wt.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","content":"foo bar foo"}`))
	if res.IsError {
		t.Fatalf("write failed: %s", res.Output)
	}

	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"foo","new_text":"baz"}`))
	if !res.IsError || !strings.Contains(res.Output, "matched 2 times") {
		t.Fatalf("expected ambiguous match error, got: %+v", res)
	}

	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"nope","new_text":"baz"}`))
	if !res.IsError {
		t.Fatalf("expected not found error")
	}
	unchanged, err := os.ReadFile(filepath.Join(dir, "nested/dir/hello.txt"))
	if err != nil || string(unchanged) != "foo bar foo" {
		t.Fatalf("failed edit modified the file: got %q err=%v", string(unchanged), err)
	}

	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"foo","new_text":"baz","replace_all":true}`))
	if res.IsError {
		t.Fatalf("edit replace_all failed: %s", res.Output)
	}
	got, err := os.ReadFile(filepath.Join(dir, "nested/dir/hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "baz bar baz" {
		t.Fatalf("unexpected file content: %q", string(got))
	}

	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"bar","new_text":"qux"}`))
	if res.IsError {
		t.Fatalf("single edit failed: %s", res.Output)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "nested/dir/hello.txt"))
	if string(got) != "baz qux baz" {
		t.Fatalf("unexpected file content: %q", string(got))
	}
}

func TestRGTool(t *testing.T) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg not installed on PATH")
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\n// HelloWorld\nfunc f() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("helloworld (literal [test])\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := NewRGTool(dir, rgPath)

	res := rt.Execute(context.Background(), json.RawMessage(`{"pattern":"HelloWorld","glob":"*.go"}`))
	if res.IsError || !strings.Contains(res.Output, "a.go") || strings.Contains(res.Output, "b.txt") {
		t.Fatalf("unexpected rg glob result: %+v", res)
	}

	res = rt.Execute(context.Background(), json.RawMessage(`{"pattern":"helloworld","ignore_case":true}`))
	if res.IsError || !strings.Contains(res.Output, "a.go") || !strings.Contains(res.Output, "b.txt") {
		t.Fatalf("unexpected rg -i result: %+v", res)
	}

	res = rt.Execute(context.Background(), json.RawMessage(`{"pattern":"[test]","literal":true}`))
	if res.IsError || !strings.Contains(res.Output, "b.txt") {
		t.Fatalf("unexpected rg -F result: %+v", res)
	}

	res = rt.Execute(context.Background(), json.RawMessage(`{"pattern":"definitely_not_here_xyz"}`))
	if res.IsError || res.Output != "No matches found" {
		t.Fatalf("expected non-error No matches found, got: %+v", res)
	}
}

func TestRGToolLongLineTruncation(t *testing.T) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg not installed on PATH")
	}

	dir := t.TempDir()
	longLine := "NEEDLE-" + strings.Repeat("x", 980) + strings.Repeat("가나다", 20) + strings.Repeat("y", 4000)
	content := longLine + "\nNEEDLE-second\n"
	if err := os.WriteFile(filepath.Join(dir, "long.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := NewRGTool(dir, rgPath)
	res := rt.Execute(context.Background(), json.RawMessage(`{"pattern":"NEEDLE"}`))
	if res.IsError {
		t.Fatalf("unexpected rg error: %s", res.Output)
	}
	if !strings.Contains(res.Output, "[line truncated]") {
		t.Fatalf("expected [line truncated] marker, got:\n%s", res.Output)
	}
	if !utf8.ValidString(res.Output) {
		t.Fatalf("expected valid UTF-8 output")
	}
	if !strings.Contains(res.Output, "NEEDLE-second") {
		t.Fatalf("expected second match line to be preserved, got:\n%s", res.Output)
	}
}

func TestReadToolRejectsOversizedFiles(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.log")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxReadFileBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	res := NewReadTool(dir).Execute(context.Background(), json.RawMessage(`{"path":"big.log"}`))
	if !res.IsError || !strings.Contains(res.Output, "32 MiB limit of read") {
		t.Fatalf("expected oversized file to be rejected without loading it, got %+v", res)
	}
}

func TestRGToolStopsWhenOutputExceedsTheCaptureLimit(t *testing.T) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg not installed on PATH")
	}
	dir := t.TempDir()
	line := strings.Repeat("needle", 128) + "\n"
	chunk := strings.Repeat(line, 1024)
	if err := os.WriteFile(filepath.Join(dir, "haystack.txt"), []byte(strings.Repeat(chunk, 12)), 0o600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	res := NewRGTool(dir, rgPath).Execute(context.Background(), json.RawMessage(`{"pattern":"needle"}`))
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Fatalf("expected the capture limit to stop rg early, took %v", elapsed)
	}
	if res.IsError || !strings.Contains(res.Output, "8 MiB capture limit") || !strings.Contains(res.Output, "Output truncated") {
		t.Fatalf("expected truncated output with the capture note, got isError=%v output=%.200s", res.IsError, res.Output)
	}
}

func TestWriteAndEditKeepSymlinks(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(real, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	tools := NewRegistry(NewWriteTool(dir), NewEditTool(dir))
	if res := tools.Execute(context.Background(), "write", json.RawMessage(`{"path":"link.txt","content":"through link"}`)); res.IsError {
		t.Fatalf("write through symlink: %+v", res)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected the symlink to stay a symlink, got %v err=%v", info.Mode(), err)
	}
	if data, err := os.ReadFile(real); err != nil || string(data) != "through link" {
		t.Fatalf("expected the symlink target to be updated, got %q err=%v", data, err)
	}
}
