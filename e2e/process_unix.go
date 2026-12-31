//go:build e2e && !windows

package e2e

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func configureServerCommand(_ *exec.Cmd) {}

func requestGracefulStop(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}

func shellCurrentPIDRedirect(path string) string {
	return "echo $$ > " + path
}

func shellLastBackgroundPIDRedirect(path string) string {
	return "echo $! > " + path
}
