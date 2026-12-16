package screen

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"
)

func solidImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func fillRect(img *image.RGBA, r Rect, c color.RGBA) {
	b := img.Bounds()
	for y := max(0, r.Y); y < min(b.Dy(), r.Y+r.H); y++ {
		for x := max(0, r.X); x < min(b.Dx(), r.X+r.W); x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func TestFitSize(t *testing.T) {
	tests := []struct {
		name          string
		w, h, maxEdge int
		wantW, wantH  int
	}{
		{"no cap needed", 1280, 720, 1280, 1280, 720},
		{"landscape capped", 2560, 1440, 1280, 1280, 720},
		{"portrait capped", 1440, 2560, 1280, 720, 1280},
		{"odd aspect", 3000, 1000, 1280, 1280, 427},
		{"maxEdge zero", 1920, 1080, 0, 1920, 1080},
		{"tiny stays one", 4, 4000, 2, 1, 2},
	}
	for _, tc := range tests {
		w, h := FitSize(tc.w, tc.h, tc.maxEdge)
		if w != tc.wantW || h != tc.wantH {
			t.Errorf("%s: got %dx%d want %dx%d", tc.name, w, h, tc.wantW, tc.wantH)
		}
	}
}

func TestDownscale(t *testing.T) {
	img := solidImage(2560, 1440, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	out := Downscale(img, 1280)
	if out.Bounds().Dx() != 1280 || out.Bounds().Dy() != 720 {
		t.Errorf("downscaled bounds: got %v want 1280x720", out.Bounds())
	}
	same := Downscale(img, 4000)
	if same.Bounds() != img.Bounds() {
		t.Errorf("no upscale: got %v want %v", same.Bounds(), img.Bounds())
	}
	if Downscale(nil, 100) != nil {
		t.Error("nil image must stay nil")
	}
}

func TestEncodeJPEG(t *testing.T) {
	img := solidImage(64, 32, color.RGBA{R: 10, G: 200, B: 30, A: 255})
	data, err := EncodeJPEG(img, 70)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Bounds().Dx() != 64 || decoded.Bounds().Dy() != 32 {
		t.Errorf("decoded bounds: got %v want 64x32", decoded.Bounds())
	}
}

func TestSampleGrid(t *testing.T) {
	const w, h = 64, 40
	bgra := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			bgra[off+0], bgra[off+1], bgra[off+2], bgra[off+3] = 40, 120, 200, 255 // B,G,R,A
		}
	}
	grid := SampleGrid(bgra, w, h, w*4, LayoutBGRA)
	if len(grid) != GridCols*GridRows {
		t.Fatalf("grid len: got %d want %d", len(grid), GridCols*GridRows)
	}
	want := luma(200, 120, 40)
	if grid[0] != want {
		t.Errorf("first sample: got %d want %d", grid[0], want)
	}
	// Same pixels as RGBA must give the R=40,G=120,B=200 luma.
	rgba := make([]byte, w*h*4)
	for i := 0; i < w*h; i++ {
		rgba[i*4+0], rgba[i*4+1], rgba[i*4+2], rgba[i*4+3] = 40, 120, 200, 255
	}
	rgrid := SampleGrid(rgba, w, h, w*4, LayoutRGBA)
	if rgrid[len(rgrid)-1] != luma(40, 120, 200) {
		t.Errorf("rgba sample: got %d want %d", rgrid[len(rgrid)-1], luma(40, 120, 200))
	}
	if SampleGrid(bgra, w, h, w*4-1, LayoutBGRA) != nil {
		t.Error("short stride must return nil")
	}
	if SampleGrid(bgra[:len(bgra)-4], w, h, w*4, LayoutBGRA) != nil {
		t.Error("short buffer must return nil")
	}
}

func TestGridGate(t *testing.T) {
	const w, h = 1280, 720
	base := make([]byte, GridCols*GridRows)
	for i := range base {
		base[i] = 100
	}
	g := NewGridGate(0)

	// First feed: full-frame rect, baseline stored.
	r := g.Feed(base, w, h)
	if r == nil || r.X != 0 || r.Y != 0 || r.W != w || r.H != h {
		t.Fatalf("first feed: got %+v want full frame", r)
	}
	// Identical feed: no change.
	if r := g.Feed(base, w, h); r != nil {
		t.Errorf("identical feed: got %+v want nil", r)
	}
	// One cell changed in the middle: rect covers exactly that cell.
	next := append([]uint8(nil), base...)
	next[80*GridCols+128] = 160
	r = g.Feed(next, w, h)
	if r == nil {
		t.Fatal("changed cell: got nil")
	}
	// Cell size is 1280/256 = 5 x 720/160 = 4.5 -> truncated to 4 px.
	if r.X != 128*5 || r.Y != int(80*4.5) || r.W != 5 || r.H != 4 {
		t.Errorf("changed rect: got %+v want {640 360 5 4}", r)
	}
	// Baseline moved with the reported change.
	if r := g.Feed(next, w, h); r != nil {
		t.Errorf("repeat feed: got %+v want nil", r)
	}
	// Delta at threshold does not count (strictly greater).
	g2 := NewGridGate(6)
	g2.Feed(base, w, h)
	sub := append([]uint8(nil), base...)
	sub[10] = 106
	if r := g2.Feed(sub, w, h); r != nil {
		t.Errorf("delta at threshold: got %+v want nil", r)
	}
	g2.Reset()
	if r := g2.Feed(sub, w, h); r == nil || r.W != w || r.H != h {
		t.Errorf("feed after reset: got %+v want full frame", r)
	}
	if g.Feed(base[:10], w, h) != nil {
		t.Error("wrong grid length must return nil")
	}
}

func TestGridGateAccumulatesSmallUpdates(t *testing.T) {
	const w, h = 640, 480
	grid := make([]uint8, GridCols*GridRows)
	g := NewGridGate(6)
	g.Feed(grid, w, h)

	// Below-threshold drifts accumulate while no change is reported.
	for _, v := range []uint8{2, 4, 6} {
		grid[50] = v
		if r := g.Feed(grid, w, h); r != nil {
			t.Fatalf("step to %d: got %+v want nil", v, r)
		}
	}
	// Now the total delta passes the threshold against the kept baseline.
	grid[50] = 128
	if r := g.Feed(grid, w, h); r == nil {
		t.Fatal("accumulated change: got nil")
	}
}

func TestThumbnailAndDiffScore(t *testing.T) {
	a := solidImage(320, 200, color.RGBA{R: 100, G: 100, B: 100, A: 255})
	b := solidImage(320, 200, color.RGBA{R: 100, G: 100, B: 100, A: 255})
	ta, tb := Thumbnail(a), Thumbnail(b)
	if len(ta) != ThumbW*ThumbH {
		t.Fatalf("thumbnail len: got %d want %d", len(ta), ThumbW*ThumbH)
	}
	if s := DiffScore(ta, tb); s != 0 {
		t.Errorf("identical thumbnails: got score %v want 0", s)
	}
	if s := DiffScore(nil, tb); s != 255 {
		t.Errorf("missing baseline: got score %v want 255", s)
	}
	fillRect(b, Rect{X: 100, Y: 50, W: 40, H: 40}, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	tb = Thumbnail(b)
	if s := DiffScore(ta, tb); s <= 0 {
		t.Errorf("changed thumbnails: got score %v want > 0", s)
	}
	r := ThumbRect(ta, tb, 320, 200, ThumbDefaultThreshold)
	if r == nil {
		t.Fatal("ThumbRect: got nil want rect")
	}
	if r.X > 110 || r.Y > 60 || r.X+r.W < 130 || r.Y+r.H < 80 {
		t.Errorf("ThumbRect: got %+v want to cover 100,50 40x40", r)
	}
}

func TestChangeGate(t *testing.T) {
	a := solidImage(640, 400, color.RGBA{R: 90, G: 90, B: 90, A: 255})
	b := solidImage(640, 400, color.RGBA{R: 90, G: 90, B: 90, A: 255})
	fillRect(b, Rect{X: 300, Y: 200, W: 120, H: 30}, color.RGBA{R: 250, G: 250, B: 250, A: 255})

	gate := NewChangeGate()
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	keep, changed, score, rect := gate.CheckRect(a, base)
	if !keep || !changed || score != 255 || rect == nil || rect.W != 640 || rect.H != 400 {
		t.Fatalf("first frame: got keep=%v changed=%v score=%v rect=%+v", keep, changed, score, rect)
	}
	// Same pixels 100 ms later: skipped.
	keep, changed, _, rect = gate.CheckRect(a, base.Add(100*time.Millisecond))
	if keep || changed || rect != nil {
		t.Errorf("unchanged frame: got keep=%v changed=%v rect=%+v want skipped", keep, changed, rect)
	}
	// Same pixels after the heartbeat: kept, not changed.
	keep, changed, _, rect = gate.CheckRect(a, base.Add(3*time.Second))
	if !keep || changed || rect != nil {
		t.Errorf("heartbeat frame: got keep=%v changed=%v rect=%+v want keep/unchanged", keep, changed, rect)
	}
	// Changed pixels: kept, changed, rect covers the edited block.
	keep, changed, _, rect = gate.CheckRect(b, base.Add(3100*time.Millisecond))
	if !keep || !changed || rect == nil {
		t.Fatalf("changed frame: got keep=%v changed=%v rect=%+v", keep, changed, rect)
	}
	if rect.X > 310 || rect.Y > 210 || rect.X+rect.W < 410 || rect.Y+rect.H < 220 {
		t.Errorf("changed rect: got %+v want to cover 300,200 120x30", rect)
	}
	gate.Reset()
	if keep, changed, _, _ = gate.CheckRect(a, base.Add(4*time.Second)); !keep || !changed {
		t.Errorf("after reset: got keep=%v changed=%v want keep/changed", keep, changed)
	}
}
