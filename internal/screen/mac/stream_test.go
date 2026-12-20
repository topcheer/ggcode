//go:build darwin && cgo

package mac

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

// TestStreamGrabberFeedsTheRing runs a ScreenCaptureKit stream for a moment
// and checks the capture ring is fed by pushed frames: the first frame is
// kept with a thumbnail and its stream arrival time, a still screen yields
// ErrNoFrame (verified, not failed), and Close stops the stream.
func TestStreamGrabberFeedsTheRing(t *testing.T) {
	if !Permissions().ScreenCapture {
		t.Skip("screen recording permission not granted")
	}
	main, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	g := &StreamGrabber{HideCursor: true, FPS: 4}
	defer g.Close()
	c := screen.NewCapturer(g, main)
	c.MaxEdge = 640
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	f, err := c.CaptureOnce(ctx)
	if err != nil {
		t.Fatalf("first CaptureOnce: %v", err)
	}
	if f == nil || len(f.JPEG) == 0 || len(f.Thumb) == 0 || f.Width > 640 {
		t.Fatalf("first frame: %+v jpeg=%d thumb=%d", f, len(f.JPEG), len(f.Thumb))
	}
	t.Logf("stream first frame: %dx%d jpeg=%d thumb=%d grab=%.1fms total=%v",
		f.Width, f.Height, len(f.JPEG), len(f.Thumb), f.Meta["grab_ms"], time.Since(start))
	if f.Captured.Before(start.Add(-100 * time.Millisecond)) {
		t.Errorf("frame time %v is not the stream arrival after %v", f.Captured, start)
	}

	// A still screen pushes no frame: within a short deadline the ring
	// verifies the previous frame instead of recording a failure.
	short, cancelShort := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelShort()
	f2, err := c.CaptureOnce(short)
	if err != nil && !errors.Is(err, screen.ErrNoFrame) {
		t.Fatalf("still-screen CaptureOnce: %v", err)
	}
	if err != nil && f2 != nil {
		t.Errorf("frame returned together with %v", err)
	}
	if err == nil && f2 == nil {
		t.Log("screen changed during the short window; a frame was kept")
	}
	if stats := c.Stats(); stats.Failures != 0 || stats.Grabs < 1 || stats.Kept < 1 {
		t.Errorf("ring not fed by the stream or no-frame counted as failure: %+v", stats)
	}

	// Run the ring loop for a moment: on a still screen most grabs end in
	// ErrNoFrame (verified), each grab parks on the stream instead of
	// polling the screen, and the per-grab cost stays far below the
	// one-shot capture (~75 ms on this machine).
	loopCtx, stopLoop := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer stopLoop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Start(loopCtx)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("capture loop did not stop with its context")
	}
	stats := c.Stats()
	t.Logf("stream ring stats: grabs=%d kept=%d verified=%d failures=%d grab=%.1fms encode=%.1fms",
		stats.Grabs, stats.Kept, stats.Verified, stats.Failures, stats.LastGrabMS, stats.LastEncodeMS)
	if stats.Failures != 0 {
		t.Errorf("ring loop recorded failures: %+v", stats)
	}
	if stats.Grabs < 2 {
		t.Errorf("ring loop barely ran: %+v", stats)
	}

	// Close ends the stream; a later Grab reports it instead of hanging.
	g.Close()
	closedCtx, cancelClosed := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClosed()
	if _, err := g.Grab(closedCtx, main, 640); err == nil {
		t.Fatal("Grab after Close: got nil error want closed error")
	}
	if n := StreamsRunning(); n != 0 {
		t.Errorf("streams running after Close: %d want 0", n)
	}
}
