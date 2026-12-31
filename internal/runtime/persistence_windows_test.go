//go:build windows

package runtime

import (
	"os"
	"syscall"
	"testing"
)

func injectSessionRemovalFailure(t *testing.T, h *harness, id string) func() {
	t.Helper()
	f, err := os.Open(h.sessionPath(id))
	if err != nil {
		t.Fatalf("open session file to block removal: %v", err)
	}
	return func() {
		if err := f.Close(); err != nil {
			t.Errorf("close session file: %v", err)
		}
	}
}

func injectSessionsDirUnreadable(t *testing.T, dir string) func() {
	t.Helper()
	path, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatalf("encode sessions dir: %v", err)
	}
	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("open sessions dir exclusively: %v", err)
	}
	return func() {
		if err := syscall.CloseHandle(handle); err != nil {
			t.Errorf("close sessions dir handle: %v", err)
		}
	}
}
