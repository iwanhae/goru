package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

	out, trunc, shown, total := TruncateHead(input, 3, 1024)
	if !trunc || shown != 3 || total != 10 {
		t.Fatalf("TruncateHead lines: trunc=%v shown=%d total=%d", trunc, shown, total)
	}
	if out != "line-1\nline-2\nline-3" {
		t.Fatalf("unexpected head output: %q", out)
	}

	out, trunc, kept, total := TruncateTail(input, 3, 1024)
	if !trunc || kept != 3 || total != 10 {
		t.Fatalf("TruncateTail lines: trunc=%v kept=%d total=%d", trunc, kept, total)
	}
	if out != "line-8\nline-9\nline-10" {
		t.Fatalf("unexpected tail output: %q", out)
	}

	// UTF-8 boundary safety on single oversized line.
	korean := strings.Repeat("가나다라마", 10)
	head, trunc, _, _ := TruncateHead(korean, 10, 10)
	if !trunc || !utf8.ValidString(head) {
		t.Fatalf("TruncateHead produced invalid UTF-8: %q", head)
	}
	tail, trunc, _, _ := TruncateTail(korean, 10, 10)
	if !trunc || !utf8.ValidString(tail) {
		t.Fatalf("TruncateTail produced invalid UTF-8: %q", tail)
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

	// Paginated file read.
	res := rt.Execute(context.Background(), json.RawMessage(`{"path":"sample.txt","offset":2,"limit":2}`))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}
	if !strings.Contains(res.Output, "2: b\n3: c") || !strings.Contains(res.Output, "Use offset=4 to continue") {
		t.Fatalf("unexpected read output:\n%s", res.Output)
	}

	// Directory listing.
	dirRes := rt.Execute(context.Background(), json.RawMessage(`{"path":"."}`))
	if dirRes.IsError {
		t.Fatalf("unexpected dir error: %s", dirRes.Output)
	}
	if !strings.Contains(dirRes.Output, "sample.txt") || !strings.Contains(dirRes.Output, "subdir/") {
		t.Fatalf("unexpected dir listing:\n%s", dirRes.Output)
	}

	// Missing file.
	miss := rt.Execute(context.Background(), json.RawMessage(`{"path":"missing.txt"}`))
	if !miss.IsError {
		t.Fatalf("expected error for missing file")
	}
}

func TestWriteAndEditTools(t *testing.T) {
	dir := t.TempDir()
	wt := NewWriteTool(dir)
	et := NewEditTool(dir)

	// Auto-create parent directory.
	res := wt.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","content":"foo bar foo"}`))
	if res.IsError {
		t.Fatalf("write failed: %s", res.Output)
	}

	// Ambiguous match without replace_all.
	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"foo","new_text":"baz"}`))
	if !res.IsError || !strings.Contains(res.Output, "matched 2 times") {
		t.Fatalf("expected ambiguous match error, got: %+v", res)
	}

	// Not found error.
	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"nope","new_text":"baz"}`))
	if !res.IsError {
		t.Fatalf("expected not found error")
	}

	// replace_all: true.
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

	// Unique single replacement.
	res = et.Execute(context.Background(), json.RawMessage(`{"path":"nested/dir/hello.txt","old_text":"bar","new_text":"qux"}`))
	if res.IsError {
		t.Fatalf("single edit failed: %s", res.Output)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "nested/dir/hello.txt"))
	if string(got) != "baz qux baz" {
		t.Fatalf("unexpected file content: %q", string(got))
	}
}

func TestBashTool(t *testing.T) {
	dir := t.TempDir()
	bt := NewBashTool(dir)

	// Combined stdout + stderr.
	res := bt.Execute(context.Background(), json.RawMessage(`{"command":"echo out; echo err >&2"}`))
	if res.IsError {
		t.Fatalf("unexpected bash error: %s", res.Output)
	}
	if !strings.Contains(res.Output, "out") || !strings.Contains(res.Output, "err") {
		t.Fatalf("unexpected bash output: %q", res.Output)
	}

	// Non-zero exit code.
	res = bt.Execute(context.Background(), json.RawMessage(`{"command":"echo boom; exit 7"}`))
	if !res.IsError || !strings.Contains(res.Output, "Exit code: 7") {
		t.Fatalf("expected exit code 7 error, got: %+v", res)
	}

	// Timeout kills child process group promptly.
	start := time.Now()
	res = bt.Execute(context.Background(), json.RawMessage(`{"command":"sleep 30","timeout":1}`))
	elapsed := time.Since(start)
	if !res.IsError || !strings.Contains(res.Output, "timed out") {
		t.Fatalf("expected timeout error, got: %+v", res)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("bash timeout took too long to clean up: %v", elapsed)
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

	// Basic match with glob.
	res := rt.Execute(context.Background(), json.RawMessage(`{"pattern":"HelloWorld","glob":"*.go"}`))
	if res.IsError || !strings.Contains(res.Output, "a.go") || strings.Contains(res.Output, "b.txt") {
		t.Fatalf("unexpected rg glob result: %+v", res)
	}

	// Case-insensitive match.
	res = rt.Execute(context.Background(), json.RawMessage(`{"pattern":"helloworld","ignore_case":true}`))
	if res.IsError || !strings.Contains(res.Output, "a.go") || !strings.Contains(res.Output, "b.txt") {
		t.Fatalf("unexpected rg -i result: %+v", res)
	}

	// Literal match with regex metacharacters.
	res = rt.Execute(context.Background(), json.RawMessage(`{"pattern":"[test]","literal":true}`))
	if res.IsError || !strings.Contains(res.Output, "b.txt") {
		t.Fatalf("unexpected rg -F result: %+v", res)
	}

	// No match is NOT an error.
	res = rt.Execute(context.Background(), json.RawMessage(`{"pattern":"definitely_not_here_xyz"}`))
	if res.IsError || res.Output != "No matches found" {
		t.Fatalf("expected non-error No matches found, got: %+v", res)
	}
}

func TestBashLiveOutputStreaming(t *testing.T) {
	dir := t.TempDir()
	bt := NewBashTool(dir)

	var mu sync.Mutex
	var firstChunkAt time.Time
	var combined strings.Builder
	start := time.Now()

	ctx := WithOutputCallback(context.Background(), func(chunk string) {
		mu.Lock()
		if firstChunkAt.IsZero() && strings.Contains(chunk, "first") {
			firstChunkAt = time.Now()
		}
		combined.WriteString(chunk)
		mu.Unlock()
	})

	res := bt.Execute(ctx, json.RawMessage(`{"command":"echo first; sleep 0.35; echo second"}`))
	end := time.Now()
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}

	mu.Lock()
	got := combined.String()
	firstAt := firstChunkAt
	mu.Unlock()

	if !strings.Contains(got, "first") || !strings.Contains(got, "second") {
		t.Fatalf("expected streamed output to contain first and second, got %q", got)
	}
	if firstAt.IsZero() {
		t.Fatalf("expected callback to observe 'first' chunk")
	}
	if end.Sub(firstAt) < 100*time.Millisecond {
		t.Fatalf("expected first chunk before command exit (firstAt=%v, end=%v)", firstAt.Sub(start), end.Sub(start))
	}
}

func TestBashSpillToTempFile(t *testing.T) {
	dir := t.TempDir()
	bt := NewBashTool(dir)

	cmd := `awk 'BEGIN{for(i=1;i<=2500;i++) printf "line-%04d-0123456789abcdef0123456789\n", i}'`
	raw, _ := json.Marshal(map[string]any{"command": cmd})
	res := bt.Execute(context.Background(), raw)
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}

	const marker = "Full output saved to "
	idx := strings.Index(res.Output, marker)
	if idx < 0 {
		t.Fatalf("expected spill notice %q in output:\n%s", marker, res.Output[:min(len(res.Output), 200)])
	}
	rest := res.Output[idx+len(marker):]
	endIdx := strings.Index(rest, "]")
	if endIdx < 0 {
		t.Fatalf("could not parse spill path from %q", rest)
	}
	spillPath := rest[:endIdx]
	defer os.Remove(spillPath)

	info, err := os.Stat(spillPath)
	if err != nil {
		t.Fatalf("stat spill file %s: %v", spillPath, err)
	}
	if info.Size() <= 60*1024 {
		t.Fatalf("expected spill file > 60KB, got %d bytes", info.Size())
	}
}

func TestBashUnlimitedTimeoutZero(t *testing.T) {
	dir := t.TempDir()
	bt := NewBashTool(dir)

	res := bt.Execute(context.Background(), json.RawMessage(`{"command":"echo zero-ok","timeout":0}`))
	if res.IsError || !strings.Contains(res.Output, "zero-ok") {
		t.Fatalf("expected timeout=0 command to succeed, got: %+v", res)
	}
}

func TestRGToolLongLineTruncation(t *testing.T) {
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("rg not installed on PATH")
	}

	dir := t.TempDir()
	// Place Korean multi-byte characters around the 1000-byte boundary to verify UTF-8 safety.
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

func TestBashSpillToCustomDir(t *testing.T) {
	dir := t.TempDir()
	spillDir := t.TempDir()
	bt := NewBashToolWithOptions(BashOptions{
		Workdir:  dir,
		SpillDir: spillDir,
	})

	cmd := `awk 'BEGIN{for(i=1;i<=2500;i++) printf "line-%04d-0123456789abcdef0123456789\n", i}'`
	raw, _ := json.Marshal(map[string]any{"command": cmd})
	res := bt.Execute(context.Background(), raw)
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}

	const marker = "Full output saved to "
	idx := strings.Index(res.Output, marker)
	if idx < 0 {
		t.Fatalf("expected spill notice in output")
	}
	rest := res.Output[idx+len(marker):]
	endIdx := strings.Index(rest, "]")
	if endIdx < 0 {
		t.Fatalf("could not parse spill path from %q", rest)
	}
	spillPath := rest[:endIdx]
	if filepath.Dir(spillPath) != spillDir {
		t.Fatalf("spill dir = %q, want %q", filepath.Dir(spillPath), spillDir)
	}
	if _, err := os.Stat(spillPath); err != nil {
		t.Fatalf("expected spill file to exist: %v", err)
	}
}
