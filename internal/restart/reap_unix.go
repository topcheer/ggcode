//go:build unix

package restart

import (
	"errors"
	"syscall"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// reapInheritedZombies reaps every already-exited child of this process in one
// pass: Wait4(-1, WNOHANG) until the kernel reports ECHILD (no children left)
// or 0 (children left, none exited). The children it returns are gone for
// good - a child another goroutine is waiting for would leave that goroutine
// with ECHILD - which is why the drain only runs before this process starts
// any child of its own (see DrainInheritedZombies). Bounded by maxIter and
// budget so a pathological state cannot hang startup. Returns the number
// reaped.
func reapInheritedZombies(maxIter int, budget time.Duration) int {
	deadline := time.Now().Add(budget)
	reaped := 0
	for i := 0; i < maxIter; i++ {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		switch {
		case errors.Is(err, syscall.ECHILD):
			return reaped
		case errors.Is(err, syscall.EINTR):
			continue
		case err != nil:
			debug.Log("restart", "startup zombie drain: wait4: %v (after %d)", err, reaped)
			return reaped
		case pid <= 0:
			return reaped
		}
		reaped++
		if time.Now().After(deadline) {
			debug.Log("restart", "startup zombie drain: budget %s spent after %d", budget, reaped)
			return reaped
		}
	}
	return reaped
}
