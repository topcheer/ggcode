package tool

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

// liveStreamsRunning reports how many platform capture streams this process
// holds (macOS: ScreenCaptureKit streams; polling backends hold none). The
// live ring tests check it is back to 0 once the ring stopped.
var liveStreamsRunning = func() int { return 0 }

// useRealScreenRing points the ring at the platform's real backend for one
// test (ScreenCaptureKit stream on macOS, polling GDI/X11 grabs elsewhere),
// shortens the idle stop, and tears everything down afterwards.
func useRealScreenRing(t *testing.T) {
	t.Helper()
	if nativeScreenRingSource() == nil {
		t.Skip("no in-process capture on this platform/session (no Screen Recording permission or no interactive desktop)")
	}
	oldSrc, oldIdle := screenRingSourceFn, screenRingIdle
	screenRingSourceFn = nativeScreenRingSource
	screenRingIdle = 200 * time.Millisecond
	t.Cleanup(func() {
		theScreenRing.stop(true)
		screenRingSourceFn, screenRingIdle = oldSrc, oldIdle
		if n := liveStreamsRunning(); n != 0 {
			t.Errorf("capture streams left running: %d", n)
		}
	})
}

// TestScreenRingLiveFeedsFrames runs the real ring: the first frame arrives,
// the loop keeps running without failures, a fresh frame stands in for a
// probe, and the idle stop releases everything.
func TestScreenRingLiveFeedsFrames(t *testing.T) {
	useRealScreenRing(t)
	start := time.Now()
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("ring: the real backend produced no first frame")
	}
	defer release()
	firstFrame := time.Since(start)
	f := ring.Ring.Newest()
	if f == nil || len(f.Thumb) == 0 || len(f.JPEG) == 0 {
		t.Fatalf("first frame: %+v thumb=%d jpeg=%d", f, len(f.Thumb), len(f.JPEG))
	}
	if f.Width > screenRingEdge {
		t.Errorf("ring frame %dx%d exceeds max edge %d", f.Width, f.Height, screenRingEdge)
	}
	if n := liveStreamsRunning(); n > 1 {
		t.Errorf("streams running: %d want at most 1", n)
	}
	time.Sleep(900 * time.Millisecond)
	stats := ring.Stats()
	t.Logf("ring: backend=%s first frame in %v; stats grabs=%d kept=%d verified=%d failures=%d grab=%.1fms encode=%.1fms",
		stats.Backend, firstFrame.Round(time.Millisecond), stats.Grabs, stats.Kept, stats.Verified, stats.Failures, stats.LastGrabMS, stats.LastEncodeMS)
	if stats.Failures != 0 {
		t.Errorf("ring loop failures: %+v", stats)
	}
	if stats.Grabs < 2 {
		t.Errorf("ring loop barely ran: %+v", stats)
	}
	// A fresh ring frame stands in for a probe without a grab; a still screen
	// pushes nothing, so the newest frame may be stale and the probe falls
	// back to a grab: either way the probe yields a frame with its source.
	if ff := ringFreshFrame(ring); ff != nil {
		t.Logf("ring frame fresh: age %v", time.Since(ff.Captured).Round(time.Millisecond))
	}
	rec, ok := screenWatchProbeAt(context.Background())
	if !ok || len(rec.Thumb) == 0 || (rec.Source != frameSourceRing && rec.Source != frameSourceProbe) {
		t.Errorf("screenWatchProbeAt with a running ring: ok=%v source=%q thumb=%d", ok, rec.Source, len(rec.Thumb))
	}
	t.Logf("screenWatchProbeAt served from %s", rec.Source)
	// The settle reads the ring: a still screen yields the fixed ceiling.
	p := desktopParams{Action: "click", SettleMs: 200, settle: &settleInput{ring: ring, postedAt: time.Now()}}
	out := settleDesktop(context.Background(), p, nil)
	if !out.Tracked {
		t.Fatalf("settle not tracked with the ring: %+v", out)
	}
	t.Logf("ring settle: changed=%v waited=%v", out.Changed, out.Waited.Round(time.Millisecond))
	// Idle stop releases the backend.
	release()
	release = func() {}
	deadline := time.Now().Add(3 * time.Second)
	for screenRingActive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if screenRingActive() {
		t.Fatal("ring still active after the idle period")
	}
	if n := liveStreamsRunning(); n != 0 {
		t.Errorf("streams running after the ring stopped: %d", n)
	}
	if screen.DiffScore(f.Thumb, f.Thumb) != 0 {
		t.Error("thumbnail self-difference must be zero")
	}
}
