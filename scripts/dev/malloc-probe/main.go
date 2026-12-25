//go:build leakprobe

// malloc-probe measures malloc-zone growth across repeated ScreenCaptureKit
// grabs (native memory no Go profile sees; #6162). Built only on demand so
// the default build never pulls cgo/Objective-C into scripts/dev:
//
//	CGO_ENABLED=1 go build -tags goolm,leakprobe -o /tmp/malloc-probe ./scripts/dev/malloc-probe/
//	/tmp/malloc-probe 60            # 60 grabs per batch; PROBE_HOLD=1 keeps bitmaps alive
//
// Needs Screen Recording permission; prints nodes/bytes per batch so warm-up,
// steady state and failing grabs can be told apart.
package main

/*
#cgo CFLAGS: -x objective-c
#include <malloc/malloc.h>
#include <stddef.h>
static size_t probe_malloc_nodes(void) {
	malloc_statistics_t s;
	malloc_zone_statistics(NULL, &s);
	return (size_t)s.blocks_in_use;
}
static size_t probe_malloc_bytes(void) {
	malloc_statistics_t s;
	malloc_zone_statistics(NULL, &s);
	return (size_t)s.size_in_use;
}
*/
import "C"

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

func main() {
	if !mac.CapturePathSafe() {
		fmt.Println("malloc-probe: in-process ScreenCaptureKit is off for this executable's location (mac.CapturePathSafe); build the probe onto the boot disk or run with GGCODE_SCREEN_SCK=1")
		os.Exit(2)
	}
	if !mac.Permissions().ScreenCapture {
		fmt.Println("no screen recording permission for this process")
		os.Exit(2)
	}
	d, err := mac.MainDisplay()
	if err != nil {
		fmt.Println("main display:", err)
		os.Exit(2)
	}
	n := 20
	if len(os.Args) > 1 {
		fmt.Sscanf(os.Args[1], "%d", &n)
	}
	g := &mac.Grabber{}
	ctx := context.Background()
	nodes0, bytes0 := C.probe_malloc_nodes(), C.probe_malloc_bytes()
	var ms0 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	var firstErr error
	// Warm-up (first-time framework init), then per-batch deltas.
	pn, pb := nodes0, bytes0
	for i := 0; i < n; i++ {
		img, err := g.Grab(ctx, d, 320)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		_ = img
		if (i+1)%10 == 0 || i == 4 {
			cn, cb := C.probe_malloc_nodes(), C.probe_malloc_bytes()
			fmt.Printf("  after %3d grabs: +%d nodes, +%d bytes since previous mark\n", i+1, cn-pn, cb-pb)
			pn, pb = cn, cb
		}
	}
	runtime.GC()
	runtime.GC()
	nodes1, bytes1 := C.probe_malloc_nodes(), C.probe_malloc_bytes()
	var ms1 runtime.MemStats
	runtime.ReadMemStats(&ms1)
	fmt.Printf("%d grabs (display %d): malloc nodes %d -> %d (+%d, %.1f/grab), malloc bytes %d -> %d (+%d, %.0f/grab); go HeapAlloc %d -> %d; firstErr=%v\n",
		n, d.ID, nodes0, nodes1, nodes1-nodes0, float64(nodes1-nodes0)/float64(n), bytes0, bytes1, bytes1-bytes0, float64(bytes1-bytes0)/float64(n), ms0.HeapAlloc, ms1.HeapAlloc, firstErr)

	// Failure path: a display id that does not exist.
	bogus := screen.DisplayGeometry{ID: 99990, WidthPt: 100, HeightPt: 100, Scale: 1}
	nodes2, bytes2 := C.probe_malloc_nodes(), C.probe_malloc_bytes()
	pn, pb = nodes2, bytes2
	for i := 0; i < n; i++ {
		_, _ = g.Grab(ctx, bogus, 320)
		if (i+1)%50 == 0 {
			cn, cb := C.probe_malloc_nodes(), C.probe_malloc_bytes()
			fmt.Printf("  after %3d failing grabs: +%d nodes, +%d bytes since previous mark\n", i+1, cn-pn, cb-pb)
			pn, pb = cn, cb
		}
	}
	nodes3, bytes3 := C.probe_malloc_nodes(), C.probe_malloc_bytes()
	fmt.Printf("%d failing grabs: malloc nodes %d -> %d (+%d, %.1f/grab), malloc bytes %d -> %d (+%d, %.0f/grab)\n",
		n, nodes2, nodes3, nodes3-nodes2, float64(nodes3-nodes2)/float64(n), bytes2, bytes3, bytes3-bytes2, float64(bytes3-bytes2)/float64(n))
	if os.Getenv("PROBE_HOLD") != "" {
		fmt.Println("holding for heap inspection; pid", os.Getpid())
		time.Sleep(40 * time.Second)
	}
}
