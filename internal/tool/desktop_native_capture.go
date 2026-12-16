package tool

import (
	goimage "image"
	stddraw "image/draw"
	"math"

	"github.com/topcheer/ggcode/internal/screen"
)

// cropDisplayRect maps a logical-point rectangle into the display's pixel
// space and crops it out of the full-display bitmap. Deriving pixels-per-point
// from the bitmap itself keeps HiDPI and scaled ("looks like") modes right.
// It is pure geometry, shared by the darwin in-process capture path and its
// tests.
func cropDisplayRect(full goimage.Image, d screen.DisplayGeometry, x, y, w, h int) (goimage.Image, bool) {
	return cropDisplayRectMax(full, d, x, y, w, h, 0)
}

// cropDisplayRectMax crops the logical-point rect out of a bitmap of display
// d, clamping the result to maxWidth pixels (<= 0: no clamp). Clamping at the
// crop avoids a full-image resize later, which costs far more than the crop.
func cropDisplayRectMax(full goimage.Image, d screen.DisplayGeometry, x, y, w, h, maxWidth int) (goimage.Image, bool) {
	if full == nil || d.WidthPt <= 0 || d.HeightPt <= 0 {
		return nil, false
	}
	b := full.Bounds()
	sx := float64(b.Dx()) / d.WidthPt
	sy := float64(b.Dy()) / d.HeightPt
	px0 := clampPx(int(math.Round((float64(x)-d.X)*sx)), b.Min.X, b.Max.X)
	py0 := clampPx(int(math.Round((float64(y)-d.Y)*sy)), b.Min.Y, b.Max.Y)
	pw := int(math.Round(float64(w) * sx))
	ph := int(math.Round(float64(h) * sy))
	if maxWidth > 0 && pw > maxWidth {
		// Shrink both axes by the same factor so the crop keeps its aspect.
		f := float64(maxWidth) / float64(pw)
		pw = maxWidth
		ph = int(math.Round(float64(ph) * f))
	}
	px1 := clampPx(px0+pw, b.Min.X, b.Max.X)
	py1 := clampPx(py0+ph, b.Min.Y, b.Max.Y)
	if px1 <= px0 || py1 <= py0 {
		return nil, false
	}
	r := goimage.Rect(px0, py0, px1, py1)
	if si, ok := full.(interface {
		SubImage(goimage.Rectangle) goimage.Image
	}); ok {
		return si.SubImage(r), true
	}
	dst := goimage.NewRGBA(goimage.Rect(0, 0, r.Dx(), r.Dy()))
	stddraw.Draw(dst, dst.Bounds(), full, r.Min, stddraw.Src)
	return dst, true
}

func clampPx(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
