//go:build e2e && windows

package e2e

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const errorInvalidParameter syscall.Errno = 87

var generateConsoleCtrlEvent = syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, errorInvalidParameter)
	}
	defer func() {
		_ = syscall.CloseHandle(handle)
	}()
	event, err := syscall.WaitForSingleObject(handle, 0)
	if err != nil {
		return true
	}
	return event == syscall.WAIT_TIMEOUT
}

func configureServerCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func requestGracefulStop(process *os.Process) error {
	result, _, err := generateConsoleCtrlEvent.Call(syscall.CTRL_BREAK_EVENT, uintptr(process.Pid))
	if result == 0 {
		return err
	}
	return nil
}

func shellCurrentPIDRedirect(path string) string {
	return "cat /proc/$$/winpid > " + path
}

func shellLastBackgroundPIDRedirect(path string) string {
	return "cat /proc/$!/winpid > " + path
}
