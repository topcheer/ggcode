//go:build !unix

package restart

import "time"

// reapInheritedZombies is a no-op off unix: Windows has no zombie state - a
// child's kernel object lives until the last handle closes - so there is
// nothing to reap and the restart path relies on the tracked children's
// Kill/Wait alone.
func reapInheritedZombies(maxIter int, budget time.Duration) int {
	return 0
}
