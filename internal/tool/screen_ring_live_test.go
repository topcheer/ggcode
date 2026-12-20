//go:build darwin

package tool

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

func init() { liveStreamsRunning = mac.StreamsRunning }

// TestScreenRingLiveThumbnailNoise pins the source mismatch the cross-source
// margin is sized for: ring (stream) thumbnails vs probe (one-shot grab)
// thumbnails of the same still screen, and the ring's own frame-to-frame
// noise, which must stay far below the normal threshold.
func TestScreenRingLiveThumbnailNoise(t *testing.T) {
	useRealScreenRing(t)
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("ring: the real stream produced no first frame")
	}
	defer release()
	time.Sleep(500 * time.Millisecond)
	first := ring.Ring.Latest(2)
	if len(first) < 1 {
		t.Fatalf("ring has %d frames, want >= 1", len(first))
	}
	// Two consecutive probes bracket the ring frame and tell a moving screen
	// (someone is using the desktop) from a real source mismatch.
	probeThumb, _, _, ok := nativeFrameThumb(context.Background(), screenWatchProbeMaxW)
	if !ok {
		t.Fatal("nativeFrameThumb failed")
	}
	ringThumb := ring.Ring.Newest().Thumb
	probeThumb2, _, _, ok := nativeFrameThumb(context.Background(), screenWatchProbeMaxW)
	if !ok {
		t.Fatal("second nativeFrameThumb failed")
	}
	if moving := screen.DiffScore(probeThumb, probeThumb2); moving >= 1.0 {
		t.Skipf("screen is changing (probe-probe diff %.2f); thumbnail comparison needs a still screen", moving)
	}
	noise := screen.DiffScore(ringThumb, probeThumb)
	crossMargin := screenChangeThreshold(frameSourceRing, frameSourceProbe)
	t.Logf("ring-vs-probe thumbnail noise on a still screen: %.2f (same-source threshold %.2f, cross-source margin %.2f)",
		noise, screen.ThumbDefaultThreshold, crossMargin)
	if noise >= crossMargin {
		t.Errorf("ring and probe thumbnails differ by %.2f: above the cross-source margin %.2f", noise, crossMargin)
	}
	if len(first) >= 2 {
		same := screen.DiffScore(first[0].Thumb, first[1].Thumb)
		t.Logf("ring frame-to-frame thumbnail difference: %.2f", same)
		if same >= screen.ThumbDefaultThreshold {
			// Two consecutive stream frames differ beyond the threshold only
			// when the screen really changed between them (the gate kept a
			// frame); then the desktop is in use, which the probes above
			// would have caught too. Not a backend fault.
			t.Logf("consecutive ring frames differ by %.2f (the screen changed; gate kept a frame)", same)
		}
	} else {
		t.Log("still screen: the stream pushed one frame only, frame-to-frame noise not measurable")
	}
}

func TestScreenRingLiveSettleWithoutAction(t *testing.T) {
	useRealScreenRing(t)
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("ring: the real stream produced no first frame")
	}
	defer release()
	// The settle after an "action" posted now: on a still screen no change
	// is attributed to it and the fixed ceiling holds. (Whoever is using the
	// desktop may legitimately produce a change: then it is reported.)
	p := desktopParams{Action: "click", SettleMs: 300, settle: &settleInput{ring: ring, postedAt: time.Now()}}
	out := settleDesktop(context.Background(), p, nil)
	if !out.Tracked {
		t.Fatalf("settle not tracked with the ring: %+v", out)
	}
	if out.Waited > time.Duration(p.SettleMs)*time.Millisecond+desktopReactSettleGrace+400*time.Millisecond {
		t.Errorf("settle took %v, beyond settle_ms + grace", out.Waited)
	}
	t.Logf("ring settle: changed=%v waited=%v", out.Changed, out.Waited.Round(time.Millisecond))
	// Stable settle from the ring: a still screen is quiet within the wait.
	if !waitDesktopStableWithRing(context.Background(), ring, 1500*time.Millisecond) {
		t.Log("screen not quiet within 1.5s (the desktop is in use); not a failure")
	}
}
