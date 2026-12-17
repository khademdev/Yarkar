//go:build windows

package tools

import (
	"os/exec"
	"syscall"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procOpenProcess              = kernel32.NewProc("OpenProcess")
)

const (
	processSetQuota   = 0x0100
	processTerminate  = 0x0001
	jobTerminateExit  = 1
	jobHandleReserved = 0
)

// configureProcess leaves process creation flags at their defaults; process
// tree control comes from the Job Object attached right after start.
func configureProcess(cmd *exec.Cmd) {}

// attachProcess creates a Job Object, assigns the started process to it, and
// returns a kill function that terminates the whole job (the process and all
// children that inherited job membership).
func attachProcess(cmd *exec.Cmd) (kill func(), cleanup func(), err error) {
	hJob, _, callErr := procCreateJobObjectW.Call(jobHandleReserved, 0)
	if hJob == 0 {
		return nil, nil, callErr
	}
	job := syscall.Handle(hJob)
	hProc, _, callErr := procOpenProcess.Call(processSetQuota|processTerminate, 0, uintptr(uint32(cmd.Process.Pid)))
	if hProc == 0 {
		_ = syscall.CloseHandle(job)
		return nil, nil, callErr
	}
	ok, _, callErr := procAssignProcessToJobObject.Call(uintptr(job), hProc)
	_ = syscall.CloseHandle(syscall.Handle(hProc))
	if ok == 0 {
		_ = syscall.CloseHandle(job)
		return nil, nil, callErr
	}
	kill = func() {
		_, _, _ = procTerminateJobObject.Call(uintptr(job), jobTerminateExit)
	}
	cleanup = func() {
		_ = syscall.CloseHandle(job)
	}
	return kill, cleanup, nil
}
