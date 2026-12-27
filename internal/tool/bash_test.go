package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	errSpillWriteFailed = errors.New("injected spill write failure")
	errSpillCloseFailed = errors.New("injected spill close failure")
)

type failingSpill struct {
	file     *os.File
	okWrites int
	writes   int
}

func (s *failingSpill) Write(p []byte) (int, error) {
	s.writes++
	if s.writes > s.okWrites {
		return 0, errSpillWriteFailed
	}
	return s.file.Write(p)
}

func (s *failingSpill) Close() error { return s.file.Close() }
func (s *failingSpill) Name() string { return s.file.Name() }

type closeFailingSpill struct {
	spillWriter
}

func (s closeFailingSpill) Close() error {
	_ = s.spillWriter.Close()
	return errSpillCloseFailed
}

func newFailingSpill(okWrites int) func(dir string) (spillWriter, error) {
	return func(dir string) (spillWriter, error) {
		f, err := os.CreateTemp(dir, spillFilePattern)
		if err != nil {
			return nil, err
		}
		return &failingSpill{file: f, okWrites: okWrites}, nil
	}
}

func newCloseFailingSpill(dir string) (spillWriter, error) {
	f, err := os.CreateTemp(dir, spillFilePattern)
	if err != nil {
		return nil, err
	}
	return closeFailingSpill{f}, nil
}

func bashOptions(workdir, spillDir string) BashOptions {
	return BashOptions{
		Workdir:           workdir,
		SpillDir:          spillDir,
		DefaultTimeoutSec: func() int { return 120 },
		MaxTimeoutSec:     func() int { return 600 },
	}
}

func newBashTool(t *testing.T, opts BashOptions) *bashTool {
	t.Helper()
	bt, err := NewBashToolWithOptions(opts)
	if err != nil {
		t.Fatalf("NewBashToolWithOptions: %v", err)
	}
	return bt.(*bashTool)
}

func parseSpillPath(t *testing.T, output string) string {
	t.Helper()
	const marker = "Full output saved to "
	idx := strings.Index(output, marker)
	if idx < 0 {
		t.Fatalf("expected spill notice %q in output:\n%.300s", marker, output)
	}
	rest := output[idx+len(marker):]
	endIdx := strings.Index(rest, "]")
	if endIdx < 0 {
		t.Fatalf("could not parse spill path from %q", rest)
	}
	return rest[:endIdx]
}

func writeChunk(t *testing.T, buf *syncBuffer, p []byte) {
	t.Helper()
	if _, err := buf.Write(p); err != nil {
		t.Fatal(err)
	}
}

func spillFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, spillFilePattern))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestNewBashToolWithOptionsRequiresOnlyTheTimeoutGetters(t *testing.T) {
	seconds := func(v int) func() int { return func() int { return v } }
	for _, tc := range []struct {
		name   string
		opts   BashOptions
		wantIn string
	}{
		{name: "missing default", opts: BashOptions{MaxTimeoutSec: seconds(600)}, wantIn: "default_timeout_sec getter is required"},
		{name: "missing max", opts: BashOptions{DefaultTimeoutSec: seconds(120)}, wantIn: "max_timeout_sec getter is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bt, err := NewBashToolWithOptions(tc.opts)
			if err == nil || bt != nil || !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("expected a construction error naming the missing getter, got tool=%v err=%v", bt, err)
			}
		})
	}

	if bt, err := NewBashToolWithOptions(BashOptions{DefaultTimeoutSec: seconds(0), MaxTimeoutSec: seconds(-1)}); err != nil || bt == nil {
		t.Fatalf("the store owns the bash timeout numbers, so the tool must not validate them again: tool=%v err=%v", bt, err)
	}
	bt := newBashTool(t, bashOptions("", ""))
	if defaultTimeout, maxTimeout := bt.timeouts(); defaultTimeout != 120 || maxTimeout != 600 {
		t.Fatalf("the tool must read its timeouts from the getters, got default=%d max=%d", defaultTimeout, maxTimeout)
	}
}

func TestSyncBufferDiscardsSpillFileAfterAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	buf := newSyncBuffer(context.Background(), dir, newFailingSpill(2))

	writeChunk(t, buf, bytes.Repeat([]byte("a"), defaultMaxBytes))
	assertDirEntries(t, dir)

	writeChunk(t, buf, []byte("b"))
	matches := spillFiles(t, dir)
	if len(matches) != 1 {
		t.Fatalf("expected one live spill file, got %v", matches)
	}
	info, err := os.Stat(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != defaultMaxBytes+1 {
		t.Fatalf("expected the spill file to hold the tail and the new chunk, got %d bytes", info.Size())
	}

	writeChunk(t, buf, []byte("c"))
	assertDirEntries(t, dir)

	path, spillErr := buf.close()
	if path != "" || !errors.Is(spillErr, errSpillWriteFailed) {
		t.Fatalf("a failed spill must report no path and its error, got path=%q err=%v", path, spillErr)
	}

	writeChunk(t, buf, []byte("d"))
	assertDirEntries(t, dir)
}

func TestSyncBufferDiscardsTheSpillFileWhenClosingItFails(t *testing.T) {
	dir := t.TempDir()
	buf := newSyncBuffer(context.Background(), dir, newCloseFailingSpill)

	writeChunk(t, buf, bytes.Repeat([]byte("a"), defaultMaxBytes+1))
	if matches := spillFiles(t, dir); len(matches) != 1 {
		t.Fatalf("expected the live spill file before closing, got %v", matches)
	}

	path, spillErr := buf.close()
	if path != "" || !errors.Is(spillErr, errSpillCloseFailed) {
		t.Fatalf("a failed close must report no path and its error, got path=%q err=%v", path, spillErr)
	}
	assertDirEntries(t, dir)
}

func TestSyncBufferSerializesLiveOutputInOrder(t *testing.T) {
	var mu sync.Mutex
	var emissions []string
	active := 0
	concurrent := false
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})

	ctx := WithOutputCallback(context.Background(), func(chunk string) {
		mu.Lock()
		active++
		if active > 1 {
			concurrent = true
		}
		mu.Unlock()
		if strings.HasPrefix(chunk, "A") {
			close(firstEntered)
			<-releaseFirst
		}
		mu.Lock()
		emissions = append(emissions, chunk)
		active--
		mu.Unlock()
	})
	buf := newSyncBuffer(ctx, t.TempDir(), createSpillFile)
	first := "A" + strings.Repeat("a", bashFlushThresholdByte-1)
	writeErr := make(chan error, 1)
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_, err := buf.Write([]byte(first))
		writeErr <- err
	}()
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("first chunk was never emitted")
	}
	writeChunk(t, buf, []byte("B"))
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		buf.flush(true)
	}()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	gotConcurrent := concurrent
	gotEmissions := len(emissions)
	mu.Unlock()
	if gotConcurrent || gotEmissions != 0 {
		t.Fatalf("a second emission must wait for the first callback: concurrent=%v emissions=%d", gotConcurrent, gotEmissions)
	}
	close(releaseFirst)
	select {
	case <-writeDone:
		if err := <-writeErr; err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first write did not return after releasing the callback")
	}
	select {
	case <-flushDone:
	case <-time.After(2 * time.Second):
		t.Fatal("flush did not return after releasing the callback")
	}
	mu.Lock()
	defer mu.Unlock()
	if concurrent {
		t.Fatal("output callbacks ran concurrently")
	}
	if got, want := strings.Join(emissions, ""), first+"B"; got != want {
		t.Fatalf("emitted output = %q, want %q", got, want)
	}
}

func TestBashSpillFailureDoesNotAdvertiseAPartialFile(t *testing.T) {
	spillDir := t.TempDir()
	bt := newBashTool(t, bashOptions(t.TempDir(), spillDir))
	bt.newSpillFile = newFailingSpill(1)

	cmd := `awk 'BEGIN{for(i=1;i<=2500;i++) printf "line-%04d-0123456789abcdef0123456789\n", i}'`
	raw, err := json.Marshal(map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	res := bt.Execute(context.Background(), raw)
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}
	if !strings.Contains(res.Output, "[Output truncated;") || strings.Contains(res.Output, "saved to") {
		t.Fatalf("the notice must carry no path after a spill failure, got:\n%.300s", res.Output)
	}
	notice := regexp.MustCompile(`^\[Output truncated; showing last \d+ lines of 2500\.\] \(saving the full output failed: injected spill write failure\)\n`)
	if !notice.MatchString(res.Output) {
		t.Fatalf("the notice must state why no file exists, got:\n%.300s", res.Output)
	}
	if !strings.Contains(res.Output, "line-2500-") {
		t.Fatalf("the tail must still be reported, got:\n%.300s", res.Output)
	}
	assertDirEntries(t, spillDir)
}

func TestBashReportsAFailedTailSaveForLineTruncatedOutput(t *testing.T) {
	spillDir := t.TempDir()
	bt := newBashTool(t, bashOptions(t.TempDir(), spillDir))
	errNoSpillDir := errors.New("spill dir is read-only")
	bt.newSpillFile = func(string) (spillWriter, error) { return nil, errNoSpillDir }

	raw, err := json.Marshal(map[string]any{"command": "yes | head -2501"})
	if err != nil {
		t.Fatal(err)
	}
	res := bt.Execute(context.Background(), raw)
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}
	want := fmt.Sprintf("[Output truncated; showing last %d lines of 2501.] (saving the full output failed: %v)", defaultMaxLines, errNoSpillDir)
	if !strings.HasPrefix(res.Output, want+"\ny\n") {
		t.Fatalf("a line-truncated output whose tail cannot be saved must say so, got:\n%.300s\nwant prefix %q", res.Output, want)
	}
	assertDirEntries(t, spillDir)
}

func TestSaveTailLeavesNoFileBehindWhenItFails(t *testing.T) {
	cases := []struct {
		name    string
		seam    func(dir string) (spillWriter, error)
		wantErr error
	}{
		{name: "write fails", seam: newFailingSpill(0), wantErr: errSpillWriteFailed},
		{name: "close fails", seam: newCloseFailingSpill, wantErr: errSpillCloseFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spillDir := t.TempDir()
			bt := newBashTool(t, bashOptions(t.TempDir(), spillDir))
			bt.newSpillFile = tc.seam

			path, err := bt.saveTail("a partial tail")
			if path != "" || !errors.Is(err, tc.wantErr) {
				t.Fatalf("a failed tail save must report no path and its error, got path=%q err=%v", path, err)
			}
			assertDirEntries(t, spillDir)
		})
	}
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

func TestBashTimeoutAndCancelKillProcessGroup(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		dir := t.TempDir()
		bt := newBashTool(t, bashOptions(dir, ""))
		res := bt.Execute(context.Background(), json.RawMessage(`{"command":"echo $$ > shell.pid; sleep 30 & echo $! > child.pid; wait","timeout":1}`))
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
		bt := newBashTool(t, bashOptions(dir, ""))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan Result, 1)
		go func() {
			done <- bt.Execute(ctx, json.RawMessage(`{"command":"echo $$ > shell.pid; sleep 30 & echo $! > child.pid; touch ready; wait","timeout":30}`))
		}()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for the bash command to start")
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
			t.Fatal("cancelling bash did not return promptly")
		}
		if !res.IsError || !strings.Contains(res.Output, "Command cancelled") {
			t.Fatalf("expected a cancellation error result, got %+v", res)
		}
		waitForProcessGone(t, "cancelled shell", shellPID, 5*time.Second)
		waitForProcessGone(t, "cancelled child", childPID, 5*time.Second)
	})
}

func TestPruneBashSpills(t *testing.T) {
	oldName := strings.Replace(spillFilePattern, "*", "old", 1)
	newName := strings.Replace(spillFilePattern, "*", "new", 1)
	dirName := strings.Replace(spillFilePattern, "*", "dir", 1)

	t.Run("removes only old spill files", func(t *testing.T) {
		dir := t.TempDir()
		oldFile := filepath.Join(dir, oldName)
		newFile := filepath.Join(dir, newName)
		otherFile := filepath.Join(dir, "keep-me.txt")
		oldDir := filepath.Join(dir, dirName)
		for _, p := range []string{oldFile, newFile, otherFile} {
			if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(oldDir, 0o700); err != nil {
			t.Fatal(err)
		}
		oldTime := time.Now().Add(-10 * 24 * time.Hour)
		for _, p := range []string{oldFile, otherFile, oldDir} {
			if err := os.Chtimes(p, oldTime, oldTime); err != nil {
				t.Fatal(err)
			}
		}

		if err := PruneBashSpills(dir, 7*24*time.Hour); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
			t.Fatalf("expected old spill file removed, stat err=%v", err)
		}
		if _, err := os.Stat(newFile); err != nil {
			t.Fatalf("expected new spill file retained: %v", err)
		}
		if _, err := os.Stat(otherFile); err != nil {
			t.Fatalf("expected non-spill file retained: %v", err)
		}
		if info, err := os.Stat(oldDir); err != nil || !info.IsDir() {
			t.Fatalf("expected spill-named directory retained: info=%v err=%v", info, err)
		}
	})

	t.Run("ignores a missing directory", func(t *testing.T) {
		if err := PruneBashSpills(filepath.Join(t.TempDir(), "missing"), 7*24*time.Hour); err != nil {
			t.Fatalf("expected a missing spill dir to be ignored, got %v", err)
		}
	})

	t.Run("non-positive max age is a no-op", func(t *testing.T) {
		dir := t.TempDir()
		oldFile := filepath.Join(dir, oldName)
		if err := os.WriteFile(oldFile, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTime := time.Now().Add(-10 * 24 * time.Hour)
		if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		for _, maxAge := range []time.Duration{0, -24 * time.Hour} {
			if err := PruneBashSpills(dir, maxAge); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(oldFile); err != nil {
				t.Fatalf("expected maxAge %v to leave old spill file in place: %v", maxAge, err)
			}
		}
	})
}

func TestBashLineTruncatedOutputSavesTheCompleteTail(t *testing.T) {
	spillDir := t.TempDir()
	bt := newBashTool(t, bashOptions(t.TempDir(), spillDir))

	raw, err := json.Marshal(map[string]any{"command": "yes | head -2501"})
	if err != nil {
		t.Fatal(err)
	}
	res := bt.Execute(context.Background(), raw)
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}

	spillPath := parseSpillPath(t, res.Output)
	if filepath.Dir(spillPath) != spillDir {
		t.Fatalf("spill dir = %q, want %q", filepath.Dir(spillPath), spillDir)
	}
	data, err := os.ReadFile(spillPath)
	if err != nil || strings.Count(string(data), "\n") != 2501 {
		t.Fatalf("expected the saved output to hold all 2501 lines, got %d lines err=%v", strings.Count(string(data), "\n"), err)
	}
}
