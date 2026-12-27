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
	"strings"
	"testing"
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

func TestNewBashToolWithOptionsRejectsMissingOrNonPositiveTimeouts(t *testing.T) {
	seconds := func(v int) func() int { return func() int { return v } }
	cases := []struct {
		name   string
		opts   BashOptions
		wantIn string
	}{
		{name: "missing default", opts: BashOptions{MaxTimeoutSec: seconds(600)}, wantIn: "default_timeout_sec"},
		{name: "missing max", opts: BashOptions{DefaultTimeoutSec: seconds(120)}, wantIn: "max_timeout_sec"},
		{name: "zero default", opts: BashOptions{DefaultTimeoutSec: seconds(0), MaxTimeoutSec: seconds(600)}, wantIn: "default_timeout_sec must be positive, got 0"},
		{name: "negative max", opts: BashOptions{DefaultTimeoutSec: seconds(120), MaxTimeoutSec: seconds(-1)}, wantIn: "max_timeout_sec must be positive, got -1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bt, err := NewBashToolWithOptions(tc.opts)
			if err == nil || bt != nil {
				t.Fatalf("expected a construction error instead of a tool with implicit timeouts, got tool=%v err=%v", bt, err)
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("expected the error to name the rejected option %q, got %v", tc.wantIn, err)
			}
		})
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
