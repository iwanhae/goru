//go:build unix

package runner

import (
	"os/exec"
	"syscall"
	"time"
)

type processTree interface {
	terminate(done <-chan error) error
	close()
}

type unixProcessTree struct {
	pid int
}

func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachProcessTree(cmd *exec.Cmd) (processTree, error) {
	return &unixProcessTree{pid: cmd.Process.Pid}, nil
}

func (t *unixProcessTree) terminate(done <-chan error) error {
	_ = syscall.Kill(-t.pid, syscall.SIGTERM)
	select {
	case err := <-done:
		return err
	case <-time.After(killGrace):
		_ = syscall.Kill(-t.pid, syscall.SIGKILL)
		return <-done
	}
}

func (t *unixProcessTree) close() {}
