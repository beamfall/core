//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// stopProcessGroup runs command in its own process group and, when its
// context ends, kills the whole group, so a child such as ssh cannot outlive
// the deadline.
func stopProcessGroup(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
}
