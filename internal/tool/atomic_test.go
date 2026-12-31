package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func assertDirEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("expected %s to hold %v, got %v", dir, want, got)
	}
}

func TestWriteToolRefusesADanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "dangling.txt")
	missing := filepath.Join(dir, "missing-target.txt")
	if err := os.Symlink(missing, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	res := NewWriteTool(dir).Execute(context.Background(), json.RawMessage(`{"path":"dangling.txt","content":"must not replace the link"}`))
	if !res.IsError || !strings.Contains(res.Output, "dangling symlink") {
		t.Fatalf("expected a dangling symlink to be refused explicitly, got %+v", res)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected the dangling symlink to survive, got mode=%v err=%v", info, err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("expected the dangling target not to be created, stat err=%v", err)
	}
	assertDirEntries(t, dir, "dangling.txt")
}

func TestOpenTempFileSkipsAnOccupiedName(t *testing.T) {
	dir := t.TempDir()
	occupied := filepath.Join(dir, ".notes.txt.occupied.tmp")
	if err := os.WriteFile(occupied, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := []string{"occupied", "occupied", "free"}

	path, handle, err := openTempFile(dir, "notes.txt", 0o644, false, func() string {
		name := names[0]
		names = names[1:]
		return name
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })

	if path != filepath.Join(dir, ".notes.txt.free.tmp") {
		t.Fatalf("expected the third name to win, got %q", path)
	}
	data, err := os.ReadFile(occupied)
	if err != nil || string(data) != "x" {
		t.Fatalf("an occupied temp name must be skipped, not reused: %q err=%v", data, err)
	}
	assertDirEntries(t, dir, ".notes.txt.occupied.tmp", ".notes.txt.free.tmp")
}

func TestOpenTempFileFailsWhenEveryNameIsOccupied(t *testing.T) {
	dir := t.TempDir()
	occupied := filepath.Join(dir, ".notes.txt.occupied.tmp")
	if err := os.WriteFile(occupied, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	path, handle, err := openTempFile(dir, "notes.txt", 0o644, false, func() string { return "occupied" })
	if err == nil || path != "" || handle != nil {
		t.Fatalf("expected an explicit error after %d occupied names, got path=%q handle=%v err=%v", tempNameAttempts, path, handle, err)
	}
	assertDirEntries(t, dir, ".notes.txt.occupied.tmp")
}
