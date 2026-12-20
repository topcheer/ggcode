package screen

import (
	"context"
	"image"
	"image/color"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pushGrabber fakes a ScreenCaptureKit stream: the first Grab returns the
// frame, later ones block until ctx ends and return ErrNoFrame (a still
// screen), unless released is closed. It records the deadline it was given.
type pushGrabber struct {
	calls       int32
	img         image.Image
	frameAt     time.Time
	deadline    time.Time
	hadDeadline bool
	release     chan struct{}
}

func (p *pushGrabber) Name() string { return "push" }

func (p *pushGrabber) LastFrameTime() time.Time { return p.frameAt }

func (p *pushGrabber) Grab(ctx context.Context, _ DisplayGeometry, _ int) (image.Image, error) {
	if atomic.AddInt32(&p.calls, 1) == 1 {
		p.deadline, p.hadDeadline = ctx.Deadline()
		return p.img, nil
	}
	select {
	case <-ctx.Done():
		return nil, ErrNoFrame
	case <-p.release:
		return p.img, nil
	}
}

func TestCapturerNoFrameVerifiesPrevious(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	g := &pushGrabber{img: solidImage(320, 200, color.RGBA{R: 90, G: 90, B: 90, A: 255}), release: make(chan struct{})}
	c := NewCapturer(g, DisplayGeometry{ID: 1, WidthPt: 640, HeightPt: 400, Scale: 2})
	c.FPS = 50 // 20 ms interval: the bounded wait ends quickly
	c.Now = func() time.Time { return now }

	f, err := c.CaptureOnce(context.Background())
	if err != nil || f == nil {
		t.Fatalf("first CaptureOnce: f=%v err=%v", f, err)
	}
	// The deadline is on the real clock (context uses time.Now, not c.Now):
	// it must exist and sit about one interval (20 ms) ahead.
	if wait := time.Until(g.deadline); !g.hadDeadline || wait <= 0 || wait > 2*time.Second {
		t.Errorf("grab deadline: had=%v wait=%v (the push wait must be bounded to the frame interval)", g.hadDeadline, wait)
	}
	if f.T != now || !f.Captured.Equal(now) {
		// The fake reports no frame time for the first frame (zero), so the
		// loop's clock is used.
		t.Logf("first frame stamped with the loop clock: T=%v", f.T)
	}

	now = now.Add(40 * time.Millisecond)
	before := c.Ring.Newest().VerifiedT
	f2, err := c.CaptureOnce(context.Background())
	if err != nil {
		t.Fatalf("still-screen CaptureOnce: %v (ErrNoFrame must be swallowed)", err)
	}
	if f2 != nil {
		t.Fatalf("still-screen CaptureOnce kept a frame: %+v", f2)
	}
	stats := c.Stats()
	if stats.Failures != 0 || stats.Verified != 1 || stats.Grabs != 2 {
		t.Errorf("stats: %+v want grabs=2 verified=1 failures=0", stats)
	}
	if newest := c.Ring.Newest(); newest == nil || !newest.VerifiedT.After(before) {
		t.Errorf("previous frame not verified: before=%v newest=%+v", before, newest)
	}

	// A real failure after a kept frame is still a failure.
	atomic.StoreInt32(&g.calls, 0)
	g2 := &fakeGrabber{img: func() image.Image { return nil }, err: context.Canceled}
	c2 := NewCapturer(g2, c.Display)
	c2.Now = func() time.Time { return now }
	if _, err := c2.CaptureOnce(context.Background()); err == nil {
		t.Fatal("cancelled grab: got nil error want the error")
	}
	if c2.Stats().Failures != 1 || c2.Stats().Verified != 0 {
		t.Errorf("cancelled grab counted wrong: %+v", c2.Stats())
	}
}

func TestCapturerStampsBackendFrameTime(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC)
	arrived := now.Add(-150 * time.Millisecond) // pushed before the loop got to it
	g := &pushGrabber{img: solidImage(320, 200, color.RGBA{R: 10, G: 200, B: 10, A: 255}), frameAt: arrived, release: make(chan struct{})}
	c := NewCapturer(g, DisplayGeometry{ID: 1, WidthPt: 640, HeightPt: 400, Scale: 2})
	c.Now = func() time.Time { return now }

	f, err := c.CaptureOnce(context.Background())
	if err != nil || f == nil {
		t.Fatalf("CaptureOnce: f=%v err=%v", f, err)
	}
	if !f.T.Equal(arrived) || !f.Captured.Equal(arrived) {
		t.Errorf("frame stamped with the loop clock: T=%v Captured=%v want %v", f.T, f.Captured, arrived)
	}
	if !f.VerifiedT.Equal(now) {
		t.Errorf("VerifiedT=%v want the loop clock %v", f.VerifiedT, now)
	}
	// A frame pushed before the action was posted does not count as its
	// result, so a settle posted at now finds no change.
	if ShowsAfter(f, now, nil) {
		t.Errorf("frame arrived %v counts as after %v", arrived, now)
	}
	if len(f.Thumb) == 0 {
		t.Errorf("kept frame carries no thumbnail for the change watchers")
	}
}

// TestCapturerStartGrabsImmediately pins the loop pacing: the first grab runs
// at once (the old ticker waited a full interval first) and the loop ends
// with its context.
func TestCapturerStartGrabsImmediately(t *testing.T) {
	img := solidImage(320, 200, color.RGBA{R: 50, G: 50, B: 50, A: 255})
	var mu sync.Mutex
	seen := 0
	g := &fakeGrabber{img: func() image.Image {
		mu.Lock()
		seen++
		mu.Unlock()
		return img
	}}
	c := NewCapturer(g, DisplayGeometry{ID: 1, WidthPt: 640, HeightPt: 400, Scale: 2})
	c.FPS = 0.5 // 2 s interval: a ticker-based loop would never grab in time
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Start(ctx)
	}()
	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		n := seen
		mu.Unlock()
		if n >= 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("Start did not grab within 2 s: the first grab is not immediate")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not stop with its context")
	}
}
