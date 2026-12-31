//go:build unix

package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"goru/internal/runner"
)

func detectedPOSIXRunner(t *testing.T) runner.Runner {
	t.Helper()
	catalog := runner.Detect()
	for _, id := range []string{"bash", "sh"} {
		if r, err := catalog.Resolve(id); err == nil {
			return r
		}
	}
	t.Skip("no POSIX shell available")
	return nil
}

func waitForPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if parseErr == nil && pid > 0 {
				return pid
			}
			lastErr = parseErr
		} else {
			lastErr = err
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PID file %s: %v", path, lastErr)
	return 0
}

func waitForProcessGone(t *testing.T, label string, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s process %d is still alive after %v", label, pid, timeout)
}

func TestShellUnixTimeoutAndCancelKillProcessGroup(t *testing.T) {
	r := detectedPOSIXRunner(t)

	t.Run("timeout", func(t *testing.T) {
		dir := t.TempDir()
		st := newShellTool(t, shellOptions(dir, ""))
		ctx := WithRunner(context.Background(), r)
		res := st.Execute(ctx, json.RawMessage(`{"command":"echo $$ > shell.pid; sleep 30 & echo $! > child.pid; wait","timeout":1}`))
		if !res.IsError || !strings.Contains(strings.ToLower(res.Output), "timed out") {
			t.Fatalf("expected a timeout error result, got %+v", res)
		}
		shellPID := waitForPIDFile(t, filepath.Join(dir, "shell.pid"), time.Second)
		childPID := waitForPIDFile(t, filepath.Join(dir, "child.pid"), time.Second)
		waitForProcessGone(t, "timed-out shell", shellPID, 5*time.Second)
		waitForProcessGone(t, "timed-out child", childPID, 5*time.Second)
	})

	t.Run("cancel", func(t *testing.T) {
		dir := t.TempDir()
		st := newShellTool(t, shellOptions(dir, ""))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan Result, 1)
		go func() {
			runCtx := WithRunner(ctx, r)
			done <- st.Execute(runCtx, json.RawMessage(`{"command":"echo $$ > shell.pid; sleep 30 & echo $! > child.pid; touch ready; wait","timeout":30}`))
		}()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for the shell command to start")
			}
			time.Sleep(20 * time.Millisecond)
		}
		shellPID := waitForPIDFile(t, filepath.Join(dir, "shell.pid"), time.Second)
		childPID := waitForPIDFile(t, filepath.Join(dir, "child.pid"), time.Second)

		cancel()
		var res Result
		select {
		case res = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("cancelling shell did not return promptly")
		}
		if !res.IsError || !strings.Contains(res.Output, "Command cancelled") {
			t.Fatalf("expected a cancellation error result, got %+v", res)
		}
		waitForProcessGone(t, "cancelled shell", shellPID, 5*time.Second)
		waitForProcessGone(t, "cancelled child", childPID, 5*time.Second)
	})
}

func TestShellUnixReturnsWhenBackgroundChildKeepsThePipeOpen(t *testing.T) {
	r := detectedPOSIXRunner(t)
	st := newShellTool(t, shellOptions(t.TempDir(), ""))
	start := time.Now()
	res := st.Execute(WithRunner(context.Background(), r), json.RawMessage(`{"command":"sleep 3 & echo started"}`))
	if elapsed := time.Since(start); elapsed > 2900*time.Millisecond {
		t.Fatalf("a background child must not block the tool: %v", elapsed)
	}
	if res.IsError || !strings.Contains(res.Output, "started") || !strings.Contains(res.Output, "Background processes still hold the output pipe") {
		t.Fatalf("unexpected result for a background child: %+v", res)
	}
}

func TestShellUnixReturnsWhenChildEscapesTheProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is not available on PATH")
	}
	r := detectedPOSIXRunner(t)
	st := newShellTool(t, shellOptions(t.TempDir(), ""))
	start := time.Now()
	res := st.Execute(WithRunner(context.Background(), r), json.RawMessage(`{"command":"setsid sh -c 'sleep 8' & echo spawned","timeout":1}`))
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("a child that escapes the process group must not block the tool: %v", elapsed)
	}
	const pipeNote = "Background processes still hold the output pipe"
	ended := strings.Contains(res.Output, "timed out after 1s") || strings.Contains(res.Output, pipeNote)
	if !strings.Contains(res.Output, "spawned") || !ended {
		t.Fatalf("expected the command output plus an explicit ending note, got %+v", res)
	}
}
