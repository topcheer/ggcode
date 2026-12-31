// concurrent regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// ---- from zz_issue1154_1155_test.go ----

const issue1155MaxDescChars = 180

func TestIssue1154SectionCollectorStopIdempotentConcurrent(t *testing.T) {
	sc := newSectionCollector(t.TempDir())
	sc.Start()

	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			sc.Stop()
		}()
	}
	stopped := make(chan struct{})
	go func() {
		wg.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent Stop calls did not finish (possible deadlock)")
	}

	select {
	case <-sc.done:
	default:
		t.Error("background loop did not exit after Stop")
	}

	sc.Stop()
	sc.Stop()
}

func TestIssue1154SectionCollectorLifecycleEdges(t *testing.T) {
	sc := newSectionCollector(t.TempDir())
	sc.Start()
	sc.Start()
	doneSignal := make(chan struct{})
	go func() {
		sc.Stop()
		close(doneSignal)
	}()
	select {
	case <-doneSignal:
	case <-time.After(15 * time.Second):
		t.Fatal("Stop after duplicate Start hung")
	}

	sc2 := newSectionCollector(t.TempDir())
	finished := make(chan struct{})
	go func() {
		sc2.Stop()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("Stop without Start hung waiting for done")
	}

	sc2.Start()
	select {
	case <-sc2.done:
	case <-time.After(15 * time.Second):
		t.Fatal("loop started after Stop did not observe closed stop channel")
	}
}

func TestIssue1154GlobalCollectorInitStopSnapshotRaceStress(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	defer StopGlobalSectionCollector()

	dirs := []string{dirA, dirB}
	const workers = 6
	const iterations = 12
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				select {
				case <-stopCh:
					return
				default:
				}
				switch w % 3 {
				case 0:
					InitGlobalSectionCollector(dirs[w%len(dirs)])
				case 1:
					GlobalSectionSnapshot()
				default:
					StopGlobalSectionCollector()
				}
				time.Sleep(time.Millisecond)
			}
		}(w)
	}
	allDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(allDone)
	}()
	select {
	case <-allDone:
	case <-time.After(60 * time.Second):
		close(stopCh)
		t.Fatal("global collector stress test exceeded deadline")
	}

	InitGlobalSectionCollector(dirA)
	if _, ok := GlobalSectionSnapshot(); !ok {
		t.Fatal("expected available snapshot after final Init")
	}
}

// ---- from zz_issue4564_test.go ----

func TestIssue4564_LatePublisherRebindsAfterRollover(t *testing.T) {
	h := NewTunnelHost()
	broker := tunnel.NewBroker(nil)

	h.markActive()
	h.pushTextEvent(broker, "hello")

	h.mu.Lock()
	first := h.currentMsgID
	h.mu.Unlock()
	if first == "" {
		t.Fatal("first push should have allocated a message ID")
	}

	h.rollover(broker, true)

	h.mu.Lock()
	marked := h.finalized[first]
	h.mu.Unlock()
	if !marked {
		t.Fatalf("rollover must mark %q finalized before Done goes out (#4564)", first)
	}

	h.markActive()
	h.pushTextEvent(broker, "late")
	h.mu.Lock()
	second := h.currentMsgID
	h.mu.Unlock()
	if second == first {
		t.Fatalf("#4564: late push reused the finalized ID %q - text appended to a done message", second)
	}
}

func TestIssue4564_ConcurrentPushAndRolloverNoDoneAfterAppend(t *testing.T) {
	h := NewTunnelHost()
	broker := tunnel.NewBroker(nil)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				h.markActive()
				h.pushTextEvent(broker, "x")
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				h.rollover(broker, true)
			}
		}()
	}
	wg.Wait()

	h.mu.Lock()
	cur, marked := h.currentMsgID, h.finalized[h.currentMsgID]
	h.mu.Unlock()
	if cur != "" && marked {
		t.Fatalf("#4564: current ID %q is marked finalized - a later push would append to a done message", cur)
	}
}

// ---- from zz_issue5764_test.go ----

// #5764: failStreak/breakerUntil are shared by the sweep and loop goroutines
// (both run curateBatchLoop). All access must be guarded - the old
// unsynchronized read-modify-write was a -race-detected data race.

func TestIssue5764_BreakerOpensAfterThreeFailedPasses(t *testing.T) {
	withTestHome(t)
	fake := &fakeCuratorProvider{err: errors.New("llm down")}
	cur := NewMemoryCurator(nil, nil, fake, MemoryCuratorOptions{DisableSweep: true})
	batch := []memory.ChangeEvent{{Scope: "project", Op: "save", Key: "k"}}

	cur.curateBatchLoop(context.Background(), batch)
	cur.curateBatchLoop(context.Background(), batch)
	if d := cur.breakerWait(); d != 0 {
		t.Fatalf("breaker should stay closed before %d consecutive failures, open for %v", memoryCuratorBreakerAfter, d)
	}

	cur.curateBatchLoop(context.Background(), batch)
	d := cur.breakerWait()
	if d <= 0 || d > memoryCuratorBreakerCooloff {
		t.Fatalf("breaker should be OPEN for ~%s after %d consecutive failures, got %v",
			memoryCuratorBreakerCooloff, memoryCuratorBreakerAfter, d)
	}
}

func TestIssue5764_SuccessfulPassResetsStreak(t *testing.T) {
	withTestHome(t)
	cur := NewMemoryCurator(nil, nil, nil, MemoryCuratorOptions{DisableSweep: true})

	if tripped, _ := cur.noteFailedPass(); tripped {
		t.Fatal("breaker must not trip at streak 1")
	}
	if tripped, _ := cur.noteFailedPass(); tripped {
		t.Fatal("breaker must not trip at streak 2")
	}
	if d := cur.breakerWait(); d != 0 {
		t.Fatalf("breaker should be closed at streak 2, open for %v", d)
	}

	cur.resetFailStreak()
	if tripped, _ := cur.noteFailedPass(); tripped {
		t.Fatal("breaker must not trip at streak 1 after reset")
	}
	if d := cur.breakerWait(); d != 0 {
		t.Fatalf("breaker should be closed after reset+1 failure, open for %v", d)
	}
}

// TestIssue5764_ConcurrentPassesGuardBreakerState mirrors the production
// overlap (sweep goroutine running a chunk while the event loop runs a
// debounced batch): concurrent curateBatchLoop calls plus a concurrent
// breaker reader. Run under -race - the pre-fix code fails this test's
// read/write on failStreak; functionally, 4 failed passes must open the
// breaker with no lost updates.
func TestIssue5764_ConcurrentPassesGuardBreakerState(t *testing.T) {
	withTestHome(t)
	fake := &fakeCuratorProvider{err: errors.New("llm down")}
	cur := NewMemoryCurator(nil, nil, fake, MemoryCuratorOptions{DisableSweep: true})
	batch := []memory.ChangeEvent{{Scope: "project", Op: "save", Key: "k"}}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cur.curateBatchLoop(context.Background(), batch)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cur.breakerWait() > memoryCuratorBreakerCooloff {
				t.Error("breakerWait must never exceed the cooloff window")
				return
			}
		}
	}()
	wg.Wait()

	if d := cur.breakerWait(); d <= 0 {
		t.Fatal("breaker should be open after 4 concurrent failed passes (no lost streak updates)")
	}
}
