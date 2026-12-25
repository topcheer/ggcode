//go:build darwin && cgo

package mac

// #6162: the bridge's cgo entry points run on goroutine threads that have no
// autorelease pool. Before the fix every failing ScreenCaptureKit grab left
// its NSError, the copied completion block and its semaphore in the malloc
// zone and rebuilt (and leaked) the shareable-content graph on every retry
// (60-170 malloc nodes per grab), and a long desktop session reached 78
// million nodes / 4.6 GB that no Go heap profile could see. The pool +
// semaphore discipline plus the refresh backoff bring a failing grab down to
// about one node. This test pins that on a machine with Screen Recording
// granted (CI on linux skips it).

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/screen"
)

func TestGrabberCaptureDoesNotLeakNativeMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("drives the real ScreenCaptureKit for ~20 s")
	}
	if !Permissions().ScreenCapture {
		t.Skip("screen recording permission not granted")
	}
	if memreclaim.Native().MallocNodes == 0 {
		t.Skip("no malloc-zone hook")
	}
	d, err := MainDisplay()
	if err != nil {
		t.Skipf("no main display: %v", err)
	}
	g := &Grabber{}
	ctx := context.Background()
	grab := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if _, err := g.Grab(ctx, d, 320); err != nil {
				t.Fatalf("grab %d: %v", i, err)
			}
		}
	}
	// Warm-up: framework init plus ScreenCaptureKit's own frame-buffer pool
	// plateau over the first grabs; the steady state is what must not grow.
	grab(40)
	before := memreclaim.Native()
	grab(20)
	if grew := int64(memreclaim.Native().MallocBytes) - int64(before.MallocBytes); grew > 2<<20 {
		t.Fatalf("20 grabs grew the C allocator by %d bytes; the bridge leaks native objects again", grew)
	}
	// A display that does not exist fails fast. Before the backoff every such
	// grab refreshed the shareable content and leaked the graph; the fix
	// keeps the C allocator at the framework's own noise (one node per grab
	// measured), so 150 grabs must stay below 8 per grab; the unfixed bridge
	// measured 13-26 per grab here and 60-170 under load.
	bogus := screen.DisplayGeometry{ID: 99990, WidthPt: 100, HeightPt: 100, Scale: 1}
	for i := 0; i < 100; i++ {
		_, _ = g.Grab(ctx, bogus, 320)
	}
	before = memreclaim.Native()
	for i := 0; i < 150; i++ {
		_, _ = g.Grab(ctx, bogus, 320)
	}
	after := memreclaim.Native()
	t.Logf("150 failing grabs: %+d C allocations, %+d bytes", int64(after.MallocNodes)-int64(before.MallocNodes), int64(after.MallocBytes)-int64(before.MallocBytes))
	if nodes := int64(after.MallocNodes) - int64(before.MallocNodes); nodes > 8*150 {
		t.Fatalf("150 failing grabs left %d live C allocations behind (%.1f per grab); failing grabs leak again", nodes, float64(nodes)/150)
	}
}

// CGPreflightScreenCaptureAccess leaves one 64-byte object in the malloc zone
// per call on macOS 27 (an autorelease pool does not drain it). Permissions
// memoizes the answer - a grant for the process, a denial for
// permRecheckInterval - so a tool polling readiness no longer grows the C
// allocator; before the memo, 1,000 calls left 1,000 nodes behind.
func TestPermissionsPreflightDoesNotGrowNativeMemory(t *testing.T) {
	if memreclaim.Native().MallocNodes == 0 {
		t.Skip("no malloc-zone hook")
	}
	Permissions() // warm-up: the first call may load the TCC machinery
	before := memreclaim.Native()
	for i := 0; i < 1000; i++ {
		Permissions()
	}
	after := memreclaim.Native()
	if nodes := int64(after.MallocNodes) - int64(before.MallocNodes); nodes > 10 {
		t.Fatalf("1,000 Permissions() calls left %d live C allocations behind; the preflight is not memoized", nodes)
	}
}
