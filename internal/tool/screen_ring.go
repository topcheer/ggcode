package tool

// The resident screen ring (freefall's capture loop): while any consumer
// needs frames, one platform stream (ScreenCaptureKit on macOS, polling
// GDI/X11 grabs elsewhere) feeds internal/screen's change gate and 8-frame
// ring. The settle after an action, the "stable" settle and the screenshot
// change watch read from it instead of each grabbing the screen on its own,
// so a click's first visible frame is waited for, not polled for. The ring
// stops after screenRingIdle without a consumer: an idle agent holds no
// stream.

import (
	"context"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/screen"
)

const (
	// screenRingFPS caps the ring's frame rate (freefall runs 4 fps).
	screenRingFPS = 4
	// screenRingEdge is the long edge of a ring frame. The ring feeds change
	// detection (settle, wait_change), not the observation screenshot, so it
	// matches the probe size: a 320 px compositor downscale costs ~1-2 ms to
	// gate and encode, and its thumbnail is directly comparable with the
	// probe's (a larger frame aliases text differently under the thumbnail).
	screenRingEdge = screenWatchProbeMaxW
)

// screenRingFresh is the age up to which a ring frame can stand in for a
// probe of the screen "right now": the loop re-verifies the frame once per
// interval, so a live ring's newest frame is at most one interval old.
var screenRingFresh = time.Second/screenRingFPS + 100*time.Millisecond

var (
	// screenRingIdle is how long the ring outlives its last consumer.
	screenRingIdle = 20 * time.Second
	// screenRingFirstFrame bounds the wait for the stream's first frame
	// when the ring starts (ScreenCaptureKit needs ~100-200 ms).
	screenRingFirstFrame = 2 * time.Second
)

// screenRingSource is the platform's ring backend; nil means the platform
// has no in-process capture (CLI fallback, no ring).
type screenRingSource struct {
	grabber screen.StreamGrabber
	display screen.DisplayGeometry
}

// pollingGrabber adapts a plain screen.Grabber (GDI, X11: no push mode, no
// resources to release) to the StreamGrabber the ring holds.
type pollingGrabber struct {
	screen.Grabber
}

// Close is a no-op: a polling grabber holds nothing between grabs.
func (pollingGrabber) Close() {}

func newPollingGrabber(g screen.Grabber) screen.StreamGrabber { return pollingGrabber{Grabber: g} }

// screenRingSourceFn is a seam for tests.
var screenRingSourceFn = nativeScreenRingSource

type screenRing struct {
	mu      sync.Mutex
	cap     *screen.Capturer
	cancel  context.CancelFunc
	done    chan struct{}
	closers []func()
	users   int
	idle    *time.Timer
	started time.Time
}

var theScreenRing = &screenRing{}

// screenRingAcquire returns the running ring and a release func. ok=false
// when the platform has no ring backend or the stream produced no first
// frame in time; callers then keep their own probe path.
func screenRingAcquire() (ring *screen.Capturer, release func(), ok bool) {
	return theScreenRing.acquire()
}

func (h *screenRing) acquire() (ring *screen.Capturer, release func(), ok bool) {
	h.mu.Lock()
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	if h.cap == nil {
		src := screenRingSourceFn()
		if src == nil || src.grabber == nil {
			h.mu.Unlock()
			return nil, nil, false
		}
		c := screen.NewCapturer(src.grabber, src.display)
		c.FPS = screenRingFPS
		c.MaxEdge = screenRingEdge
		c.OnCaptureLost = func(err error) { h.streamLost(err) }
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		safego.Go("screen.ring", func() {
			defer close(done)
			c.Start(ctx)
		})
		h.cap, h.cancel, h.done = c, cancel, done
		h.closers = []func(){src.grabber.Close}
		h.started = time.Now()
		h.mu.Unlock()
		// The first frame must exist before anyone treats a frame as "after
		// the action": the gate marks the first frame changed, and a ring
		// that starts after the action would report a false reaction.
		if c.Ring.WaitFor(context.Background(), func(f *screen.Frame) bool { return f != nil }, screenRingFirstFrame) == nil {
			debug.Log("screen", "ring: no first frame from the stream; staying on probes")
			h.stop(true)
			return nil, nil, false
		}
		debug.Log("screen", "ring: started backend=%s first frame in %v", c.Stats().Backend, time.Since(h.started).Round(time.Millisecond))
		h.mu.Lock()
		if h.cap == nil { // stopped meanwhile (lost stream / explicit stop)
			h.mu.Unlock()
			return nil, nil, false
		}
	}
	c := h.cap
	h.users++
	h.mu.Unlock()
	var once sync.Once
	return c, func() {
		once.Do(h.releaseOne)
	}, true
}

// releaseOne drops one consumer and arms the idle stop.
func (h *screenRing) releaseOne() {
	h.mu.Lock()
	if h.users > 0 {
		h.users--
	}
	if h.users == 0 && h.cap != nil && h.idle == nil {
		h.idle = time.AfterFunc(screenRingIdle, func() { h.stop(true) })
	}
	h.mu.Unlock()
}

// stop tears the ring down. waitDone=false is for calls made on the capture
// loop's own goroutine (OnCaptureLost), which cannot wait for itself.
func (h *screenRing) stop(waitDone bool) {
	h.mu.Lock()
	cancel, done, closers := h.cancel, h.done, h.closers
	h.cap, h.cancel, h.done, h.closers = nil, nil, nil, nil
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	h.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	for _, closeFn := range closers {
		closeFn()
	}
	if waitDone && done != nil {
		<-done
	}
	debug.Log("screen", "ring: stopped")
}

// streamLost is the capture loop's report that the stream died (permission
// revoked, display removed, screen locked): drop the ring so the next
// consumer starts a fresh one instead of reading stale frames. It runs on
// the loop goroutine, hence no wait for the loop.
func (h *screenRing) streamLost(err error) {
	h.mu.Lock()
	active := h.cap != nil
	h.mu.Unlock()
	if !active {
		return
	}
	debug.Log("screen", "ring: stream lost: %v", err)
	h.stop(false)
}

// screenRingActive reports whether the ring is running right now without
// starting it.
func screenRingActive() bool {
	return theScreenRing.snapshot() != nil
}

// snapshot returns the running ring's capturer or nil.
func (h *screenRing) snapshot() *screen.Capturer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cap
}

// ringFreshFrame returns the newest ring frame when it was verified recently
// enough to stand for the screen now, else nil.
func ringFreshFrame(ring *screen.Capturer) *screen.Frame {
	if ring == nil {
		return nil
	}
	f := ring.Ring.Newest()
	if f == nil || time.Since(f.VerifiedT) > screenRingFresh {
		return nil
	}
	return f
}

// ringInterval is one frame period of the ring.
func ringInterval() time.Duration { return time.Second / screenRingFPS }
