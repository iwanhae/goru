//go:build unix

package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goru/internal/runner"
)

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

func TestWriteAndEditPreserveFileMode(t *testing.T) {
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
}

func TestToolsUseContextWorkdir(t *testing.T) {
	parent := t.TempDir()
	child := t.TempDir()
	ctx := WithWorkdir(context.Background(), child)

	if res := NewWriteTool(parent).Execute(ctx, json.RawMessage(`{"path":"note.txt","content":"hello"}`)); res.IsError {
		t.Fatalf("write: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(child, "note.txt")); err != nil {
		t.Fatalf("write did not target context workdir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("write leaked into parent workdir: %v", err)
	}
	if res := NewReadTool(parent).Execute(ctx, json.RawMessage(`{"path":"note.txt"}`)); res.IsError || !strings.Contains(res.Output, "hello") {
		t.Fatalf("read: %+v", res)
	}
	if res := NewEditTool(parent).Execute(ctx, json.RawMessage(`{"path":"note.txt","old_text":"hello","new_text":"edited"}`)); res.IsError {
		t.Fatalf("edit: %+v", res)
	}
	if data, err := os.ReadFile(filepath.Join(child, "note.txt")); err != nil || string(data) != "edited" {
		t.Fatalf("edit did not target context workdir: %q err=%v", data, err)
	}

	shellDir := ""
	shellRunner := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
		shellDir = req.Dir
		return runner.Outcome{}
	}}
	if res := runShell(t, shellOptions(parent, t.TempDir()), ctx, shellRunner, map[string]any{"command": "echo hi"}); res.IsError {
		t.Fatalf("shell: %+v", res)
	}
	if shellDir != child {
		t.Fatalf("shell dir = %q, want context workdir %q", shellDir, child)
	}

	rgScript := filepath.Join(t.TempDir(), "fake-rg")
	if err := os.WriteFile(rgScript, []byte("#!/bin/sh\npwd > rg-marker\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if res := NewRGTool(parent, rgScript).Execute(ctx, json.RawMessage(`{"pattern":"needle"}`)); res.IsError {
		t.Fatalf("rg: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(child, "rg-marker")); err != nil {
		t.Fatalf("rg did not run in context workdir: %v", err)
	}
}
