//go:build windows

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var procGetExitCodeProcess = kernel32.NewProc("GetExitCodeProcess")

func windowsAlive(pid uint32) bool {
	handle, err := syscall.OpenProcess(0x1000, false, pid)
	if err != nil {
		return false
	}
	defer func() {
		_ = syscall.CloseHandle(handle)
	}()
	var code uint32
	r1, _, _ := procGetExitCodeProcess.Call(uintptr(handle), uintptr(unsafe.Pointer(&code)))
	if r1 == 0 {
		return false
	}
	return code == 259
}

func waitForWindowsPID(t *testing.T, path string) uint32 {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 32)
			if parseErr == nil && pid != 0 {
				return uint32(pid)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for pid file %s", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitWindowsDead(t *testing.T, pid uint32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if !windowsAlive(pid) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still alive after termination", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func windowsPingTreeScript() string {
	return `$p = Start-Process -FilePath ping.exe -ArgumentList '-n','60','127.0.0.1' -PassThru -WindowStyle Hidden; [IO.File]::WriteAllText('child.pid', [string]$p.Id); Wait-Process -Id $p.Id`
}

func runWindowsCancelTree(t *testing.T, r Runner, command string) {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan Outcome, 1)
	go func() {
		result <- r.Run(ctx, Request{Command: command, Dir: dir})
	}()
	pid := waitForWindowsPID(t, filepath.Join(dir, "child.pid"))
	cancel()
	var out Outcome
	select {
	case out = <-result:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if out.StartErr != nil {
		t.Fatalf("StartErr = %v", out.StartErr)
	}
	if !out.Killed {
		t.Fatalf("outcome = %+v, want Killed true", out)
	}
	waitWindowsDead(t, pid)
}

func runWindowsTimeoutTree(t *testing.T, r Runner, command string) {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	out := r.Run(ctx, Request{Command: command, Dir: dir})
	if elapsed := time.Since(start); elapsed > 7*time.Second {
		t.Errorf("Run did not return promptly after timeout: %v", elapsed)
	}
	if out.StartErr != nil {
		t.Fatalf("StartErr = %v", out.StartErr)
	}
	if !out.Killed {
		t.Fatalf("outcome = %+v, want Killed true", out)
	}
	pid := waitForWindowsPID(t, filepath.Join(dir, "child.pid"))
	waitWindowsDead(t, pid)
}

func TestWindowsCmdTreeTermination(t *testing.T) {
	r := detectedRunner(t, "cmd")
	if _, err := exec.LookPath("powershell"); err != nil {
		t.Skipf("powershell is required to observe the cmd child tree: %v", err)
	}
	command := `powershell -NoProfile -NonInteractive -Command "` + windowsPingTreeScript() + `"`
	t.Run("cancel", func(t *testing.T) {
		runWindowsCancelTree(t, r, command)
	})
	t.Run("timeout", func(t *testing.T) {
		runWindowsTimeoutTree(t, r, command)
	})
}

func TestWindowsPowershellTreeTermination(t *testing.T) {
	r := detectedRunner(t, "powershell")
	command := windowsPingTreeScript()
	t.Run("cancel", func(t *testing.T) {
		runWindowsCancelTree(t, r, command)
	})
	t.Run("timeout", func(t *testing.T) {
		runWindowsTimeoutTree(t, r, command)
	})
}
