package screen

// Change gating, ported from freefall (MIT,
// github.com/walidboulanouar/freefall):
//   - app/Sources/FreefallClient/FrameGate.swift (dense luma grid, changed rect)
//   - src/freefall/capture/gate.py (thumbnail gate, heartbeat)

import (
	"bytes"
	"image"
	"image/jpeg"
	"math"
	"time"

	"golang.org/x/image/draw"
)

// Change-gate sizes and defaults.
const (
	// GridCols x GridRows luma samples per frame. Dense enough to catch a couple
	// of typed characters on a 1280 px frame: a 32x20 grid missed them, and macOS
	// ScreenCaptureKit stops delivering frames for a still screen, so the
	// planner kept seeing the pre-action frame.
	GridCols = 256
	GridRows = 160
	// GridDefaultThreshold is the per-sample luma delta that marks a cell changed.
	GridDefaultThreshold = 6

	// ThumbW x ThumbH grey thumbnail for the keep/skip decision.
	ThumbW = 96
	ThumbH = 60
	// ThumbDefaultThreshold is the mean absolute thumbnail difference that
	// keeps a frame.
	ThumbDefaultThreshold = 1.5
	// ChangeDefaultHeartbeat keeps a frame after this long even without a change
	// so the planner never works from a stale view of a still screen.
	ChangeDefaultHeartbeat = 2 * time.Second

	// DefaultJPEGQuality is the capture loop's frame quality.
	DefaultJPEGQuality = 70
	// DefaultMaxEdge caps the long edge of kept frames in pixels.
	DefaultMaxEdge = 1280
	// DefaultFPS is the capture loop rate.
	DefaultFPS = 4.0
)

// PixelLayout says how a 32-bit capture buffer is laid out.
type PixelLayout int

// Capture buffer layouts accepted by SampleGrid.
const (
	LayoutBGRA PixelLayout = iota
	LayoutRGBA
)

// FitSize caps the long edge at maxEdge, keeps the aspect ratio and never
// upscales.
func FitSize(width, height, maxEdge int) (int, int) {
	if maxEdge <= 0 || width <= 0 || height <= 0 {
		return width, height
	}
	long := max(width, height)
	if long <= maxEdge {
		return width, height
	}
	s := float64(maxEdge) / float64(long)
	return max(1, int(math.Round(float64(width)*s))), max(1, int(math.Round(float64(height)*s)))
}

// Downscale scales img so its long edge is at most maxEdge (never upscales).
func Downscale(img image.Image, maxEdge int) image.Image {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	w, h := FitSize(b.Dx(), b.Dy(), maxEdge)
	if w == b.Dx() && h == b.Dy() {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

// EncodeJPEG encodes img as JPEG at quality (1-100).
func EncodeJPEG(img image.Image, quality int) ([]byte, error) {
	if quality <= 0 {
		quality = DefaultJPEGQuality
	}
	if quality > 100 {
		quality = 100
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// luma is the fast greyscale weight used by both gates.
func luma(r, g, b byte) uint8 {
	return uint8((int(r)*29 + int(g)*150 + int(b)*77) >> 8)
}

// SampleGrid samples a dense GridCols x GridRows luma grid from a 32-bit
// pixel buffer (width x height, row stride bytes) at cell centres. It returns
// nil when the buffer is too small for the given geometry.
func SampleGrid(pix []byte, width, height, stride int, layout PixelLayout) []uint8 {
	if width <= 0 || height <= 0 || stride < width*4 || len(pix) < stride*height {
		return nil
	}
	rOff, gOff, bOff := 2, 1, 0 // BGRA
	if layout == LayoutRGBA {
		rOff, gOff, bOff = 0, 1, 2
	}
	out := make([]uint8, GridCols*GridRows)
	for row := 0; row < GridRows; row++ {
		y := min(height-1, (row*height+height/2)/GridRows)
		base := y * stride
		for col := 0; col < GridCols; col++ {
			x := min(width-1, (col*width+width/2)/GridCols)
			off := base + x*4
			out[row*GridCols+col] = luma(pix[off+rOff], pix[off+gOff], pix[off+bOff])
		}
	}
	return out
}

// GridGate compares dense luma grids and reports the changed rectangle. It is
// the capture backend's per-frame gate (the Swift FrameGate of freefall).
type GridGate struct {
	Threshold int
	last      []uint8
}

// NewGridGate returns a GridGate; threshold <= 0 selects GridDefaultThreshold.
func NewGridGate(threshold int) *GridGate {
	if threshold <= 0 {
		threshold = GridDefaultThreshold
	}
	return &GridGate{Threshold: threshold}
}

// Feed compares grid with the baseline and returns the changed rectangle in a
// width x height frame, or nil when nothing moved beyond the threshold. The
// baseline is kept until a change is reported, so successive small updates
// accumulate instead of disappearing into heartbeats.
func (g *GridGate) Feed(grid []uint8, width, height int) *Rect {
	if len(grid) != GridCols*GridRows || width <= 0 || height <= 0 {
		return nil
	}
	if len(g.last) != len(grid) {
		g.last = append(g.last[:0], grid...)
		return &Rect{X: 0, Y: 0, W: width, H: height}
	}
	minC, minR := GridCols, GridRows
	maxC, maxR := -1, -1
	for i, v := range grid {
		d := int(v) - int(g.last[i])
		if d < 0 {
			d = -d
		}
		if d <= g.Threshold {
			continue
		}
		row, col := i/GridCols, i%GridCols
		if col < minC {
			minC = col
		}
		if col > maxC {
			maxC = col
		}
		if row < minR {
			minR = row
		}
		if row > maxR {
			maxR = row
		}
	}
	if maxC < 0 {
		return nil
	}
	g.last = append(g.last[:0], grid...)
	cw := float64(width) / float64(GridCols)
	ch := float64(height) / float64(GridRows)
	x := int(float64(minC) * cw)
	y := int(float64(minR) * ch)
	w := int(float64(maxC-minC+1) * cw)
	h := int(float64(maxR-minR+1) * ch)
	return &Rect{X: x, Y: y, W: max(1, w), H: max(1, h)}
}

// Reset drops the baseline so the next Feed reports a full-frame change.
func (g *GridGate) Reset() { g.last = nil }

// Thumbnail returns a ThumbW x ThumbH greyscale thumbnail of img. Every
// cell holds the MEAN luma of the frame pixels under it (box average), not a
// point sample: text that survives in a sharp 1024 px stream frame would
// otherwise alias cell by cell while the compositor-blurred 320 px probe of
// the same screen stays smooth, and thumbnails from the two sources could not
// be compared. Averaging makes the thumbnail depend on the screen content,
// not on which backend delivered the frame.
func Thumbnail(img image.Image) []uint8 {
	out := make([]uint8, ThumbW*ThumbH)
	if img == nil {
		return out
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return out
	}
	// Cell bounds are exact frame-pixel ranges (at least one pixel).
	type span struct{ start, end int }
	xs := make([]span, ThumbW)
	ys := make([]span, ThumbH)
	for col := 0; col < ThumbW; col++ {
		x0, x1 := col*w/ThumbW, (col+1)*w/ThumbW
		if x1 <= x0 {
			x1 = x0 + 1
		}
		xs[col] = span{x0, x1}
	}
	for row := 0; row < ThumbH; row++ {
		y0, y1 := row*h/ThumbH, (row+1)*h/ThumbH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		ys[row] = span{y0, y1}
	}
	// Fast paths for the buffer types the capture backends hand over; the
	// generic path boxes a colour per sample.
	switch src := img.(type) {
	case *image.RGBA:
		ox, oy := b.Min.X-src.Rect.Min.X, b.Min.Y-src.Rect.Min.Y
		for row := 0; row < ThumbH; row++ {
			for col := 0; col < ThumbW; col++ {
				var sum, n int
				for y := ys[row].start; y < ys[row].end; y++ {
					base := (oy + y) * src.Stride
					for x := xs[col].start; x < xs[col].end; x++ {
						off := base + (ox+x)*4
						sum += int(luma(src.Pix[off], src.Pix[off+1], src.Pix[off+2]))
						n++
					}
				}
				out[row*ThumbW+col] = uint8(sum / n)
			}
		}
	case *image.NRGBA:
		ox, oy := b.Min.X-src.Rect.Min.X, b.Min.Y-src.Rect.Min.Y
		for row := 0; row < ThumbH; row++ {
			for col := 0; col < ThumbW; col++ {
				var sum, n int
				for y := ys[row].start; y < ys[row].end; y++ {
					base := (oy + y) * src.Stride
					for x := xs[col].start; x < xs[col].end; x++ {
						off := base + (ox+x)*4
						sum += int(luma(src.Pix[off], src.Pix[off+1], src.Pix[off+2]))
						n++
					}
				}
				out[row*ThumbW+col] = uint8(sum / n)
			}
		}
	case *image.Gray:
		ox, oy := b.Min.X-src.Rect.Min.X, b.Min.Y-src.Rect.Min.Y
		for row := 0; row < ThumbH; row++ {
			for col := 0; col < ThumbW; col++ {
				var sum, n int
				for y := ys[row].start; y < ys[row].end; y++ {
					base := (oy + y) * src.Stride
					for x := xs[col].start; x < xs[col].end; x++ {
						sum += int(src.Pix[base+ox+x])
						n++
					}
				}
				out[row*ThumbW+col] = uint8(sum / n)
			}
		}
	default:
		for row := 0; row < ThumbH; row++ {
			for col := 0; col < ThumbW; col++ {
				var sum, n int
				for y := ys[row].start; y < ys[row].end; y++ {
					for x := xs[col].start; x < xs[col].end; x++ {
						r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
						sum += int(luma(uint8(r>>8), uint8(g>>8), uint8(bl>>8)))
						n++
					}
				}
				out[row*ThumbW+col] = uint8(sum / n)
			}
		}
	}
	return out
}

// DiffScore is the mean absolute difference of two grey thumbnails, 0..255.
// A missing baseline scores 255 so the first frame always counts as changed.
func DiffScore(a, b []uint8) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 255
	}
	var sum int
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return float64(sum) / float64(len(a))
}

// ThumbRect returns the bounding box in frame pixels of thumbnail cells
// whose difference reaches threshold.
func ThumbRect(a, b []uint8, width, height int, threshold float64) *Rect {
	if len(a) != ThumbW*ThumbH || len(b) != len(a) || width <= 0 || height <= 0 {
		return nil
	}
	minC, minR := ThumbW, ThumbH
	maxC, maxR := -1, -1
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if float64(d) < threshold {
			continue
		}
		row, col := i/ThumbW, i%ThumbW
		if col < minC {
			minC = col
		}
		if col > maxC {
			maxC = col
		}
		if row < minR {
			minR = row
		}
		if row > maxR {
			maxR = row
		}
	}
	if maxC < 0 {
		return nil
	}
	cw := float64(width) / float64(ThumbW)
	ch := float64(height) / float64(ThumbH)
	return &Rect{
		X: int(float64(minC) * cw),
		Y: int(float64(minR) * ch),
		W: max(1, int(float64(maxC-minC+1)*cw)),
		H: max(1, int(float64(maxR-minR+1)*ch)),
	}
}

// ChangeGate keeps a frame when it differs enough from the last kept frame,
// or when Heartbeat has passed so the planner never works from a stale view.
type ChangeGate struct {
	Threshold float64
	Heartbeat time.Duration
	lastThumb []uint8
	lastKept  time.Time
	hasKept   bool
}

// NewChangeGate returns a ChangeGate with the default threshold and heartbeat.
func NewChangeGate() *ChangeGate {
	return &ChangeGate{Threshold: ThumbDefaultThreshold, Heartbeat: ChangeDefaultHeartbeat}
}

// Check returns (keep, changed, score).
func (g *ChangeGate) Check(img image.Image, t time.Time) (keep, changed bool, score float64) {
	keep, changed, score, _ = g.CheckRect(img, t)
	return keep, changed, score
}

// CheckRect is Check plus the changed rectangle in frame pixels (nil when the
// frame did not change).
func (g *ChangeGate) CheckRect(img image.Image, t time.Time) (keep, changed bool, score float64, rect *Rect) {
	th := Thumbnail(img)
	score = DiffScore(g.lastThumb, th)
	if g.lastThumb == nil {
		changed = true
	} else {
		changed = score >= g.Threshold
	}
	heartbeat := !g.hasKept || t.Sub(g.lastKept) >= g.Heartbeat
	keep = changed || heartbeat
	if !keep {
		return keep, changed, score, nil
	}
	if changed && img != nil {
		b := img.Bounds()
		rect = ThumbRect(g.lastThumb, th, b.Dx(), b.Dy(), g.Threshold)
		if rect == nil {
			rect = &Rect{X: 0, Y: 0, W: b.Dx(), H: b.Dy()}
		}
	}
	g.lastThumb = th
	g.lastKept = t
	g.hasKept = true
	return keep, changed, score, rect
}

// Reset drops the baseline.
func (g *ChangeGate) Reset() {
	g.lastThumb = nil
	g.lastKept = time.Time{}
	g.hasKept = false
}
