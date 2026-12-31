//go:build unix

package runtime

import (
	"os"
	"testing"
)

func injectSessionRemovalFailure(t *testing.T, h *harness, _ string) func() {
	t.Helper()
	requireUnprivileged(t)
	if err := os.Chmod(h.st.SessionsDir(), 0o500); err != nil {
		t.Fatalf("chmod sessions dir: %v", err)
	}
	return func() {
		if err := os.Chmod(h.st.SessionsDir(), 0o700); err != nil {
			t.Errorf("restore sessions dir: %v", err)
		}
	}
}

func injectSessionsDirUnreadable(t *testing.T, dir string) func() {
	t.Helper()
	requireUnprivileged(t)
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatalf("chmod sessions dir: %v", err)
	}
	return func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Errorf("restore sessions dir: %v", err)
		}
	}
}
