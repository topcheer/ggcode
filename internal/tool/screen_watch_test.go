package tool

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

func testThumb(v uint8) []uint8 {
	out := make([]uint8, screen.ThumbW*screen.ThumbH)
	for i := range out {
		out[i] = v
	}
	return out
}

// stubProbe replaces screenWatchProbeFn for one test and restores it.
func stubProbe(t *testing.T, fn func(ctx context.Context) ([]uint8, int, int, bool)) {
	t.Helper()
	old := screenWatchProbeFn
	screenWatchProbeFn = fn
	t.Cleanup(func() { screenWatchProbeFn = old })
}

func TestScreenWatchRegistry(t *testing.T) {
	reg := &screenWatchRegistry{}
	if _, ok := reg.latest(); ok {
		t.Error("empty registry: latest() returned a record")
	}
	seq1 := reg.add(testThumb(10), 100, 50, time.Now())
	seq2 := reg.add(testThumb(20), 100, 50, time.Now())
	if seq1 != 1 || seq2 != 2 {
		t.Fatalf("seqs: got %d,%d want 1,2", seq1, seq2)
	}
	rec, ok := reg.get(seq1)
	if !ok || rec.Seq != seq1 || rec.W != 100 || len(rec.Thumb) != len(testThumb(0)) {
		t.Errorf("get(%d): got %+v ok=%v", seq1, rec, ok)
	}
	if _, ok := reg.get(99); ok {
		t.Error("get(99): got ok=true want false")
	}
	if last, ok := reg.latest(); !ok || last.Seq != seq2 {
		t.Errorf("latest: got %+v ok=%v want seq %d", last, ok, seq2)
	}
	if got := reg.add(nil, 0, 0, time.Now()); got != 0 {
		t.Errorf("add(nil): got seq %d want 0", got)
	}
	// Eviction: only the newest screenWatchHistory records stay addressable.
	for i := 0; i < screenWatchHistory+5; i++ {
		reg.add(testThumb(uint8(i)), 100, 50, time.Now())
	}
	if _, ok := reg.get(seq1); ok {
		t.Error("oldest record still addressable after eviction")
	}
	if next := reg.add(testThumb(1), 100, 50, time.Now()); next != uint64(2+screenWatchHistory+5+1) {
		t.Errorf("seq after eviction: got %d want %d", next, 2+screenWatchHistory+5+1)
	}
}

func TestScreenWaitForChangeDetects(t *testing.T) {
	var calls int32
	stubProbe(t, func(context.Context) ([]uint8, int, int, bool) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 {
			return testThumb(100), 1280, 800, true
		}
		return testThumb(200), 1280, 800, true
	})
	res := screenWaitForChange(context.Background(), testThumb(100), 2*time.Second)
	if !res.Changed || res.TimedOut {
		t.Fatalf("wait result: got changed=%v timedOut=%v want changed", res.Changed, res.TimedOut)
	}
	if res.Score < screen.ThumbDefaultThreshold {
		t.Errorf("score: got %v want >= %v", res.Score, screen.ThumbDefaultThreshold)
	}
	if res.Rect == nil || res.Rect.W != 1280 || res.Rect.H != 800 {
		t.Errorf("rect: got %+v want the full 1280x800 frame", res.Rect)
	}
	if n := atomic.LoadInt32(&calls); n != 3 {
		t.Errorf("probe calls: got %d want 3 (two unchanged, then the change)", n)
	}
}

func TestScreenWaitForChangeTimesOut(t *testing.T) {
	var calls int32
	stubProbe(t, func(context.Context) ([]uint8, int, int, bool) {
		atomic.AddInt32(&calls, 1)
		return testThumb(100), 1280, 800, true
	})
	start := time.Now()
	res := screenWaitForChange(context.Background(), testThumb(100), 120*time.Millisecond)
	elapsed := time.Since(start)
	if res.Changed || !res.TimedOut {
		t.Fatalf("wait result: got changed=%v timedOut=%v want timeout", res.Changed, res.TimedOut)
	}
	if elapsed < 120*time.Millisecond {
		t.Errorf("returned after %v, before the 120ms wait elapsed", elapsed)
	}
	if atomic.LoadInt32(&calls) < 2 {
		t.Errorf("probe calls: got %d want >= 2", calls)
	}
}

func TestScreenWaitForChangeStopsOnCancel(t *testing.T) {
	stubProbe(t, func(context.Context) ([]uint8, int, int, bool) {
		return testThumb(100), 1280, 800, true
	})
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(60*time.Millisecond, cancel)
	defer timer.Stop()
	start := time.Now()
	res := screenWaitForChange(ctx, testThumb(100), 5*time.Second)
	if !res.TimedOut {
		t.Error("cancelled wait: got changed=true want timeout")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("cancelled wait took %v, want an early return", time.Since(start))
	}
}

func TestScreenWaitForChangeProbeFailure(t *testing.T) {
	stubProbe(t, func(context.Context) ([]uint8, int, int, bool) {
		return nil, 0, 0, false
	})
	res := screenWaitForChange(context.Background(), testThumb(100), 80*time.Millisecond)
	if res.Changed || !res.TimedOut || len(res.Thumb) != 0 {
		t.Errorf("failed probe wait: got %+v want timeout with no thumbnail", res)
	}
}

func TestWatchSummary(t *testing.T) {
	thumbA, thumbB := testThumb(20), testThumb(20)
	base := &screenFrameRec{Seq: 7, Thumb: testThumb(20)}

	// Same thumbnails: unchanged summary, no rect.
	got := watchSummary(8, base, thumbB, 1280, 800, nil)
	if !strings.Contains(got, "seq: 8 (pass since_seq=8") {
		t.Errorf("summary seq line: got %q", got)
	}
	if !strings.Contains(got, "since seq 7: changed=false score=0.0") {
		t.Errorf("unchanged summary: got %q", got)
	}
	if strings.Contains(got, "rect=") {
		t.Errorf("unchanged summary has a rect: %q", got)
	}

	// Changed thumbnails: diff score and changed rect are reported.
	thumbC := testThumb(80)
	thumbC[0] = 250
	got = watchSummary(9, base, thumbC, 1280, 800, nil)
	if !strings.Contains(got, "since seq 7: changed=true") {
		t.Errorf("changed summary: got %q", got)
	}
	if !strings.Contains(got, "rect=") {
		t.Errorf("changed summary lacks a rect: %q", got)
	}

	// Wait outcomes render their own lines.
	wait := &watchWaitResult{Changed: true, Waited: 44 * time.Millisecond, Rect: &screen.Rect{X: 10, Y: 20, W: 30, H: 40}, Score: 12.5}
	got = watchSummary(10, nil, thumbA, 1280, 800, wait)
	if !strings.Contains(got, "change: detected after 44ms in rect 10,20 30x40 logical (score 12.5)") {
		t.Errorf("detected summary: got %q", got)
	}
	timeout := &watchWaitResult{TimedOut: true, Waited: 500 * time.Millisecond}
	got = watchSummary(11, nil, thumbA, 1280, 800, timeout)
	if !strings.Contains(got, "change: none within 500ms") {
		t.Errorf("timeout summary: got %q", got)
	}
}
