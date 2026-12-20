package tool

import (
	"context"
	"errors"
	goimage "image"
	"image/color"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

// fakeStreamGrabber fakes a push stream: frames injected with push are
// handed to the capture loop one per Grab; with none pending Grab parks until
// the (interval-bounded) context ends and reports ErrNoFrame like a still
// ScreenCaptureKit stream. Close stops it.
type fakeStreamGrabber struct {
	frames    chan goimage.Image
	closed    chan struct{}
	closeOnce sync.Once
}

func newFakeStreamGrabber() *fakeStreamGrabber {
	return &fakeStreamGrabber{frames: make(chan goimage.Image, 1), closed: make(chan struct{})}
}

func (f *fakeStreamGrabber) Name() string { return "fake-stream" }

func (f *fakeStreamGrabber) Grab(ctx context.Context, _ screen.DisplayGeometry, _ int) (goimage.Image, error) {
	select {
	case img := <-f.frames:
		return img, nil
	case <-f.closed:
		return nil, errors.New("fake stream closed")
	case <-ctx.Done():
		return nil, screen.ErrNoFrame
	}
}

func (f *fakeStreamGrabber) Close() { f.closeOnce.Do(func() { close(f.closed) }) }

func (f *fakeStreamGrabber) push(img goimage.Image) {
	select {
	case f.frames <- img:
	case <-f.closed:
	}
}

// stubScreenRing installs a fake stream as the ring backend for one test,
// shortens the ring's bounds, and tears the ring down afterwards.
func stubScreenRing(t *testing.T, firstFrame goimage.Image) *fakeStreamGrabber {
	t.Helper()
	g := newFakeStreamGrabber()
	if firstFrame != nil {
		g.push(firstFrame)
	}
	oldSrc, oldIdle, oldFirst := screenRingSourceFn, screenRingIdle, screenRingFirstFrame
	screenRingSourceFn = func() *screenRingSource {
		return &screenRingSource{grabber: g, display: screen.DisplayGeometry{ID: 7, X: 0, Y: 0, WidthPt: 1280, HeightPt: 800, Scale: 1}}
	}
	screenRingIdle = 60 * time.Millisecond
	screenRingFirstFrame = 700 * time.Millisecond
	t.Cleanup(func() {
		theScreenRing.stop(true)
		screenRingSourceFn, screenRingIdle, screenRingFirstFrame = oldSrc, oldIdle, oldFirst
	})
	return g
}

func ringTestImage(base uint8, rect *screen.Rect) goimage.Image {
	img := ringSolid(base)
	if rect != nil {
		fillRingRect(img, *rect, 255)
	}
	return img
}

func ringSolid(v uint8) *goimage.RGBA {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 640, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	return img
}

func fillRingRect(img *goimage.RGBA, r screen.Rect, v uint8) {
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			img.Set(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
}

func TestScreenRingAcquireSharesAndStopsWhenIdle(t *testing.T) {
	g := stubScreenRing(t, ringTestImage(80, nil))
	ring, release, ok := screenRingAcquire()
	if !ok || ring == nil {
		t.Fatal("acquire: ring not available with a fake stream that has a first frame")
	}
	if ring.Ring.Newest() == nil {
		t.Fatal("acquire returned before the first frame existed")
	}
	// A second consumer shares the same ring.
	ring2, release2, ok := screenRingAcquire()
	if !ok || ring2 != ring {
		t.Fatalf("second acquire: ok=%v got another ring", ok)
	}
	if screenRingActive() != true {
		t.Error("ring not reported active")
	}
	release()
	if !screenRingActive() {
		t.Fatal("ring stopped while a consumer still holds it")
	}
	// Release is idempotent: a double release must not stop the ring early.
	release()
	if !screenRingActive() {
		t.Fatal("double release stopped the ring while a consumer still holds it")
	}
	release2()
	deadline := time.Now().Add(2 * time.Second)
	for screenRingActive() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if screenRingActive() {
		t.Fatal("ring still running after the last release and the idle period")
	}
	select {
	case <-g.closed:
	default:
		t.Fatal("stream grabber not closed when the ring stopped")
	}
	// A later consumer starts a fresh ring from a fresh stream (the old
	// grabber was closed with the ring, like a stopped ScreenCaptureKit
	// stream).
	g2 := newFakeStreamGrabber()
	g2.push(ringTestImage(80, nil))
	screenRingSourceFn = func() *screenRingSource {
		return &screenRingSource{grabber: g2, display: screen.DisplayGeometry{ID: 7, WidthPt: 1280, HeightPt: 800, Scale: 1}}
	}
	ring3, release3, ok := screenRingAcquire()
	if !ok || ring3 == nil || ring3 == ring {
		t.Fatalf("re-acquire after idle stop: ok=%v", ok)
	}
	release3()
}

func TestScreenRingFallsBackWithoutFirstFrame(t *testing.T) {
	stubScreenRing(t, nil) // a stream that never delivers a frame
	start := time.Now()
	ring, release, ok := screenRingAcquire()
	if ok || ring != nil || release != nil {
		t.Fatalf("acquire without a first frame: ok=%v ring=%v (want the probe fallback)", ok, ring != nil)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("fallback took %v", waited)
	}
	if screenRingActive() {
		t.Error("a ring without frames was left running")
	}
}

func TestScreenRingStreamLostDropsRing(t *testing.T) {
	g := stubScreenRing(t, ringTestImage(80, nil))
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("acquire failed")
	}
	defer release()
	// The stream dies (permission revoked / display removed): the capture
	// loop reports it, the ring drops itself, and the next consumer starts a
	// fresh one instead of reading stale frames.
	g.Close()
	deadline := time.Now().Add(2 * time.Second)
	for screenRingActive() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if screenRingActive() {
		t.Fatal("ring still active after its stream was lost")
	}
	_ = ring
}

func TestSettleDesktopUsesRingForFixedMode(t *testing.T) {
	g := stubScreenRing(t, ringTestImage(80, nil))
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("acquire failed")
	}
	defer release()
	// The action is posted, the UI reacts ~60 ms later with a visible
	// change; the settle must return shortly after that change instead of
	// waiting the full settle_ms.
	p := desktopParams{Action: "click", SettleMs: 2000, settle: &settleInput{ring: ring, postedAt: time.Now()}}
	go func() {
		time.Sleep(60 * time.Millisecond)
		g.push(ringTestImage(80, &screen.Rect{X: 100, Y: 100, W: 300, H: 120}))
	}()
	start := time.Now()
	out := settleDesktop(context.Background(), p, nil)
	if !out.Tracked || !out.Changed {
		t.Fatalf("settle outcome: %+v want tracked+changed", out)
	}
	if out.Waited > 1500*time.Millisecond {
		t.Errorf("settle waited %v with a change at 60 ms (want the grace, not settle_ms)", out.Waited)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("settle call took %v", elapsed)
	}
	// No reaction: the settle keeps the fixed ceiling and reports it.
	p2 := desktopParams{Action: "click", SettleMs: 250, settle: &settleInput{ring: ring, postedAt: time.Now()}}
	out = settleDesktop(context.Background(), p2, nil)
	if !out.Tracked || out.Changed {
		t.Fatalf("still settle outcome: %+v want tracked+unchanged", out)
	}
	if out.Waited < 200*time.Millisecond {
		t.Errorf("still settle returned early (%v): the fixed ceiling was not kept", out.Waited)
	}
}

func TestWaitDesktopStableWithRing(t *testing.T) {
	g := stubScreenRing(t, ringTestImage(80, nil))
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("acquire failed")
	}
	defer release()
	// A UI that keeps changing: not stable within the wait.
	stop := make(chan struct{})
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			g.push(ringTestImage(80, &screen.Rect{X: 10 * (i % 20), Y: 10, W: 200, H: 100}))
			time.Sleep(40 * time.Millisecond)
		}
	}()
	if waitDesktopStableWithRing(context.Background(), ring, 300*time.Millisecond) {
		t.Fatal("changing screen reported stable")
	}
	close(stop)
	// Once the pushes stop, the loop's ErrNoFrame grabs verify the last
	// frame and the gate sees no change: stable.
	deadline := time.Now().Add(3 * time.Second)
	stable := false
	for time.Now().Before(deadline) && !stable {
		stable = waitDesktopStableWithRing(context.Background(), ring, 300*time.Millisecond)
	}
	if !stable {
		t.Fatal("quiet screen never reported stable")
	}
}

func TestScreenWaitForChangeOnRing(t *testing.T) {
	g := stubScreenRing(t, ringTestImage(100, nil))
	ring, release, ok := screenRingAcquire()
	if !ok {
		t.Fatal("acquire failed")
	}
	defer release()
	newest := ring.Ring.Newest()
	base := screenFrameRec{Thumb: newest.Thumb, At: newest.Captured, W: 1280, H: 800, Source: frameSourceRing}
	go func() {
		time.Sleep(40 * time.Millisecond)
		g.push(ringTestImage(100, &screen.Rect{X: 300, Y: 200, W: 240, H: 160}))
	}()
	res := screenWaitForChange(context.Background(), base, 2*time.Second)
	if !res.Changed || res.TimedOut {
		t.Fatalf("ring wait: %+v want changed", res)
	}
	if res.Rect == nil || res.W != 1280 || res.H != 800 {
		t.Errorf("ring wait rect/size: %+v", res)
	}
	if res.Waited > 1500*time.Millisecond {
		t.Errorf("ring wait took %v for a change at 40 ms", res.Waited)
	}
	// A frame pushed before base.At never counts as the change.
	future := base
	future.At = time.Now().Add(time.Hour)
	res = ringWaitForChange(context.Background(), ring, future, 150*time.Millisecond)
	if res.Changed {
		t.Fatalf("a frame before base.At counted as a change: %+v", res)
	}
}
