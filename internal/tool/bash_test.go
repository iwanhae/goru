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

var errSpillWriteFailed = errors.New("injected spill write failure")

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

func newFailingSpill(okWrites int) func(dir string) (spillWriter, error) {
	return func(dir string) (spillWriter, error) {
		f, err := os.CreateTemp(dir, spillFilePattern)
		if err != nil {
			return nil, err
		}
		return &failingSpill{file: f, okWrites: okWrites}, nil
	}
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

func TestSyncBufferDiscardsSpillFileAfterAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	buf := newSyncBuffer(context.Background(), dir, newFailingSpill(2))

	writeChunk(t, buf, bytes.Repeat([]byte("a"), defaultMaxBytes))
	assertDirEntries(t, dir)

	writeChunk(t, buf, []byte("b"))
	matches, err := filepath.Glob(filepath.Join(dir, spillFilePattern))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected one live spill file, got %v err=%v", matches, err)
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

	path, spillErr := buf.Close()
	if path != "" || !errors.Is(spillErr, errSpillWriteFailed) {
		t.Fatalf("a failed spill must report no path and its error, got path=%q err=%v", path, spillErr)
	}

	writeChunk(t, buf, []byte("d"))
	assertDirEntries(t, dir)
}

func TestBashSpillFailureDoesNotAdvertiseAPartialFile(t *testing.T) {
	spillDir := t.TempDir()
	bt := NewBashToolWithOptions(BashOptions{Workdir: t.TempDir(), SpillDir: spillDir}).(*bashTool)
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
	bt := NewBashToolWithOptions(BashOptions{Workdir: t.TempDir(), SpillDir: spillDir}).(*bashTool)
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

func TestBashLineTruncatedOutputSavesTheCompleteTail(t *testing.T) {
	spillDir := t.TempDir()
	bt := NewBashToolWithOptions(BashOptions{Workdir: t.TempDir(), SpillDir: spillDir})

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
