package tool

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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

func inodeOf(t *testing.T, info os.FileInfo) uint64 {
	t.Helper()
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("expected a *syscall.Stat_t from Stat, got %T", info.Sys())
	}
	return stat.Ino
}

func withUmask(t *testing.T, mask int) {
	t.Helper()
	previous := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(previous) })
}

func TestOpenTempFileCreatesTheFileOnceWithTheUmaskAppliedMode(t *testing.T) {
	withUmask(t, 0o027)

	cases := []struct {
		name      string
		perm      os.FileMode
		exactMode bool
		want      os.FileMode
	}{
		{name: "fresh target", perm: 0o664, exactMode: false, want: 0o640},
		{name: "existing target", perm: 0o664, exactMode: true, want: 0o664},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path, handle, err := openTempFile(dir, "notes.txt", tc.perm, tc.exactMode, rand.Text)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = handle.Close() })

			name := filepath.Base(path)
			if filepath.Dir(path) != dir || !strings.HasPrefix(name, ".notes.txt.") || !strings.HasSuffix(name, ".tmp") {
				t.Fatalf("unexpected temp path %q", path)
			}

			viaPath, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			viaHandle, err := handle.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if viaPath.Mode().Perm() != tc.want {
				t.Fatalf("temp file mode = %o, want %o (perm %o under umask 027)", viaPath.Mode().Perm(), tc.want, tc.perm)
			}
			if inodeOf(t, viaPath) != inodeOf(t, viaHandle) {
				t.Fatalf("the handle must point at %s instead of a re-created file", path)
			}

			if _, err := handle.Write([]byte("payload")); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "payload" {
				t.Fatalf("expected %s to receive what the handle wrote, got %q err=%v", path, data, err)
			}
			assertDirEntries(t, dir, name)
		})
	}
}

func TestWriteToolFreshFileHonoursUmask(t *testing.T) {
	cases := []struct {
		name string
		mask int
		want os.FileMode
	}{
		{name: "umask 077", mask: 0o077, want: 0o600},
		{name: "umask 002", mask: 0o002, want: 0o644},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withUmask(t, tc.mask)

			dir := t.TempDir()
			res := NewWriteTool(dir).Execute(context.Background(), json.RawMessage(`{"path":"fresh.txt","content":"fresh"}`))
			if res.IsError {
				t.Fatalf("write: %+v", res)
			}
			reference := filepath.Join(dir, "reference.txt")
			if err := os.WriteFile(reference, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}

			fresh, err := os.Stat(filepath.Join(dir, "fresh.txt"))
			if err != nil {
				t.Fatal(err)
			}
			referenceInfo, err := os.Stat(reference)
			if err != nil {
				t.Fatal(err)
			}
			if fresh.Mode().Perm() != tc.want || fresh.Mode().Perm() != referenceInfo.Mode().Perm() {
				t.Fatalf("a fresh file must get 0o644 masked by umask %03o like os.WriteFile, got %o (want %o, reference %o)",
					tc.mask, fresh.Mode().Perm(), tc.want, referenceInfo.Mode().Perm())
			}
			assertDirEntries(t, dir, "fresh.txt", "reference.txt")
		})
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
