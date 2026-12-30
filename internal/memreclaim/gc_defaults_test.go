package memreclaim

import (
	"runtime"
	stddebug "runtime/debug"
	"sync/atomic"
	"testing"
	"time"
)

// The seat gets the soft limit and GOGC 50 only where the operator set no
// env for that knob: the 2026-12-26 seat survey attributed 22 GB of footprint
// (36 seats) to GOGC=100 growth spikes over ~100 MB of live heap.
func TestApplyGCDefaultsRespectsEnvAndOptOut(t *testing.T) {
	t.Setenv("GGCODE_MEM_DEFAULTS", "")
	t.Setenv("GOMEMLIMIT", "")
	t.Setenv("GOGC", "")
	savedLimit, savedPct := stddebug.SetMemoryLimit(-1), GCPercent()
	t.Cleanup(func() {
		stddebug.SetMemoryLimit(savedLimit)
		restoreGCPercent(savedPct)
	})

	ApplyGCDefaults()
	if got := stddebug.SetMemoryLimit(-1); got != int64(DefaultMemoryLimit) {
		t.Fatalf("soft limit = %d, want %d", got, int64(DefaultMemoryLimit))
	}
	if got := GCPercent(); got != DefaultGCPercent {
		t.Fatalf("GOGC = %d, want %d", got, int64(DefaultGCPercent))
	}

	// Operator env wins: an explicit GOGC is left alone.
	stddebug.SetGCPercent(80)
	t.Setenv("GOGC", "80")
	ApplyGCDefaults()
	if got := GCPercent(); got != 80 {
		t.Fatalf("GOGC overridden despite GOGC env: %d", got)
	}

	// Operator env wins per knob: an explicit GOMEMLIMIT is left alone while
	// the unset GOGC still gets the default (#6329 review: this was unpinned).
	const explicitLimit = 4 << 30
	stddebug.SetMemoryLimit(explicitLimit)
	stddebug.SetGCPercent(-1)
	t.Setenv("GOGC", "")
	t.Setenv("GOMEMLIMIT", "4GiB")
	ApplyGCDefaults()
	if got := stddebug.SetMemoryLimit(-1); got != explicitLimit {
		t.Fatalf("soft limit changed despite GOMEMLIMIT env: %d, want %d", got, int64(explicitLimit))
	}
	if got := GCPercent(); got != DefaultGCPercent {
		t.Fatalf("GOGC = %d despite unset GOGC next to an explicit GOMEMLIMIT, want %d", got, int64(DefaultGCPercent))
	}

	// Opt-out keeps both untouched.
	stddebug.SetGCPercent(90)
	t.Setenv("GOGC", "")
	t.Setenv("GGCODE_MEM_DEFAULTS", "0")
	ApplyGCDefaults()
	if got := GCPercent(); got != 90 {
		t.Fatalf("GOGC changed despite GGCODE_MEM_DEFAULTS=0: %d", got)
	}
}

// The idle pass reclaims above the prompt threshold only while the probe
// says no turn is running, at most once per gap, and not at all without a
// probe: a reclaim mid-turn pays the STW and the heap grows straight back.
func TestIdlePassReclaimsOnlyWhileIdleAndSpaced(t *testing.T) {
	var calls int32
	savedForce, savedStats, savedPred := *forceFn.Load(), *statsFn.Load(), idlePredicateFn.Load()
	savedPass, savedGap := IdlePassInterval, IdleReclaimGap
	t.Cleanup(func() {
		forceFn.Store(&savedForce)
		statsFn.Store(&savedStats)
		idlePredicateFn.Store(savedPred)
		IdlePassInterval, IdleReclaimGap = savedPass, savedGap
	})
	f := func() { atomic.AddInt32(&calls, 1) }
	forceFn.Store(&f)
	high := func(ms *runtime.MemStats) { // 1GiB idle: above the prompt threshold
		ms.HeapIdle = 1 << 30
		ms.HeapInuse = 1 << 20
	}
	statsFn.Store(&high)
	IdlePassInterval, IdleReclaimGap = 20*time.Millisecond, 10*time.Minute
	var idle int32 // 0 = a turn is running
	SetIdlePredicate(func() bool { return atomic.LoadInt32(&idle) == 1 })
	t.Setenv("GGCODE_MEMRECLAIM_INTERVAL", "3600") // the slow pass never fires here

	// Phase 1 - a long gap: busy never reclaims, idle reclaims exactly once.
	stop := Start()
	time.Sleep(150 * time.Millisecond)
	if n := atomic.LoadInt32(&calls); n != 0 {
		t.Fatalf("reclaimed while a turn was running: %d calls", n)
	}
	atomic.StoreInt32(&idle, 1)
	time.Sleep(150 * time.Millisecond)
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("idle reclaim calls = %d, want exactly 1", n)
	}
	time.Sleep(100 * time.Millisecond)
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("second reclaim inside the gap: %d calls", n)
	}
	stop()
	time.Sleep(50 * time.Millisecond) // let the loop goroutine exit before retuning

	// Phase 2 - no probe: the idle pass stays off even with no gap.
	IdleReclaimGap = 0
	idlePredicateFn.Store(nil)
	stop = Start()
	time.Sleep(120 * time.Millisecond)
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("idle reclaim without a probe: 1 -> %d calls", n)
	}
	stop()
	time.Sleep(50 * time.Millisecond) // let the loop goroutine exit before retuning

	// Phase 3 - a probe and no gap: a still-idle seat reclaims on every pass.
	SetIdlePredicate(func() bool { return true })
	stop = Start()
	defer stop()
	time.Sleep(150 * time.Millisecond)
	if n := atomic.LoadInt32(&calls); n < 2 {
		t.Fatalf("no reclaim after the gap: %d calls", n)
	}
}

// A Room host runs every agent in one process: the single-seat ceiling
// (768 MiB) sits under the live heap of 30 agents and the GC spins at its
// CPU cap. HostSeats raises the limit by the per-agent budget, never lowers
// it, gives a multi-agent host Go's GOGC back, and leaves operator env alone.
func TestHostSeatsSizesTheLimitForHostedAgents(t *testing.T) {
	t.Setenv("GGCODE_MEM_DEFAULTS", "")
	t.Setenv("GOMEMLIMIT", "")
	t.Setenv("GOGC", "")
	savedLimit, savedPct := stddebug.SetMemoryLimit(-1), GCPercent()
	t.Cleanup(func() {
		stddebug.SetMemoryLimit(savedLimit)
		restoreGCPercent(savedPct)
	})

	ApplyGCDefaults()
	HostSeats(30)
	want := int64(DefaultMemoryLimit) + 30*int64(HostedSeatBudget)
	if got := stddebug.SetMemoryLimit(-1); got != want {
		t.Fatalf("soft limit for 30 agents = %d, want %d", got, want)
	}
	if got := GCPercent(); got != FleetGCPercent {
		t.Fatalf("GOGC for a multi-agent host = %d, want %d", got, int64(FleetGCPercent))
	}
	// Agents leaving never shrink the ceiling, and one agent keeps the
	// seat's GOGC.
	stddebug.SetGCPercent(DefaultGCPercent)
	HostSeats(2)
	if got := stddebug.SetMemoryLimit(-1); got != want {
		t.Fatalf("soft limit shrank to %d, want %d", got, want)
	}
	// Operator env wins per knob.
	t.Setenv("GOMEMLIMIT", "4GiB")
	stddebug.SetMemoryLimit(4 << 30)
	stddebug.SetGCPercent(70)
	t.Setenv("GOGC", "70")
	HostSeats(40)
	if got := stddebug.SetMemoryLimit(-1); got != 4<<30 {
		t.Fatalf("GOMEMLIMIT env overridden: %d", got)
	}
	if got := GCPercent(); got != 70 {
		t.Fatalf("GOGC env overridden: %d", got)
	}
}

// restoreGCPercent puts a saved GOGC back; -1 is GOGC=off and 0 is never a
// valid state (left alone).
func restoreGCPercent(pct int) {
	if pct != 0 {
		stddebug.SetGCPercent(pct)
	}
}

// Regression: HostSeats used SetGCPercent(-1) as a getter, which turns the
// collector off. The restore branch was skipped whenever the setting was
// already at FleetGCPercent - i.e. from the second roster change on - so a
// Room host ran with GOGC=off and only collected at the soft limit.
func TestHostSeatsNeverTurnsTheCollectorOff(t *testing.T) {
	t.Setenv("GGCODE_MEM_DEFAULTS", "")
	t.Setenv("GOMEMLIMIT", "")
	t.Setenv("GOGC", "")
	savedLimit, savedPct := stddebug.SetMemoryLimit(-1), GCPercent()
	t.Cleanup(func() {
		stddebug.SetMemoryLimit(savedLimit)
		restoreGCPercent(savedPct)
	})
	ApplyGCDefaults()
	for i := 0; i < 4; i++ {
		HostSeats(3 + i)
		if !GCEnabled() {
			t.Fatalf("collector off after roster change %d", i+1)
		}
		if got := GCPercent(); got != FleetGCPercent {
			t.Fatalf("GOGC after roster change %d = %d, want %d", i+1, got, int64(FleetGCPercent))
		}
	}
	// A host an older binary left with GOGC=off is switched back on.
	stddebug.SetGCPercent(-1)
	if GCEnabled() {
		t.Fatalf("SetGCPercent(-1) should read back as off")
	}
	HostSeats(3)
	if got := GCPercent(); got != FleetGCPercent {
		t.Fatalf("off collector not restored: %d", got)
	}
}
