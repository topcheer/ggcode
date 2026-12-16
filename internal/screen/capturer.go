package screen

import (
	"context"
	"errors"
	"image"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// Grabber captures one display. Grab returns the display image; Capturer
// downscales it to MaxEdge, gates, and encodes JPEG. Platform backends
// (internal/screen/mac) implement it; a fake serves tests.
type Grabber interface {
	Name() string
	Grab(ctx context.Context, d DisplayGeometry, maxEdge int) (image.Image, error)
}

// CaptureStats is a snapshot of the capture loop counters.
type CaptureStats struct {
	Backend      string
	Grabs        int
	Kept         int
	Failures     int
	LastGrabMS   float64
	LastEncodeMS float64
	LastError    string
}

// Capturer runs the capture loop: grab, gate, encode, ring.
type Capturer struct {
	Backend       Grabber
	Display       DisplayGeometry
	Ring          *FrameRing
	Gate          *ChangeGate
	FPS           float64
	MaxEdge       int
	JPEGQuality   int
	Now           func() time.Time
	OnFrame       func(*Frame)
	OnCaptureLost func(error)

	runMu sync.Mutex // serializes CaptureOnce: the gate is not concurrent-safe
	mu    sync.Mutex
	stats CaptureStats
}

// NewCapturer returns a Capturer with the default loop settings.
func NewCapturer(backend Grabber, d DisplayGeometry) *Capturer {
	return &Capturer{
		Backend:     backend,
		Display:     d,
		Ring:        NewFrameRing(0),
		Gate:        NewChangeGate(),
		FPS:         DefaultFPS,
		MaxEdge:     DefaultMaxEdge,
		JPEGQuality: DefaultJPEGQuality,
	}
}

func (c *Capturer) ensure() {
	if c.Ring == nil {
		c.Ring = NewFrameRing(0)
	}
	if c.Gate == nil {
		c.Gate = NewChangeGate()
	}
	if c.FPS <= 0 {
		c.FPS = DefaultFPS
	}
	if c.MaxEdge < 0 {
		c.MaxEdge = DefaultMaxEdge
	}
	if c.JPEGQuality <= 0 {
		c.JPEGQuality = DefaultJPEGQuality
	}
}

func (c *Capturer) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// CaptureOnce grabs one frame, runs the change gate and pushes the frame when
// it is kept. It returns (nil, nil) when the frame was skipped as unchanged;
// the newest kept frame then carries a fresh VerifiedT.
func (c *Capturer) CaptureOnce(ctx context.Context) (*Frame, error) {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	c.ensure()
	if c.Backend == nil {
		return nil, errors.New("screen: no capture backend")
	}
	now := c.now()
	started := time.Now()
	img, err := c.Backend.Grab(ctx, c.Display, c.MaxEdge)
	grabMS := msSince(started)
	if err != nil {
		c.record(grabMS, 0, false, err)
		return nil, err
	}
	if img == nil {
		err = errors.New("screen: capture backend returned no image")
		c.record(grabMS, 0, false, err)
		return nil, err
	}
	if c.MaxEdge > 0 {
		img = Downscale(img, c.MaxEdge)
	}
	keep, changed, score, rect := c.Gate.CheckRect(img, now)
	if !keep {
		c.Ring.Verify(now)
		c.record(grabMS, 0, false, nil)
		return nil, nil
	}
	encStart := time.Now()
	jpegBytes, err := EncodeJPEG(img, c.JPEGQuality)
	encMS := msSince(encStart)
	if err != nil {
		c.record(grabMS, encMS, false, err)
		return nil, err
	}
	b := img.Bounds()
	f := &Frame{
		JPEG:        jpegBytes,
		Width:       b.Dx(),
		Height:      b.Dy(),
		T:           now,
		Captured:    now,
		VerifiedT:   now,
		Display:     c.Display,
		Changed:     changed,
		Diff:        score,
		ChangedRect: rect,
		Meta: map[string]any{
			"backend":   c.Backend.Name(),
			"grab_ms":   grabMS,
			"encode_ms": encMS,
		},
	}
	pushed := c.Ring.Push(f)
	c.record(grabMS, encMS, true, nil)
	if c.OnFrame != nil {
		c.OnFrame(pushed)
	}
	return pushed, nil
}

// Start runs the capture loop until ctx is cancelled. A failure after the
// first kept frame means the stream is gone (permission revoked, display
// removed, screen locked): the loop reports it through OnCaptureLost and
// stops, leaving the last frames readable.
func (c *Capturer) Start(ctx context.Context) {
	c.ensure()
	interval := time.Duration(float64(time.Second) / c.FPS)
	if interval < 20*time.Millisecond {
		interval = 20 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if _, err := c.CaptureOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			name := "unknown"
			if c.Backend != nil {
				name = c.Backend.Name()
			}
			debug.Log("screen", "capture failed backend=%s display=%d: %v", name, c.Display.ID, err)
			if c.Ring.Newest() != nil {
				if c.OnCaptureLost != nil {
					c.OnCaptureLost(err)
				}
				return
			}
		}
	}
}

// Stats returns a snapshot of the loop counters.
func (c *Capturer) Stats() CaptureStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.stats
	if c.Backend != nil {
		s.Backend = c.Backend.Name()
	}
	return s
}

func (c *Capturer) record(grabMS, encMS float64, kept bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats.Grabs++
	if kept {
		c.stats.Kept++
	}
	if err != nil {
		c.stats.Failures++
		c.stats.LastError = err.Error()
		return
	}
	c.stats.LastError = ""
	c.stats.LastGrabMS = grabMS
	c.stats.LastEncodeMS = encMS
}

func msSince(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000 }
