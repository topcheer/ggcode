package screen

import (
	"math"
	"time"
)

// Rect is a rectangle in frame pixels.
type Rect struct {
	X, Y, W, H int
}

// IsEmpty reports whether the rectangle covers no pixels.
func (r Rect) IsEmpty() bool { return r.W <= 0 || r.H <= 0 }

// Area returns the number of pixels covered.
func (r Rect) Area() int {
	if r.IsEmpty() {
		return 0
	}
	return r.W * r.H
}

// Union returns the smallest rectangle covering both.
func (r Rect) Union(o Rect) Rect {
	if r.IsEmpty() {
		return o
	}
	if o.IsEmpty() {
		return r
	}
	x0, y0 := min(r.X, o.X), min(r.Y, o.Y)
	x1, y1 := max(r.X+r.W, o.X+o.W), max(r.Y+r.H, o.Y+o.H)
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// DisplayGeometry describes one display in logical points. The origin is the
// top-left corner of the main display, Y grows downward, and a secondary
// display may have a negative origin (Quartz global space, CGDisplayBounds).
type DisplayGeometry struct {
	ID       uint32
	X, Y     float64
	WidthPt  float64
	HeightPt float64
	Scale    float64
}

// PixelSize returns the physical pixel size of the display.
func (d DisplayGeometry) PixelSize() (int, int) {
	s := d.Scale
	if s <= 0 {
		s = 1
	}
	return int(math.Round(d.WidthPt * s)), int(math.Round(d.HeightPt * s))
}

// Frame is one captured frame after change gating and JPEG encoding.
type Frame struct {
	JPEG []byte
	// Thumb is the 96x60 grey thumbnail of the kept frame (see Thumbnail);
	// change watchers compare it without decoding JPEG.
	Thumb       []uint8
	Width       int
	Height      int
	Seq         uint64
	T           time.Time // session time when the frame was kept
	Captured    time.Time // when the pixels were captured (may equal T)
	VerifiedT   time.Time // last unchanged grab that confirmed the pixels still match the screen
	Display     DisplayGeometry
	Changed     bool
	Diff        float64
	ChangedRect *Rect
	Meta        map[string]any // immutable after Push
}
