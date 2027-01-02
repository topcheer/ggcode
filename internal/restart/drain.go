package restart

import (
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// Startup drain bounds: a restart of the Room host inherited ~600 zombies, so
// the iteration cap is far above anything real while still finite; the time
// budget covers a slow Wait4 under load. Both only matter for a pathological
// state (a child that is reaped and respawned in a loop during startup).
const (
	drainMaxIter = 5000
	drainBudget  = 2 * time.Second
)

var (
	drainOnce  sync.Once
	drainCount int // written inside drainOnce.Do; every reader returns from Do first
)

// DrainInheritedZombies reaps the children a previous image of this pid left
// behind: an in-place restart is a syscall.Exec that keeps the pid, so every
// child the old image did not wait for is still our child, and the ones that
// already exited are zombies nobody else will ever reap (#6396 follow-up; the
// Room host showed 938 after one restart). main() calls it first thing, before
// this process starts any child of its own - Wait4(-1) would otherwise reap a
// child another goroutine is waiting for. Unix only (no-op elsewhere), once
// per process (later calls return the first call's count without reaping).
// Returns the number reaped.
func DrainInheritedZombies() int {
	drainOnce.Do(func() {
		drainCount = reapInheritedZombies(drainMaxIter, drainBudget)
		if drainCount > 0 {
			debug.Log("restart", "startup: reaped %d inherited zombie(s) left by the previous image", drainCount)
		} else {
			debug.Log("restart", "startup: no inherited zombies to drain")
		}
	})
	return drainCount
}
