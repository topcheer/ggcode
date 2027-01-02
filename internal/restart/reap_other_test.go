//go:build !unix

package restart

import (
	"testing"
	"time"
)

// Off unix there is no zombie state to drain: the primitive and the public
// entry are no-ops that report nothing reaped.
func TestDrainInheritedZombiesNoOpOffUnix(t *testing.T) {
	if got := reapInheritedZombies(drainMaxIter, time.Second); got != 0 {
		t.Fatalf("reapInheritedZombies = %d off unix, want 0", got)
	}
	if got := DrainInheritedZombies(); got != 0 {
		t.Fatalf("DrainInheritedZombies = %d off unix, want 0", got)
	}
}
