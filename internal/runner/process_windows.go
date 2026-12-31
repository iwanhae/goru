//go:build windows

package runner

import (
	"fmt"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

const (
	jobObjectExtendedLimitInformationClass = 9
	jobObjectLimitKillOnJobClose           = 0x00002000
	processSetQuota                        = 0x0100
	processTerminate                       = 0x0001
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
)

type jobBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type processTree interface {
	terminate(done <-chan error) error
	close()
}

type windowsProcessTree struct {
	job     syscall.Handle
	process *exec.Cmd
}

func configureProcess(cmd *exec.Cmd) {}

func newJobObject() (syscall.Handle, error) {
	r1, _, callErr := procCreateJobObjectW.Call(0, 0)
	if r1 == 0 {
		return 0, fmt.Errorf("create job object: %w", callErr)
	}
	job := syscall.Handle(r1)
	var info jobObjectExtendedLimitInformation
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	r2, _, setErr := procSetInformationJobObject.Call(
		uintptr(job),
		uintptr(jobObjectExtendedLimitInformationClass),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if r2 == 0 {
		_ = syscall.CloseHandle(job)
		return 0, fmt.Errorf("configure job object: %w", setErr)
	}
	return job, nil
}

func assignProcessToJob(job syscall.Handle, process syscall.Handle) error {
	r1, _, callErr := procAssignProcessToJobObject.Call(uintptr(job), uintptr(process))
	if r1 == 0 {
		return callErr
	}
	return nil
}

func terminateJob(job syscall.Handle) error {
	r1, _, callErr := procTerminateJobObject.Call(uintptr(job), 1)
	if r1 == 0 {
		return callErr
	}
	return nil
}

func attachProcessTree(cmd *exec.Cmd) (processTree, error) {
	job, err := newJobObject()
	if err != nil {
		return nil, err
	}
	handle, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(job)
		return nil, fmt.Errorf("open child process %d: %w", cmd.Process.Pid, err)
	}
	assignErr := assignProcessToJob(job, handle)
	closeErr := syscall.CloseHandle(handle)
	if assignErr != nil {
		_ = syscall.CloseHandle(job)
		return nil, fmt.Errorf("assign child process to job: %w", assignErr)
	}
	if closeErr != nil {
		_ = syscall.CloseHandle(job)
		return nil, fmt.Errorf("close child process handle: %w", closeErr)
	}
	return &windowsProcessTree{job: job, process: cmd}, nil
}

func (t *windowsProcessTree) terminate(done <-chan error) error {
	_ = terminateJob(t.job)
	select {
	case err := <-done:
		return err
	case <-time.After(killGrace):
		_ = t.process.Process.Kill()
		return <-done
	}
}

func (t *windowsProcessTree) close() {
	_ = syscall.CloseHandle(t.job)
}
