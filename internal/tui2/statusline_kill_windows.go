//go:build windows

package tui2

import (
	"os/exec"
	"syscall"
)

// statusLineProcAttr: no process group on Windows; the command runs in the
// console it inherits and the timeout kills the process itself.
func statusLineProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{}
}

// statusLineCancelKill is the exec.Cmd.Cancel hook (the legacy helper).
func statusLineCancelKill(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
