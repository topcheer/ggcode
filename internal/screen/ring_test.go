package screen

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestFrameRingBasics(t *testing.T) {
	ring := NewFrameRing(3)
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	if ring.Newest() != nil {
		t.Fatal("empty ring must have no newest frame")
	}
	if got := ring.Latest(2); got != nil {
		t.Errorf("empty Latest: got %v want nil", got)
	}

	// Push assigns increasing sequence numbers and keeps only the newest size frames.
	for i := 1; i <= 5; i++ {
		p := ring.Push(&Frame{T: base.Add(time.Duration(i) * time.Second), Changed: i%2 == 0})
		if p.Seq != uint64(i) {
			t.Errorf("push %d: got seq %d want %d", i, p.Seq, i)
		}
	}
	if ring.Seq() != 5 {
		t.Errorf("seq: got %d want 5", ring.Seq())
	}
	latest := ring.Latest(10)
	if len(latest) != 3 || latest[0].Seq != 3 || latest[2].Seq != 5 {
		t.Errorf("latest: got %d frames first=%d last=%d want 3 (3..5)", len(latest), latest[0].Seq, latest[2].Seq)
	}
	if n := ring.Newest(); n == nil || n.Seq != 5 {
		t.Errorf("newest: got %+v want seq 5", n)
	}
	// Changed frames: 2 and 4 -> changes 2, lastChanged at 4s.
	if ring.Changes() != 2 {
		t.Errorf("changes: got %d want 2", ring.Changes())
	}
	if got := ring.LastChangedT(); !got.Equal(base.Add(4 * time.Second)) {
		t.Errorf("lastChanged: got %v want %v", got, base.Add(4*time.Second))
	}
	// ChangedAfter finds the first changed frame kept after 1.5s. Seq 3..5 are
	// in the ring; only seq 4 (t=4s) is marked changed.
	ca := ring.ChangedAfter(base.Add(1500 * time.Millisecond))
	if ca == nil || ca.Seq != 4 {
		t.Errorf("changedAfter: got %+v want seq 4", ca)
	}
	if ring.ChangedAfter(base.Add(10*time.Second)) != nil {
		t.Error("changedAfter future: got frame want nil")
	}
	if ring.Push(nil) != nil {
		t.Error("push nil: got frame want nil")
	}
	// Latest(0) and Latest(-1) return nothing.
	if got := ring.Latest(0); got != nil {
		t.Errorf("Latest(0): got %v want nil", got)
	}
}

func TestFrameRingCopiesAreIsolated(t *testing.T) {
	ring := NewFrameRing(2)
	now := time.Now()
	ring.Push(&Frame{T: now, Changed: true})
	got := ring.Newest()
	got.VerifiedT = now.Add(time.Hour)
	got.Changed = false
	again := ring.Newest()
	if !again.Changed || again.VerifiedT.Equal(now.Add(time.Hour)) {
		t.Errorf("ring frame was mutated through a getter: %+v", again)
	}
	// Verify stamps only the newest frame.
	ring.Push(&Frame{T: now.Add(time.Second)})
	stamp := now.Add(2 * time.Second)
	ring.Verify(stamp)
	latest := ring.Latest(2)
	if !latest[1].VerifiedT.Equal(stamp) {
		t.Errorf("verify stamp: got %v want %v", latest[1].VerifiedT, stamp)
	}
	if latest[0].VerifiedT.Equal(stamp) {
		t.Error("verify stamped an older frame")
	}
}

func TestFrameRingWaitChangeAfter(t *testing.T) {
	ring := NewFrameRing(8)
	base := time.Now()
	ctx := context.Background()

	// A changed frame that is older than the action does not count.
	ring.Push(&Frame{T: base.Add(-time.Second), Changed: true})
	ring.Push(&Frame{T: base.Add(10 * time.Millisecond), Changed: false})

	done := make(chan *Frame, 1)
	go func() {
		done <- ring.WaitChangeAfter(ctx, base, nil, 2*time.Second)
	}()
	time.Sleep(30 * time.Millisecond)
	select {
	case f := <-done:
		t.Fatalf("wait returned early: %+v", f)
	default:
	}
	want := ring.Push(&Frame{T: base.Add(100 * time.Millisecond), Changed: true})
	got := <-done
	if got == nil || got.Seq != want.Seq {
		t.Fatalf("wait: got %+v want seq %d", got, want.Seq)
	}
}

func TestFrameRingWaitTimeoutAndCancel(t *testing.T) {
	ring := NewFrameRing(4)
	start := time.Now()
	if f := ring.WaitFor(context.Background(), func(*Frame) bool { return true }, 40*time.Millisecond); f != nil {
		t.Errorf("timeout wait: got %+v want nil", f)
	}
	if waited := time.Since(start); waited < 35*time.Millisecond {
		t.Errorf("timeout too short: %v", waited)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if f := ring.WaitFor(ctx, func(*Frame) bool { return true }, time.Second); f != nil {
		t.Errorf("cancelled wait: got %+v want nil", f)
	}
	if f := ring.WaitChangeAfter(ctx, time.Now().Add(-time.Hour), nil, time.Second); f != nil {
		t.Errorf("cancelled change wait: got %+v want nil", f)
	}
	var nilRing *FrameRing
	if f := nilRing.WaitFor(ctx, func(*Frame) bool { return true }, time.Millisecond); f != nil {
		t.Errorf("nil ring wait: got %+v want nil", f)
	}
}

func TestShowsAfterPrefersCapturedClock(t *testing.T) {
	posted := time.Date(2026, 12, 16, 10, 0, 10, 0, time.UTC)
	clientT := posted.Add(-2 * time.Second) // client clock behind session clock
	f := &Frame{T: posted.Add(100 * time.Millisecond), Captured: posted.Add(-5 * time.Second), Changed: true}
	if ShowsAfter(f, posted, nil) != true {
		t.Error("session clock: frame kept after the post must count")
	}
	if ShowsAfter(f, posted, &clientT) != false {
		t.Error("client clock: frame captured before the post must not count")
	}
	late := &Frame{T: posted.Add(10 * time.Millisecond), Captured: posted.Add(-500 * time.Millisecond)}
	if ShowsAfter(late, posted, &clientT) != true {
		t.Error("client clock: frame captured after the client post must count even if kept before ack")
	}
	noCapture := &Frame{T: posted.Add(time.Second)}
	if ShowsAfter(noCapture, posted, &clientT) != true {
		t.Error("frame without Captured falls back to session time")
	}
	if ShowsAfter(nil, posted, nil) != false {
		t.Error("nil frame never shows after")
	}
}

func TestFrameRingConcurrentAccess(t *testing.T) {
	ring := NewFrameRing(8)
	base := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				ring.Push(&Frame{T: base.Add(time.Duration(i) * time.Millisecond), Changed: i%2 == 0})
			}
		}(w)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = ring.Newest()
				_ = ring.Latest(3)
				_ = ring.Changes()
				_ = ring.ChangedAfter(base)
				ring.Verify(base)
			}
		}()
	}
	wg.Wait()
	if ring.Seq() != 800 {
		t.Errorf("seq after concurrent pushes: got %d want 800", ring.Seq())
	}
	if n := len(ring.Latest(100)); n != 8 {
		t.Errorf("ring size after concurrent pushes: got %d want 8", n)
	}
}

func TestFrameRingNotifyWakes(t *testing.T) {
	ring := NewFrameRing(4)
	// A kept frame whose metadata (VerifiedT) arrives later matches only after
	// Notify wakes the waiter; no new push happens.
	ring.Push(&Frame{T: time.Now()})
	done := make(chan *Frame, 1)
	go func() {
		done <- ring.WaitFor(context.Background(), func(f *Frame) bool { return !f.VerifiedT.IsZero() }, 5*time.Second)
	}()
	time.Sleep(20 * time.Millisecond)
	stamp := time.Now()
	ring.Verify(stamp)
	ring.Notify()
	select {
	case f := <-done:
		if f == nil || !f.VerifiedT.Equal(stamp) {
			t.Errorf("notify wait: got %+v want verified at %v", f, stamp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notify did not wake the waiter")
	}
}

func TestFrameRingWaitTimesOutWithoutNotify(t *testing.T) {
	ring := NewFrameRing(4)
	ring.Push(&Frame{T: time.Now()})
	start := time.Now()
	if f := ring.WaitFor(context.Background(), func(f *Frame) bool { return f.Seq == 99 }, 120*time.Millisecond); f != nil {
		t.Errorf("wait: got %+v want nil", f)
	}
	if waited := time.Since(start); waited < 100*time.Millisecond || waited > 2*time.Second {
		t.Errorf("wait timeout: waited %v want ~120ms", waited)
	}
}
