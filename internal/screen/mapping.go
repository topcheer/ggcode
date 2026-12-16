package screen

// Coordinate mapping, ported from freefall (MIT): src/freefall/act/mapping.py.

import "math"

// Mapping converts between screenshot pixels (what the planner sees) and
// global logical points (what a platform posts input in). It maps to points,
// never to Retina backing pixels, and adds half a pixel so an integer
// coordinate lands in the centre of that pixel.
type Mapping struct {
	ShotW, ShotH      int
	OriginX, OriginY  float64
	WidthPt, HeightPt float64
	DisplayID         uint32
	// Direct marks a mapping already in global logical points (the desktop
	// tool's click/type coordinates): ToGlobal returns the point unchanged
	// (no half-pixel centre, no clamping).
	Direct bool
}

// DirectMapping returns a mapping for callers that already work in global
// logical points of the given display size: ToGlobal is the identity.
func DirectMapping(widthPt, heightPt float64) Mapping {
	if widthPt <= 0 || heightPt <= 0 {
		widthPt, heightPt = 1, 1
	}
	return Mapping{
		ShotW: int(widthPt), ShotH: int(heightPt),
		WidthPt: widthPt, HeightPt: heightPt,
		Direct: true,
	}
}

// MappingForFrame builds the mapping for a kept frame. A frame without
// display geometry (tests, synthetic backends) maps 1:1 onto its pixels.
func MappingForFrame(f *Frame) Mapping {
	if f == nil {
		return Mapping{}
	}
	d := f.Display
	if d.WidthPt <= 0 || d.HeightPt <= 0 {
		return Mapping{
			ShotW: f.Width, ShotH: f.Height,
			WidthPt: float64(f.Width), HeightPt: float64(f.Height),
			DisplayID: d.ID,
		}
	}
	return Mapping{
		ShotW: f.Width, ShotH: f.Height,
		OriginX: d.X, OriginY: d.Y,
		WidthPt: d.WidthPt, HeightPt: d.HeightPt,
		DisplayID: d.ID,
	}
}

// Valid reports whether the mapping can convert coordinates.
func (m Mapping) Valid() bool {
	return m.ShotW > 0 && m.ShotH > 0 && m.WidthPt > 0 && m.HeightPt > 0
}

// ToGlobal maps a screenshot pixel to a global logical point, clamped to the
// frame and rounded to 0.1 pt. A Direct mapping returns the point unchanged.
func (m Mapping) ToGlobal(x, y float64) (float64, float64) {
	if !m.Valid() {
		return x, y
	}
	if m.Direct {
		return math.Round(x*10) / 10, math.Round(y*10) / 10
	}
	x = clamp(x, 0, float64(max(0, m.ShotW-1)))
	y = clamp(y, 0, float64(max(0, m.ShotH-1)))
	gx := m.OriginX + (x+0.5)*m.WidthPt/float64(m.ShotW)
	gy := m.OriginY + (y+0.5)*m.HeightPt/float64(m.ShotH)
	return math.Round(gx*10) / 10, math.Round(gy*10) / 10
}

// ToShot maps a global point to a screenshot pixel; ok is false off this
// display.
func (m Mapping) ToShot(gx, gy float64) (x, y int, ok bool) {
	if !m.Valid() {
		return 0, 0, false
	}
	lx, ly := gx-m.OriginX, gy-m.OriginY
	if lx < 0 || lx >= m.WidthPt || ly < 0 || ly >= m.HeightPt {
		return 0, 0, false
	}
	return int(lx * float64(m.ShotW) / m.WidthPt), int(ly * float64(m.ShotH) / m.HeightPt), true
}

// ScaleDelta converts a delta in screenshot pixels to logical points.
func (m Mapping) ScaleDelta(dx, dy float64) (float64, float64) {
	if !m.Valid() {
		return dx, dy
	}
	return dx * m.WidthPt / float64(m.ShotW), dy * m.HeightPt / float64(m.ShotH)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
