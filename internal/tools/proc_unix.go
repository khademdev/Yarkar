//go:build unix

package tools

import (
	"os/exec"
	"syscall"
)

// configureProcess puts the command in its own process group so that a kill
// reaches the command and every child it spawns.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// attachProcess returns a kill function that terminates the whole process
// group.
func attachProcess(cmd *exec.Cmd) (kill func(), cleanup func(), err error) {
	pid := cmd.Process.Pid
	kill = func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	cleanup = func() {}
	return kill, cleanup, nil
}
