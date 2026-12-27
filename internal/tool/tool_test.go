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
	if !res.IsError || !strings.Contains(res.Output, `unknown tool: "nonexistent_tool"`) {
		t.Fatalf("expected an unknown-tool error result, got %+v", res)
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

func TestBashTool(t *testing.T) {
	dir := t.TempDir()
	bt := newBashTool(t, bashOptions(dir, ""))

	res := bt.Execute(context.Background(), json.RawMessage(`{"command":"echo out; echo err >&2"}`))
	if res.IsError {
		t.Fatalf("unexpected bash error: %s", res.Output)
	}
	if !strings.Contains(res.Output, "out") || !strings.Contains(res.Output, "err") {
		t.Fatalf("unexpected bash output: %q", res.Output)
	}

	res = bt.Execute(context.Background(), json.RawMessage(`{"command":"echo boom; exit 7"}`))
	if !res.IsError || !strings.Contains(res.Output, "Exit code: 7") {
		t.Fatalf("expected exit code 7 error, got: %+v", res)
	}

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

func TestBashLiveOutputStreaming(t *testing.T) {
	dir := t.TempDir()
	bt := newBashTool(t, bashOptions(dir, ""))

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

func TestBashSpillToTempFileOrCustomDir(t *testing.T) {
	cmd := `awk 'BEGIN{for(i=1;i<=2500;i++) printf "line-%04d-0123456789abcdef0123456789\n", i}'`
	raw, _ := json.Marshal(map[string]any{"command": cmd})
	cases := []struct {
		name      string
		customDir bool
	}{
		{name: "default temp dir"},
		{name: "custom dir", customDir: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			spillDir := ""
			if tc.customDir {
				spillDir = t.TempDir()
			}
			bt := newBashTool(t, bashOptions(dir, spillDir))

			res := bt.Execute(context.Background(), raw)
			if res.IsError {
				t.Fatalf("unexpected error: %s", res.Output)
			}
			spillPath := parseSpillPath(t, res.Output)
			defer func() { _ = os.Remove(spillPath) }()

			wantDir := spillDir
			if wantDir == "" {
				wantDir = os.TempDir()
			}
			if filepath.Dir(spillPath) != filepath.Clean(wantDir) {
				t.Fatalf("spill dir = %q, want %q", filepath.Dir(spillPath), filepath.Clean(wantDir))
			}
			info, err := os.Stat(spillPath)
			if err != nil {
				t.Fatalf("stat spill file %s: %v", spillPath, err)
			}
			if info.Size() <= 60*1024 {
				t.Fatalf("expected spill file > 60KB, got %d bytes", info.Size())
			}
		})
	}
}

func TestBashUnlimitedTimeoutZero(t *testing.T) {
	dir := t.TempDir()
	bt := newBashTool(t, bashOptions(dir, ""))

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

func TestBashReturnsWhenBackgroundChildKeepsThePipeOpen(t *testing.T) {
	bt := newBashTool(t, bashOptions(t.TempDir(), ""))
	start := time.Now()
	res := bt.Execute(context.Background(), json.RawMessage(`{"command":"sleep 3 & echo started"}`))
	if elapsed := time.Since(start); elapsed > 2900*time.Millisecond {
		t.Fatalf("a background child must not block the tool: %v", elapsed)
	}
	if res.IsError || !strings.Contains(res.Output, "started") || !strings.Contains(res.Output, "Background processes still hold the output pipe") {
		t.Fatalf("unexpected result for a background child: %+v", res)
	}
}

func TestBashReturnsWhenChildEscapesTheProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is not available on PATH")
	}
	bt := newBashTool(t, bashOptions(t.TempDir(), ""))
	start := time.Now()
	res := bt.Execute(context.Background(), json.RawMessage(`{"command":"setsid sh -c 'sleep 8' & echo spawned","timeout":1}`))
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("a child that escapes the process group must not block the tool: %v", elapsed)
	}
	const pipeNote = "Background processes still hold the output pipe"
	ended := strings.Contains(res.Output, "timed out after 1s") || strings.Contains(res.Output, pipeNote)
	if !strings.Contains(res.Output, "spawned") || !ended {
		t.Fatalf("expected the command output plus an explicit ending note, got %+v", res)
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

func TestRGToolCancellationPreservesPartialOutput(t *testing.T) {
	workdir := t.TempDir()
	script := filepath.Join(t.TempDir(), "fake-rg")
	content := "#!/bin/sh\nprintf 'a.go:1:needle\\n'\ntouch ready\nexec sleep 30\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan Result, 1)
	go func() {
		done <- NewRGTool(workdir, script).Execute(ctx, json.RawMessage(`{"pattern":"needle"}`))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(workdir, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for fake rg to start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	start := time.Now()
	cancel()
	var res Result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling rg did not return promptly")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancelling rg took too long: %v", elapsed)
	}
	if !res.IsError || !strings.Contains(res.Output, "a.go:1:needle") || !strings.Contains(res.Output, "[Command cancelled]") {
		t.Fatalf("expected cancellation with partial output, got %+v", res)
	}
	if strings.Contains(res.Output, "signal: killed") {
		t.Fatalf("cancellation must not surface the killed-process error, got %q", res.Output)
	}
}

func TestWriteAndEditKeepFileModeAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "private.txt")
	if err := os.WriteFile(private, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	tools := NewRegistry(NewWriteTool(dir), NewEditTool(dir))
	if res := tools.Execute(context.Background(), "write", json.RawMessage(`{"path":"private.txt","content":"new"}`)); res.IsError {
		t.Fatalf("write: %+v", res)
	}
	if info, err := os.Stat(private); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected existing mode to be preserved, got %v err=%v", info.Mode().Perm(), err)
	}
	if res := tools.Execute(context.Background(), "edit", json.RawMessage(`{"path":"private.txt","old_text":"new","new_text":"edited"}`)); res.IsError {
		t.Fatalf("edit: %+v", res)
	}
	if info, err := os.Stat(private); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected edit to keep the mode, got %v err=%v", info.Mode().Perm(), err)
	}

	real := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(real, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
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
