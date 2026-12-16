package screen

import (
	"context"
	"errors"
	"image"
	"image/color"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeGrabber struct {
	name  string
	calls int32
	mu    sync.Mutex
	img   func() image.Image
	err   error
}

func (f *fakeGrabber) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *fakeGrabber) Name() string {
	if f.name == "" {
		return "fake"
	}
	return f.name
}

func (f *fakeGrabber) Grab(_ context.Context, _ DisplayGeometry, _ int) (image.Image, error) {
	atomic.AddInt32(&f.calls, 1)
	f.mu.Lock()
	err, img := f.err, f.img
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if img == nil {
		return nil, nil
	}
	return img(), nil
}

func TestCapturerKeepsChangedAndSkipsIdentical(t *testing.T) {
	base := solidImage(640, 400, color.RGBA{R: 120, G: 120, B: 120, A: 255})
	edited := solidImage(640, 400, color.RGBA{R: 120, G: 120, B: 120, A: 255})
	fillRect(edited, Rect{X: 100, Y: 100, W: 200, H: 40}, color.RGBA{R: 255, G: 255, B: 255, A: 255})

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	var current image.Image = base
	g := &fakeGrabber{img: func() image.Image { return current }}
	d := DisplayGeometry{ID: 1, WidthPt: 1280, HeightPt: 800, Scale: 2}
	c := NewCapturer(g, d)
	c.Now = func() time.Time { return now }

	ctx := context.Background()
	f, err := c.CaptureOnce(ctx)
	if err != nil || f == nil {
		t.Fatalf("first capture: got %+v err=%v", f, err)
	}
	if !f.Changed || f.Seq != 1 || f.Width != 640 || f.Height != 400 || len(f.JPEG) == 0 {
		t.Errorf("first frame: got changed=%v seq=%d %dx%d jpeg=%d", f.Changed, f.Seq, f.Width, f.Height, len(f.JPEG))
	}
	if f.ChangedRect == nil || f.ChangedRect.W != 640 || f.ChangedRect.H != 400 {
		t.Errorf("first frame rect: got %+v want full frame", f.ChangedRect)
	}
	if f.Meta["backend"] != "fake" {
		t.Errorf("frame meta backend: got %v want fake", f.Meta["backend"])
	}

	// Identical pixels 100 ms later: skipped, newest frame stamped verified.
	now = now.Add(100 * time.Millisecond)
	f, err = c.CaptureOnce(ctx)
	if err != nil || f != nil {
		t.Fatalf("unchanged capture: got %+v err=%v want nil,nil", f, err)
	}
	if n := c.Ring.Newest(); n == nil || n.Seq != 1 || !n.VerifiedT.Equal(now) {
		t.Errorf("verified stamp: got %+v want seq 1 verified at %v", n, now)
	}
	if c.Ring.Seq() != 1 {
		t.Errorf("ring seq after skip: got %d want 1", c.Ring.Seq())
	}

	// Changed pixels: kept with a changed rect around the edited block.
	current = edited
	now = now.Add(100 * time.Millisecond)
	f, err = c.CaptureOnce(ctx)
	if err != nil || f == nil {
		t.Fatalf("changed capture: got %+v err=%v", f, err)
	}
	if !f.Changed || f.ChangedRect == nil {
		t.Fatalf("changed frame: got changed=%v rect=%+v", f.Changed, f.ChangedRect)
	}
	if r := f.ChangedRect; r.X > 110 || r.Y > 110 || r.X+r.W < 290 || r.Y+r.H < 140 {
		t.Errorf("changed rect: got %+v want to cover 100,100 200x40", r)
	}
	if f.Seq != 2 {
		t.Errorf("changed frame seq: got %d want 2", f.Seq)
	}

	// Identical again, 3 s later: heartbeat keeps it with changed=false.
	now = now.Add(3 * time.Second)
	f, err = c.CaptureOnce(ctx)
	if err != nil || f == nil {
		t.Fatalf("heartbeat capture: got %+v err=%v", f, err)
	}
	if f.Changed {
		t.Errorf("heartbeat frame: got changed=true want false")
	}
	if f.Seq != 3 {
		t.Errorf("heartbeat frame seq: got %d want 3", f.Seq)
	}

	stats := c.Stats()
	if stats.Grabs != 4 || stats.Kept != 3 || stats.Failures != 0 || stats.Backend != "fake" {
		t.Errorf("stats: got %+v want grabs=4 kept=3 failures=0", stats)
	}
}

func TestCapturerDownscaleAndDefaultMaxEdge(t *testing.T) {
	big := solidImage(2000, 1000, color.RGBA{R: 50, G: 50, B: 50, A: 255})
	g := &fakeGrabber{img: func() image.Image { return big }}
	c := NewCapturer(g, DisplayGeometry{})
	c.MaxEdge = 500
	c.JPEGQuality = 60
	f, err := c.CaptureOnce(context.Background())
	if err != nil || f == nil {
		t.Fatalf("capture: got %+v err=%v", f, err)
	}
	if f.Width != 500 || f.Height != 250 {
		t.Errorf("downscaled frame: got %dx%d want 500x250", f.Width, f.Height)
	}
	// Default max edge caps a Retina display grab at 1280.
	if got := NewCapturer(g, DisplayGeometry{}).MaxEdge; got != DefaultMaxEdge {
		t.Errorf("default max edge: got %d want %d", got, DefaultMaxEdge)
	}
}

func TestCapturerErrors(t *testing.T) {
	c := NewCapturer(nil, DisplayGeometry{})
	if _, err := c.CaptureOnce(context.Background()); err == nil {
		t.Error("nil backend: got nil error want error")
	}
	boom := errors.New("permission revoked")
	c = NewCapturer(&fakeGrabber{err: boom}, DisplayGeometry{ID: 3})
	if _, err := c.CaptureOnce(context.Background()); !errors.Is(err, boom) {
		t.Errorf("backend error: got %v want %v", err, boom)
	}
	stats := c.Stats()
	if stats.Failures != 1 || stats.LastError != boom.Error() || stats.Kept != 0 {
		t.Errorf("failure stats: got %+v", stats)
	}
	c = NewCapturer(&fakeGrabber{}, DisplayGeometry{})
	if _, err := c.CaptureOnce(context.Background()); err == nil {
		t.Error("nil image: got nil error want error")
	}
}

func TestCapturerStartLoopStopsOnCancel(t *testing.T) {
	base := solidImage(320, 200, color.RGBA{R: 20, G: 20, B: 20, A: 255})
	g := &fakeGrabber{img: func() image.Image { return base }}
	c := NewCapturer(g, DisplayGeometry{ID: 1})
	c.FPS = 50
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c.Start(ctx)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for c.Ring.Newest() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.Ring.Newest() == nil {
		t.Fatal("loop did not keep a frame")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not stop on cancel")
	}
	if atomic.LoadInt32(&g.calls) == 0 {
		t.Error("grabber never called")
	}
}

func TestCapturerStartLoopReportsCaptureLost(t *testing.T) {
	base := solidImage(160, 100, color.RGBA{R: 20, G: 20, B: 20, A: 255})
	g := &fakeGrabber{img: func() image.Image { return base }}
	c := NewCapturer(g, DisplayGeometry{ID: 2})
	c.FPS = 50
	lost := make(chan error, 1)
	c.OnCaptureLost = func(err error) { lost <- err }
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		c.Start(ctx)
		close(done)
	}()
	// Wait for the first kept frame, then break the grabber.
	deadline := time.Now().Add(2 * time.Second)
	for c.Ring.Newest() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	g.setErr(errors.New("stream disabled"))
	select {
	case err := <-lost:
		if err == nil || err.Error() != "stream disabled" {
			t.Errorf("capture lost: got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnCaptureLost not called")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not stop after capture loss")
	}
	// The last kept frame stays readable.
	if n := c.Ring.Newest(); n == nil || n.Seq != 1 {
		t.Errorf("frames after loss: got %+v want seq 1", n)
	}
}

func TestCapturerOnFrameCallback(t *testing.T) {
	base := solidImage(160, 100, color.RGBA{R: 20, G: 20, B: 20, A: 255})
	g := &fakeGrabber{img: func() image.Image { return base }}
	c := NewCapturer(g, DisplayGeometry{ID: 1})
	var got []uint64
	c.OnFrame = func(f *Frame) { got = append(got, f.Seq) }
	ctx := context.Background()
	if _, err := c.CaptureOnce(ctx); err != nil {
		t.Fatal(err)
	}
	c.Gate.Reset()
	if _, err := c.CaptureOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("OnFrame calls: got %v want [1 2]", got)
	}
}
