package screen

import "testing"

func TestMappingForFrame(t *testing.T) {
	// 1280x800 frame of a 1440x900 pt display (Retina, shot downscaled from 2880x1800).
	f := &Frame{Width: 1280, Height: 800, Display: DisplayGeometry{ID: 7, X: 0, Y: 0, WidthPt: 1440, HeightPt: 900, Scale: 2}}
	m := MappingForFrame(f)
	if !m.Valid() || m.DisplayID != 7 || m.ShotW != 1280 || m.WidthPt != 1440 {
		t.Fatalf("mapping: got %+v", m)
	}
	gx, gy := m.ToGlobal(0, 0)
	if gx != 0.6 || gy != 0.6 {
		t.Errorf("ToGlobal(0,0): got %v,%v want 0.6,0.6", gx, gy)
	}
	gx, gy = m.ToGlobal(1279, 799)
	if gx != 1439.4 || gy != 899.4 {
		t.Errorf("ToGlobal(1279,799): got %v,%v want 1439.4,899.4", gx, gy)
	}
	gx, gy = m.ToGlobal(640, 400)
	if gx != 720.6 || gy != 450.6 {
		t.Errorf("ToGlobal(640,400): got %v,%v want 720.6,450.6", gx, gy)
	}
	// Clamped to the frame ends.
	gx, gy = m.ToGlobal(-50, 99999)
	if gx != 0.6 || gy != 899.4 {
		t.Errorf("clamped: got %v,%v want 0.6,899.4", gx, gy)
	}
	// Inverse.
	sx, sy, ok := m.ToShot(720, 450)
	if !ok || sx != 640 || sy != 400 {
		t.Errorf("ToShot(720,450): got %d,%d ok=%v want 640,400 true", sx, sy, ok)
	}
	if _, _, ok := m.ToShot(-1, 10); ok {
		t.Error("ToShot(-1,10): got ok want false")
	}
	if _, _, ok := m.ToShot(1440, 10); ok {
		t.Error("ToShot(1440,10): got ok want false")
	}
	dx, dy := m.ScaleDelta(100, 50)
	if dx != 112.5 || dy != 56.25 {
		t.Errorf("ScaleDelta: got %v,%v want 112.5,56.25", dx, dy)
	}
}

func TestMappingNegativeOrigin(t *testing.T) {
	// Secondary display left of the main one starts at X=-1728.
	m := Mapping{ShotW: 1536, ShotH: 960, OriginX: -1728, OriginY: 0, WidthPt: 1728, HeightPt: 1080}
	gx, gy := m.ToGlobal(0, 0)
	if gx != -1727.4 || gy != 0.6 {
		t.Errorf("ToGlobal(0,0): got %v,%v want -1727.4,0.6", gx, gy)
	}
	sx, sy, ok := m.ToShot(-1728+864, 540)
	if !ok || sx != 768 || sy != 480 {
		t.Errorf("ToShot(center): got %d,%d ok=%v want 768,480 true", sx, sy, ok)
	}
}

func TestMappingWithoutDisplayGeometry(t *testing.T) {
	// Synthetic frame: 1:1 mapping onto its pixels, half-pixel centre.
	m := MappingForFrame(&Frame{Width: 800, Height: 600})
	if !m.Valid() {
		t.Fatal("mapping must be valid")
	}
	gx, gy := m.ToGlobal(10, 20)
	if gx != 10.5 || gy != 20.5 {
		t.Errorf("ToGlobal: got %v,%v want 10.5,20.5", gx, gy)
	}
	dx, dy := m.ScaleDelta(7, 9)
	if dx != 7 || dy != 9 {
		t.Errorf("ScaleDelta: got %v,%v want 7,9", dx, dy)
	}
	// Invalid mapping passes coordinates through and rejects ToShot.
	var zero Mapping
	if gx, gy := zero.ToGlobal(3, 4); gx != 3 || gy != 4 {
		t.Errorf("invalid ToGlobal: got %v,%v want 3,4", gx, gy)
	}
	if _, _, ok := zero.ToShot(3, 4); ok {
		t.Error("invalid ToShot: got ok want false")
	}
}

func TestDirectMapping(t *testing.T) {
	m := DirectMapping(1920, 1080)
	if !m.Valid() || !m.Direct {
		t.Fatalf("DirectMapping: got %+v", m)
	}
	// Logical points pass through unchanged: no half-pixel centre, no clamp.
	for _, pt := range [][2]float64{{0, 0}, {100, 200}, {1919.5, 1079.5}, {-5, 5000}} {
		gx, gy := m.ToGlobal(pt[0], pt[1])
		if gx != pt[0] || gy != pt[1] {
			t.Errorf("ToGlobal(%v,%v): got %v,%v want unchanged", pt[0], pt[1], gx, gy)
		}
	}
	// Rounding stays at 0.1 pt for fractional coordinates.
	if gx, _ := m.ToGlobal(10.04, 0); gx != 10 {
		t.Errorf("ToGlobal(10.04): got %v want 10", gx)
	}
	if gx, _ := m.ToGlobal(10.06, 0); gx != 10.1 {
		t.Errorf("ToGlobal(10.06): got %v want 10.1", gx)
	}
}

func TestRectMath(t *testing.T) {
	r := Rect{X: 10, Y: 10, W: 20, H: 30}
	if r.Area() != 600 {
		t.Errorf("area: got %d want 600", r.Area())
	}
	if (Rect{}).Area() != 0 || (Rect{X: 1, Y: 1, W: 0, H: 5}).IsEmpty() != true {
		t.Error("empty rects must report zero area")
	}
	u := r.Union(Rect{X: 20, Y: 30, W: 20, H: 20})
	if u != (Rect{X: 10, Y: 10, W: 30, H: 40}) {
		t.Errorf("union: got %+v want {10 10 30 40}", u)
	}
	if got := (Rect{}).Union(r); got != r {
		t.Errorf("union with empty: got %+v want %+v", got, r)
	}
}
