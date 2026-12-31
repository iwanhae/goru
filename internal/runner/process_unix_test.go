//go:build unix

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const unixTreeCommand = "echo $$ > shell.pid; sleep 30 & echo $! > child.pid; wait"

func waitForUnixPIDs(t *testing.T, dir string, names ...string) []int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		pids := make([]int, len(names))
		ok := true
		for i, name := range names {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				ok = false
				break
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				ok = false
				break
			}
			pids[i] = pid
		}
		if ok {
			return pids
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for pid files %v", names)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func unixAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func waitUnixDead(t *testing.T, pids ...int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		allDead := true
		for _, pid := range pids {
			if unixAlive(pid) {
				allDead = false
				break
			}
		}
		if allDead {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("processes still alive after termination: %v", pids)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestUnixTimeoutKillsProcessTree(t *testing.T) {
	r := detectedRunner(t, "bash")
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	out := r.Run(ctx, Request{Command: unixTreeCommand, Dir: dir})
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Run did not return promptly after timeout: %v", elapsed)
	}
	if out.StartErr != nil {
		t.Fatalf("StartErr = %v", out.StartErr)
	}
	if !out.Killed {
		t.Fatalf("outcome = %+v, want Killed true", out)
	}
	pids := waitForUnixPIDs(t, dir, "shell.pid", "child.pid")
	waitUnixDead(t, pids...)
}

func TestUnixCancelKillsProcessTree(t *testing.T) {
	r := detectedRunner(t, "bash")
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan Outcome, 1)
	go func() {
		result <- r.Run(ctx, Request{Command: unixTreeCommand, Dir: dir})
	}()
	pids := waitForUnixPIDs(t, dir, "shell.pid", "child.pid")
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
	waitUnixDead(t, pids...)
}
