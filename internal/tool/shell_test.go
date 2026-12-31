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
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/runner"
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

type fakeRunner struct {
	info runner.Info
	run  func(ctx context.Context, req runner.Request) runner.Outcome
}

func (r *fakeRunner) Info() runner.Info {
	if r.info.ID == "" {
		return runner.Info{ID: "fake", CommandHint: "fake"}
	}
	return r.info
}

func (r *fakeRunner) Run(ctx context.Context, req runner.Request) runner.Outcome {
	if r.run == nil {
		return runner.Outcome{}
	}
	return r.run(ctx, req)
}

func writeOutput(req runner.Request, stdout, stderr string) {
	if stdout != "" {
		_, _ = io.WriteString(req.Stdout, stdout)
	}
	if stderr != "" {
		_, _ = io.WriteString(req.Stderr, stderr)
	}
}

func shellOptions(workdir, spillDir string) ShellOptions {
	return ShellOptions{
		Workdir:           workdir,
		SpillDir:          spillDir,
		DefaultTimeoutSec: func() int { return 120 },
		MaxTimeoutSec:     func() int { return 600 },
	}
}

func newShellTool(t *testing.T, opts ShellOptions) *shellTool {
	t.Helper()
	st, err := NewShellToolWithOptions(opts)
	if err != nil {
		t.Fatalf("NewShellToolWithOptions: %v", err)
	}
	return st.(*shellTool)
}

func shellArgsJSON(t *testing.T, fields map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func runShell(t *testing.T, opts ShellOptions, ctx context.Context, r runner.Runner, fields map[string]any) Result {
	t.Helper()
	return newShellTool(t, opts).Execute(WithRunner(ctx, r), shellArgsJSON(t, fields))
}

func numberedLines(count int) string {
	var b strings.Builder
	for i := 1; i <= count; i++ {
		_, _ = fmt.Fprintf(&b, "line-%04d-0123456789abcdef0123456789\n", i)
	}
	return b.String()
}

func intPtr(v int) *int {
	return &v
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

func TestNewShellToolWithOptionsRequiresOnlyTheTimeoutGetters(t *testing.T) {
	seconds := func(v int) func() int { return func() int { return v } }
	for _, tc := range []struct {
		name   string
		opts   ShellOptions
		wantIn string
	}{
		{name: "missing default", opts: ShellOptions{MaxTimeoutSec: seconds(600)}, wantIn: "shell tool: default_timeout_sec getter is required"},
		{name: "missing max", opts: ShellOptions{DefaultTimeoutSec: seconds(120)}, wantIn: "shell tool: max_timeout_sec getter is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := NewShellToolWithOptions(tc.opts)
			if err == nil || st != nil || !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("expected a construction error naming the missing getter, got tool=%v err=%v", st, err)
			}
		})
	}

	if st, err := NewShellToolWithOptions(ShellOptions{DefaultTimeoutSec: seconds(0), MaxTimeoutSec: seconds(-1)}); err != nil || st == nil {
		t.Fatalf("the store owns the shell timeout numbers, so the tool must not validate them again: tool=%v err=%v", st, err)
	}
	st := newShellTool(t, shellOptions("", ""))
	if defaultTimeout, maxTimeout := st.timeouts(); defaultTimeout != 120 || maxTimeout != 600 {
		t.Fatalf("the tool must read its timeouts from the getters, got default=%d max=%d", defaultTimeout, maxTimeout)
	}
}

func TestShellSpecNameAndDescription(t *testing.T) {
	spec := newShellTool(t, shellOptions("", "")).Spec()
	if spec.Name != "shell" {
		t.Fatalf("shell tool spec name = %q, want shell", spec.Name)
	}
	if strings.Contains(spec.Description, "sh -c") {
		t.Fatalf("shell tool description must not hardcode sh -c: %q", spec.Description)
	}
	if !strings.Contains(spec.Description, "Execute a shell command in the working directory") {
		t.Fatalf("unexpected shell tool description: %q", spec.Description)
	}
}

func TestShellExecuteWithoutRunnerReturnsConfigurationError(t *testing.T) {
	st := newShellTool(t, shellOptions(t.TempDir(), ""))
	raw := shellArgsJSON(t, map[string]any{"command": "echo hi"})
	for name, ctx := range map[string]context.Context{
		"missing runner": context.Background(),
		"nil runner":     WithRunner(context.Background(), nil),
	} {
		t.Run(name, func(t *testing.T) {
			res := st.Execute(ctx, raw)
			if !res.IsError || res.Output != "shell runner is not configured" {
				t.Fatalf("expected missing runner error, got %+v", res)
			}
		})
	}
}

func TestShellExecuteBuildsRunnerRequest(t *testing.T) {
	dir := t.TempDir()
	var got runner.Request
	r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
		got = req
		writeOutput(req, "out\n", "err\n")
		return runner.Outcome{}
	}}
	res := runShell(t, shellOptions(dir, ""), context.Background(), r, map[string]any{"command": "echo out; echo err >&2"})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Output)
	}
	if got.Command != "echo out; echo err >&2" || got.Dir != dir {
		t.Fatalf("unexpected runner request: command=%q dir=%q", got.Command, got.Dir)
	}
	if got.Stdout == nil || got.Stderr == nil {
		t.Fatalf("runner request must carry both output writers")
	}
	if res.Output != "out\nerr" {
		t.Fatalf("stdout and stderr must be combined into the result, got %q", res.Output)
	}
}

func TestShellExecuteTimeoutSelection(t *testing.T) {
	cases := []struct {
		name      string
		timeout   *int
		wantLimit time.Duration
	}{
		{name: "default", wantLimit: 120 * time.Second},
		{name: "explicit", timeout: intPtr(5), wantLimit: 5 * time.Second},
		{name: "clamped to max", timeout: intPtr(9999), wantLimit: 600 * time.Second},
		{name: "zero disables timeout", timeout: intPtr(0), wantLimit: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var deadline time.Time
			var hasDeadline bool
			r := &fakeRunner{run: func(ctx context.Context, _ runner.Request) runner.Outcome {
				deadline, hasDeadline = ctx.Deadline()
				return runner.Outcome{}
			}}
			fields := map[string]any{"command": "echo hi"}
			if tc.timeout != nil {
				fields["timeout"] = *tc.timeout
			}
			res := runShell(t, shellOptions("", ""), context.Background(), r, fields)
			if res.IsError {
				t.Fatalf("unexpected error: %s", res.Output)
			}
			if tc.wantLimit == 0 {
				if hasDeadline {
					t.Fatalf("timeout 0 must disable the command deadline, got %v", deadline)
				}
				return
			}
			if !hasDeadline {
				t.Fatalf("expected a command deadline near %v", tc.wantLimit)
			}
			remaining := time.Until(deadline)
			if remaining > tc.wantLimit+time.Second || remaining < tc.wantLimit-2*time.Second {
				t.Fatalf("command deadline in %v, want near %v", remaining, tc.wantLimit)
			}
		})
	}
}

func TestShellExecuteMapsRunnerOutcome(t *testing.T) {
	cases := []struct {
		name      string
		outcome   runner.Outcome
		stdout    string
		stderr    string
		wantOut   string
		wantError bool
	}{
		{name: "success", stdout: "ok\n", wantOut: "ok"},
		{name: "success without output", wantOut: "(no output)"},
		{name: "combined stdout and stderr", stdout: "out\n", stderr: "err\n", wantOut: "out\nerr"},
		{name: "start error", outcome: runner.Outcome{StartErr: errors.New("boom")}, stdout: "ignored", wantOut: "failed to start command: boom", wantError: true},
		{name: "wait error", outcome: runner.Outcome{WaitErr: errors.New("wait failed")}, stdout: "partial\n", wantOut: "partial\n[Error: wait failed]", wantError: true},
		{name: "exit code", outcome: runner.Outcome{ExitCode: 7}, stdout: "boom\n", wantOut: "boom\n[Exit code: 7]", wantError: true},
		{name: "signal exit code", outcome: runner.Outcome{ExitCode: -1}, stdout: "signal\n", wantOut: "signal\n[Exit code: -1]", wantError: true},
		{name: "pipe held", outcome: runner.Outcome{PipeHeld: true}, stdout: "started\n", wantOut: "started\n[Background processes still hold the output pipe; output capture stopped]"},
		{name: "killed wins over pipe held", outcome: runner.Outcome{Killed: true, PipeHeld: true}, stdout: "partial\n", wantOut: "partial\n[Command cancelled]", wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
				writeOutput(req, tc.stdout, tc.stderr)
				return tc.outcome
			}}
			res := runShell(t, shellOptions("", ""), context.Background(), r, map[string]any{"command": "cmd"})
			if res.IsError != tc.wantError {
				t.Fatalf("IsError = %v, want %v (output %q)", res.IsError, tc.wantError, res.Output)
			}
			if res.Output != tc.wantOut {
				t.Fatalf("output = %q, want %q", res.Output, tc.wantOut)
			}
		})
	}
}

func TestShellExecuteReportsTimeoutAndCancellation(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		r := &fakeRunner{run: func(ctx context.Context, req runner.Request) runner.Outcome {
			<-ctx.Done()
			writeOutput(req, "partial\n", "")
			return runner.Outcome{Killed: true}
		}}
		res := runShell(t, shellOptions("", ""), ctx, r, map[string]any{"command": "sleep 7", "timeout": 7})
		if !res.IsError || res.Output != "partial\n[Command timed out after 7s]" {
			t.Fatalf("expected a timeout message, got %+v", res)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
			writeOutput(req, "partial\n", "")
			return runner.Outcome{Killed: true}
		}}
		res := runShell(t, shellOptions(t.TempDir(), ""), ctx, r, map[string]any{"command": "sleep 30", "timeout": 30})
		if !res.IsError || res.Output != "partial\n[Command cancelled]" {
			t.Fatalf("expected a cancellation error result, got %+v", res)
		}
	})
}

func TestShellExecuteStreamsLiveOutput(t *testing.T) {
	r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
		writeOutput(req, "first\n", "")
		time.Sleep(350 * time.Millisecond)
		writeOutput(req, "second\n", "")
		return runner.Outcome{}
	}}
	var mu sync.Mutex
	var firstChunkAt time.Time
	var combined strings.Builder
	ctx := WithOutputCallback(context.Background(), func(chunk string) {
		mu.Lock()
		if firstChunkAt.IsZero() && strings.Contains(chunk, "first") {
			firstChunkAt = time.Now()
		}
		combined.WriteString(chunk)
		mu.Unlock()
	})
	res := runShell(t, shellOptions(t.TempDir(), ""), ctx, r, map[string]any{"command": "echo first; sleep 0.35; echo second"})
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
		t.Fatalf("expected first chunk before command exit (firstAt=%v, end=%v)", firstAt, end)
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
	first := "A" + strings.Repeat("a", shellFlushThresholdByte-1)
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

func TestShellSpillFailureDoesNotAdvertiseAPartialFile(t *testing.T) {
	spillDir := t.TempDir()
	st := newShellTool(t, shellOptions(t.TempDir(), spillDir))
	st.newSpillFile = newFailingSpill(0)
	r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
		writeOutput(req, numberedLines(2500), "")
		return runner.Outcome{}
	}}
	res := st.Execute(WithRunner(context.Background(), r), shellArgsJSON(t, map[string]any{"command": "lines"}))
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

func TestShellReportsAFailedTailSaveForLineTruncatedOutput(t *testing.T) {
	spillDir := t.TempDir()
	st := newShellTool(t, shellOptions(t.TempDir(), spillDir))
	errNoSpillDir := errors.New("spill dir is read-only")
	st.newSpillFile = func(string) (spillWriter, error) { return nil, errNoSpillDir }
	r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
		writeOutput(req, strings.Repeat("y\n", 2501), "")
		return runner.Outcome{}
	}}
	res := st.Execute(WithRunner(context.Background(), r), shellArgsJSON(t, map[string]any{"command": "lines"}))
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
			st := newShellTool(t, shellOptions(t.TempDir(), spillDir))
			st.newSpillFile = tc.seam

			path, err := st.saveTail("a partial tail")
			if path != "" || !errors.Is(err, tc.wantErr) {
				t.Fatalf("a failed tail save must report no path and its error, got path=%q err=%v", path, err)
			}
			assertDirEntries(t, spillDir)
		})
	}
}

func TestPruneShellSpills(t *testing.T) {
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

		if err := PruneShellSpills(dir, 7*24*time.Hour); err != nil {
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
		if err := PruneShellSpills(filepath.Join(t.TempDir(), "missing"), 7*24*time.Hour); err != nil {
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
			if err := PruneShellSpills(dir, maxAge); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(oldFile); err != nil {
				t.Fatalf("expected maxAge %v to leave old spill file in place: %v", maxAge, err)
			}
		}
	})
}

func TestShellLineTruncatedOutputSavesTheCompleteTail(t *testing.T) {
	spillDir := t.TempDir()
	st := newShellTool(t, shellOptions(t.TempDir(), spillDir))
	r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
		writeOutput(req, strings.Repeat("y\n", 2501), "")
		return runner.Outcome{}
	}}
	res := st.Execute(WithRunner(context.Background(), r), shellArgsJSON(t, map[string]any{"command": "lines"}))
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

func TestShellSpillToTempFileOrCustomDir(t *testing.T) {
	output := numberedLines(2500)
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
			r := &fakeRunner{run: func(_ context.Context, req runner.Request) runner.Outcome {
				writeOutput(req, output, "")
				return runner.Outcome{}
			}}
			res := runShell(t, shellOptions(dir, spillDir), context.Background(), r, map[string]any{"command": "lines"})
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
