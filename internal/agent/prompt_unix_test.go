//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadBoundedFileRejectsNonRegularFilesWithoutReading(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "instruction.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	paths := []string{fifo}
	if _, err := os.Stat("/dev/zero"); err == nil {
		link := filepath.Join(dir, "instruction.zero")
		if err := os.Symlink("/dev/zero", link); err == nil {
			paths = append(paths, link)
		}
	}
	for _, path := range paths {
		done := make(chan struct{})
		var content string
		var ok bool
		go func() {
			content, ok = readBoundedFile(path)
			close(done)
		}()
		select {
		case <-done:
			if ok || content != "" {
				t.Fatalf("expected %s to be rejected as a non-regular file, got ok=%v content=%q", path, ok, content)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("readBoundedFile blocked reading non-regular file %s", path)
		}
	}
}
