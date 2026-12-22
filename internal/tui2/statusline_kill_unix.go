//go:build !windows

package tui2

import (
	"os/exec"
	"syscall"
)

// statusLineProcAttr puts the statusline command in its own process group so
// a timeout can kill the whole tree (a script that spawned children must not
// leave them behind).
func statusLineProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// statusLineCancelKill is the exec.Cmd.Cancel hook: kill the group first so
// children die with the script, then the process itself.
func statusLineCancelKill(cmd *exec.Cmd) error {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return cmd.Process.Kill()
}
