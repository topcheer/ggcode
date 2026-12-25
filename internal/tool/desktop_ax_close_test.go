package tool

import (
	"context"
	"strings"
	"testing"
)

// A retained accessibility walk holds one native handle per reported element
// (CFRetained AXUIElement refs in the Objective-C bridge); the handles live
// until Close. The tool keeps exactly one snapshot - the walk that produced
// the current refs - and must release the previous one the moment it is
// replaced: a desktop session that takes a snapshot per observation and
// forgets one Close leaks the handles for good (native memory no Go profile
// sees; a 700-element Chrome tree is ~1,400 small objects per walk). Every
// walk path funnels through setDesktopAXSnapshot, so these pins hold its
// ownership rule and the two callers that pass a handle-less walk.

func TestSetDesktopAXSnapshotReleasesThePreviousWalk(t *testing.T) {
	t.Cleanup(func() { setDesktopAXSnapshot(nil, "") })
	first, second := newFakeAX(4242), newFakeAX(4242)

	setDesktopAXSnapshot(first, "Notes")
	setDesktopAXSnapshot(first, "Notes") // the same walk again: nothing to release
	if first.closed != 0 {
		t.Fatalf("re-setting the live snapshot closed it (%d)", first.closed)
	}

	setDesktopAXSnapshot(second, "Notes")
	if first.closed != 1 {
		t.Fatalf("the replaced snapshot was closed %d times, want exactly 1", first.closed)
	}
	if second.closed != 0 {
		t.Fatalf("the new snapshot was closed on install (%d)", second.closed)
	}
	if cur, pid := desktopAXSnapshot(); cur != second || pid != 4242 {
		t.Fatalf("current snapshot = %T pid %d, want the second walk of pid 4242", cur, pid)
	}

	setDesktopAXSnapshot(nil, "") // a failed or handle-less walk clears the refs
	if second.closed != 1 {
		t.Fatalf("clearing the snapshot closed it %d times, want exactly 1", second.closed)
	}
	if cur, _ := desktopAXSnapshot(); cur != nil {
		t.Fatalf("snapshot after clear = %T, want nil", cur)
	}
	setDesktopAXSnapshot(nil, "") // idempotent: nothing double-closed
	if second.closed != 1 {
		t.Fatalf("clearing twice closed the snapshot %d times, want 1", second.closed)
	}
}

func TestBackgroundWalkFailureReleasesTheStaleSnapshot(t *testing.T) {
	// A background walk that comes back without handles must release the
	// refs of the previous walk: the next action must fail with "observe
	// first" instead of pressing an element of a walk that is gone.
	stale := newFakeAX(777)
	old := swapDesktopAXHooks(desktopAXHooks{
		Walk: func(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool) {
			desktopAXSetLastError("Application is not running")
			return desktopFrontmostInfo{}, nil, false
		},
	})
	t.Cleanup(func() {
		swapDesktopAXHooks(old)
		setDesktopAXSnapshot(nil, "")
	})
	setDesktopAXSnapshot(stale, "Notes")

	_, err := desktopAppElements(context.Background(), 8, 777)
	if err == nil {
		t.Fatalf("a failing background walk returned nil error")
	}
	if !strings.Contains(err.Error(), "could not walk pid 777") || !strings.Contains(err.Error(), "Application is not running") {
		t.Fatalf("error = %q, want it to name the pid and the walk's reason", err)
	}
	if stale.closed != 1 {
		t.Fatalf("the stale snapshot was closed %d times after a failed walk, want 1", stale.closed)
	}
	if cur, _ := desktopAXSnapshot(); cur != nil {
		t.Fatalf("snapshot after a failed walk = %T, want nil", cur)
	}
}
