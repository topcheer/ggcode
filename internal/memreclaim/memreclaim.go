// Package memreclaim periodically returns freed heap to the OS (#5682).
//
// Go frees heap spans with MADV_FREE on darwin: the pages stay counted in
// RSS until the system needs them. After #5679/#5680 capped the resident
// objects, live instances still showed RSS far above heap in-use (1.03GB
// vs 52MB) — the gap is idle-but-not-returned spans. A conditional
// debug.FreeOSMemory() (only when idle spans exceed a threshold) shrinks
// RSS back near in-use at the cost of one short STW GC per interval.
//
// Two more levers live here because they share the evidence (the
// 2026-12-26 seat survey: 36 TUI seats, 22 GB of footprint for ~100 MB of
// live heap each): ApplyGCDefaults caps how far the heap grows before the
// GC runs - at GOGC=100 a churn spike doubles the heap, and on a
// memory-pressured macOS the compressor takes the freed pages before any
// later reclaim can hand them back (measured: FreeOSMemory drops a fresh
// process from 1031 MB to 13 MB, but a seat whose pages were already
// compressed stays at its footprint) - and the idle pass of Start reclaims
// at the prompt threshold whenever no turn is running, instead of waiting
// for the 30-minute interval.
package memreclaim

import (
	"os"
	"runtime"
	stddebug "runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// Defaults. Override via env:
//
//	GGCODE_MEMRECLAIM_INTERVAL   (time.Duration-ish seconds, 0 disables)
//	GGCODE_MEMRECLAIM_THRESHOLD  (bytes of idle spans before a reclaim)
//	GGCODE_MEM_DEFAULTS          (=0 keeps Go's GC defaults: no soft limit, GOGC 100)
const (
	DefaultInterval  = 30 * time.Minute
	DefaultThreshold = 512 << 20 // 512MB idle spans
	minimumThreshold = 64 << 20  // never scavenge below this - not worth a STW

	// DefaultMemoryLimit is the soft heap ceiling ApplyGCDefaults sets for a
	// long-lived seat. Live heaps measured on the seats: median ~100MB, p90
	// ~200MB, max ~330MB. At GOGC 50 the GC goal (1.5x live) meets a 768 MiB
	// ceiling only at ~512 MB of live heap, so the limit stays inert for every
	// measured seat and just stops the 1-2.5 GB growth spikes; a 512 MiB
	// ceiling would already bite at ~340 MB live and turn into GC thrash
	// beyond 450 MB (#6329 review).
	DefaultMemoryLimit = 768 << 20
	// DefaultGCPercent halves the growth target between cycles (Go's default
	// is 100). The cost is one extra GC per 50MB of allocation on busy seats
	// (~5-10ms CPU each at these live sizes) - negligible next to the
	// 40-80 MB/s of allocation the TUI layout produces on a busy seat.
	DefaultGCPercent = 50

	// HostedSeatBudget is what one agent hosted in the same process (a Room
	// seat's runtime: tools, MCP clients, session) adds to the live heap -
	// the seat survey's p90 (~200 MB) plus headroom. A Room host runs them
	// all in one process, where the single-seat ceiling sits below the live
	// heap and the GC spins at its CPU cap trying to reach it (owner report
	// 2026-12-29: 985% CPU on 24 cores with 30 mostly idle agents).
	HostedSeatBudget = 256 << 20
	// FleetGCPercent is Go's own growth target, restored for a host with
	// several agents: at GOGC 50 every cycle marks the whole multi-GB heap
	// twice as often as it needs to.
	FleetGCPercent = 100

	// IdleGrace is how long a seat must have been without a turn before the
	// idle pass may reclaim (registered by the TUI as its predicate).
	IdleGrace = time.Minute
)

var (
	forceFn atomic.Pointer[func()]                  // test seam
	statsFn atomic.Pointer[func(*runtime.MemStats)] // test seam
	// idlePredicateFn is the "no turn is running" probe the idle pass consults
	// (SetIdlePredicate); nil means no probe - the idle pass stays off.
	idlePredicateFn atomic.Pointer[func() bool]

	// IdlePassInterval / IdleReclaimGap are variables for the tests only.
	IdlePassInterval = time.Minute
	IdleReclaimGap   = 2 * time.Minute
)

func init() {
	f := stddebug.FreeOSMemory
	forceFn.Store(&f)
	s := runtime.ReadMemStats
	statsFn.Store(&s)
}

// Interval resolves GGCODE_MEMRECLAIM_INTERVAL (seconds; 0 disables).
func Interval() time.Duration {
	if v := os.Getenv("GGCODE_MEMRECLAIM_INTERVAL"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return DefaultInterval
}

// Threshold resolves GGCODE_MEMRECLAIM_THRESHOLD (bytes; floors at 64MB).
func Threshold() uint64 {
	if v := os.Getenv("GGCODE_MEMRECLAIM_THRESHOLD"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil && n > minimumThreshold {
			return n
		}
	}
	return DefaultThreshold
}

// Start launches the reclaim loop. Zero interval (explicit disable) is a
// no-op returning a nil-safe stop func. Safe to call once per process.
//
// Two passes share the loop: the slow interval pass (Threshold, 30 minutes)
// and, once a predicate is registered, the idle pass (IdlePassInterval) that
// reclaims at PromptThreshold only while no turn is running and at least
// IdleReclaimGap passed since the last reclaim.
func Start() (stop func()) {
	interval := Interval()
	if interval <= 0 {
		debug.Log("memreclaim", "disabled (interval=0)")
		return func() {}
	}
	threshold := Threshold()
	// Captured before the goroutine starts: the tuning vars are only meant
	// to be set between Start calls (tests), never while a loop runs.
	idleEvery, gap := IdlePassInterval, IdleReclaimGap

	var once sync.Once
	done := make(chan struct{})
	safego.Go("memreclaim.loop", func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		idle := time.NewTicker(idleEvery)
		defer idle.Stop()
		var lastReclaim time.Time
		for {
			select {
			case <-done:
				return
			case <-t.C:
				var ms runtime.MemStats
				(*statsFn.Load())(&ms)
				writeStatsLine(&ms, false) // #5682 stats: no-op unless GGCODE_MEM_SAMPLE=1
				if reclaimIfIdle(&ms, threshold, "interval") {
					lastReclaim = time.Now()
				}
			case <-idle.C:
				var ms runtime.MemStats
				(*statsFn.Load())(&ms)
				if idleOf(&ms) < PromptThreshold || time.Since(lastReclaim) < gap {
					continue
				}
				p := idlePredicateFn.Load()
				if p == nil || !(*p)() {
					continue // a turn is running (or no probe): never reclaim mid-work
				}
				if reclaimIfIdle(&ms, PromptThreshold, "idle") {
					lastReclaim = time.Now()
				}
			}
		}
	})
	return func() { once.Do(func() { close(done) }) }
}

// SetIdlePredicate registers the "no turn is running" probe the idle pass
// consults before reclaiming at the prompt threshold. The probe must be
// safe for concurrent use and cheap (it runs once a minute).
func SetIdlePredicate(f func() bool) { idlePredicateFn.Store(&f) }

// ApplyGCDefaults gives a long-lived seat a soft heap ceiling and a lower
// GC growth target unless the operator set GOMEMLIMIT / GOGC (those win) or
// opted out with GGCODE_MEM_DEFAULTS=0. Call it before the first large
// allocation (the TUI entry does) so the targets apply from the start.
func ApplyGCDefaults() {
	if os.Getenv("GGCODE_MEM_DEFAULTS") == "0" {
		debug.Log("memreclaim", "gc defaults: disabled (GGCODE_MEM_DEFAULTS=0)")
		return
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		prev := stddebug.SetMemoryLimit(DefaultMemoryLimit)
		debug.Log("memreclaim", "gc defaults: soft memory limit %s (was %s)", MiB(DefaultMemoryLimit), MiB(uint64(max(prev, 0))))
	}
	if os.Getenv("GOGC") == "" {
		prev := stddebug.SetGCPercent(DefaultGCPercent)
		debug.Log("memreclaim", "gc defaults: GOGC %d (was %d)", DefaultGCPercent, prev)
	}
}

// HostSeats sizes the GC knobs for a process hosting n agent runtimes
// (the Room host): the soft limit grows by HostedSeatBudget per agent over
// the single-seat default and never comes down, and with more than one
// agent the growth target goes back to Go's default. Operator env wins per
// knob (GOMEMLIMIT, GOGC), as in ApplyGCDefaults; GGCODE_MEM_DEFAULTS=0
// leaves everything alone. Safe to call on every roster change.
func HostSeats(n int) {
	if n < 0 {
		n = 0
	}
	if os.Getenv("GGCODE_MEM_DEFAULTS") == "0" {
		return
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		want := int64(DefaultMemoryLimit) + int64(n)*int64(HostedSeatBudget)
		if cur := stddebug.SetMemoryLimit(-1); cur < want {
			stddebug.SetMemoryLimit(want)
			debug.Log("memreclaim", "gc: soft memory limit %s for %d hosted agents (was %s)", MiB(uint64(want)), n, MiB(uint64(max(cur, 0))))
		}
	}
	if n > 1 && os.Getenv("GOGC") == "" {
		// GCPercent is a read; SetGCPercent(-1) would turn the collector OFF
		// and, when the restore branch was skipped (the setting already at
		// FleetGCPercent), leave it off until a later roster change.
		if cur := GCPercent(); cur != FleetGCPercent {
			stddebug.SetGCPercent(FleetGCPercent)
			debug.Log("memreclaim", "gc: GOGC %d for %d hosted agents (was %d)", FleetGCPercent, n, cur)
		}
	}
}

// PromptThreshold is the idle-span bound ReclaimIfIdle uses after a known
// large transient (session restore, big tool output): 64 MB. The periodic
// loop waits for Threshold (512 MB) because a reclaim is a short STW GC;
// right after a multi-hundred-MB load that cost is already paid by the GC
// the load itself triggered, and on darwin the freed pages must be handed
// back BEFORE the memory compressor swallows them - a page that was
// compressed first stays in the footprint (Activity Monitor keeps counting
// it) even after the runtime releases it.
const PromptThreshold uint64 = 64 << 20

// ReclaimIfIdle forces FreeOSMemory when idle (freed, not yet returned) spans
// exceed threshold. Returns whether a reclaim ran.
func ReclaimIfIdle(threshold uint64) bool {
	var ms runtime.MemStats
	(*statsFn.Load())(&ms)
	return reclaimIfIdle(&ms, threshold, "prompt")
}

// ReclaimNow forces a GC plus FreeOSMemory unconditionally (/mem gc).
func ReclaimNow() {
	(*forceFn.Load())()
}

func reclaimIfIdle(ms *runtime.MemStats, threshold uint64, why string) bool {
	if idleOf(ms) < threshold {
		return false
	}
	debug.Log("memreclaim", "reclaim (%s): %d idle bytes over threshold, forcing FreeOSMemory", why, idleOf(ms))
	(*forceFn.Load())()
	return true
}

// idleOf reports the freed-but-not-returned span bytes: HeapIdle minus the
// part already released to the OS. (HeapIdle counts released spans too, so
// without the subtraction every tick after a big release would reclaim again
// for nothing.)

func idleOf(ms *runtime.MemStats) uint64 {
	idle := ms.HeapIdle
	if ms.HeapReleased < idle {
		return idle - ms.HeapReleased
	}
	return 0
}
