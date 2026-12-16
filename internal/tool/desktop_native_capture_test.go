package tool

import (
	goimage "image"
	"image/color"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// plainImage hides the concrete bitmap type so cropDisplayRect exercises its
// copy branch (image types without SubImage).
type plainImage struct{ img goimage.Image }

func (p plainImage) ColorModel() color.Model { return p.img.ColorModel() }
func (p plainImage) Bounds() goimage.Rectangle {
	return p.img.Bounds()
}
func (p plainImage) At(x, y int) color.Color { return p.img.At(x, y) }

func testDisplayBitmap(w, h int) *goimage.NRGBA {
	img := goimage.NewNRGBA(goimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 7, A: 255})
		}
	}
	return img
}

func TestCropDisplayRect(t *testing.T) {
	// 2x Retina display: 100x50 logical points -> 200x100 pixels.
	disp := screen.DisplayGeometry{ID: 1, X: 0, Y: 0, WidthPt: 100, HeightPt: 50, Scale: 2}
	full := testDisplayBitmap(200, 100)

	cropped, ok := cropDisplayRect(full, disp, 10, 5, 30, 20)
	if !ok {
		t.Fatal("cropDisplayRect: got ok=false want true")
	}
	b := cropped.Bounds()
	if b.Dx() != 60 || b.Dy() != 40 {
		t.Fatalf("crop size: got %dx%d want 60x40", b.Dx(), b.Dy())
	}
	// Pixel (20,10) of the full bitmap is the crop origin, so crop(0,0) must
	// equal full(20,10).
	cr, cg, _, _ := cropped.At(b.Min.X, b.Min.Y).RGBA()
	fr, fg, _, _ := full.At(20, 10).RGBA()
	if cr != fr || cg != fg {
		t.Errorf("crop origin: got (%d,%d) want full pixel (20,10) = (%d,%d)", cr, cg, fr, fg)
	}

	// A display left of the main one has a negative logical origin.
	leftDisp := screen.DisplayGeometry{ID: 2, X: -100, Y: 0, WidthPt: 100, HeightPt: 50, Scale: 2}
	leftFull := testDisplayBitmap(200, 100)
	cropped, ok = cropDisplayRect(leftFull, leftDisp, -90, 10, 20, 10)
	if !ok {
		t.Fatal("negative-origin crop: got ok=false want true")
	}
	if b := cropped.Bounds(); b.Dx() != 40 || b.Dy() != 20 {
		t.Errorf("negative-origin crop size: got %dx%d want 40x20", b.Dx(), b.Dy())
	}

	// Clamping: a rect that overhangs the right/bottom edge is clipped.
	cropped, ok = cropDisplayRect(full, disp, 90, 45, 30, 20)
	if !ok {
		t.Fatal("overhanging crop: got ok=false want true")
	}
	if b := cropped.Bounds(); b.Dx() != 20 || b.Dy() != 10 {
		t.Errorf("overhanging crop size: got %dx%d want 20x10", b.Dx(), b.Dy())
	}

	// Fully off-screen and degenerate rects are rejected.
	if _, ok := cropDisplayRect(full, disp, 500, 500, 10, 10); ok {
		t.Error("off-screen crop: got ok=true want false")
	}
	if _, ok := cropDisplayRect(full, disp, 10, 10, 0, 5); ok {
		t.Error("zero-width crop: got ok=true want false")
	}
	if _, ok := cropDisplayRect(nil, disp, 0, 0, 10, 10); ok {
		t.Error("nil bitmap: got ok=true want false")
	}
	if _, ok := cropDisplayRect(full, screen.DisplayGeometry{}, 0, 0, 10, 10); ok {
		t.Error("zero-size display: got ok=true want false")
	}

	// Copy branch (no SubImage).
	copied, ok := cropDisplayRect(plainImage{img: full}, disp, 10, 5, 30, 20)
	if !ok {
		t.Fatal("copy-branch crop: got ok=false want true")
	}
	if b := copied.Bounds(); b.Dx() != 60 || b.Dy() != 40 {
		t.Fatalf("copy-branch crop size: got %dx%d want 60x40", b.Dx(), b.Dy())
	}
	tr, tg, _, _ := copied.At(copied.Bounds().Min.X, copied.Bounds().Min.Y).RGBA()
	if tr != fr || tg != fg {
		t.Errorf("copy-branch origin: got (%d,%d) want (%d,%d)", tr, tg, fr, fg)
	}
}

func TestCropDisplayRect_ScaledMode(t *testing.T) {
	// "Looks like 100x50" on a 150x75 pixel mode: pixels-per-point is 1.5 and
	// must come from the bitmap, not from a Scale field.
	disp := screen.DisplayGeometry{ID: 1, X: 0, Y: 0, WidthPt: 100, HeightPt: 50, Scale: 2}
	full := testDisplayBitmap(150, 75)
	cropped, ok := cropDisplayRect(full, disp, 10, 10, 20, 20)
	if !ok {
		t.Fatal("scaled-mode crop: got ok=false want true")
	}
	if b := cropped.Bounds(); b.Dx() != 30 || b.Dy() != 30 {
		t.Errorf("scaled-mode crop size: got %dx%d want 30x30", b.Dx(), b.Dy())
	}
}

func TestCropDisplayRect_MaxWidth(t *testing.T) {
	disp := screen.DisplayGeometry{ID: 1, X: 0, Y: 0, WidthPt: 100, HeightPt: 50, Scale: 2}
	full := testDisplayBitmap(200, 100)
	// 40x20 logical = 80x40 px crop, clamped to 40 px wide -> 40x20.
	cropped, ok := cropDisplayRectMax(full, disp, 10, 5, 40, 20, 40)
	if !ok {
		t.Fatal("maxWidth crop: got ok=false want true")
	}
	if b := cropped.Bounds(); b.Dx() != 40 || b.Dy() != 20 {
		t.Errorf("maxWidth crop size: got %dx%d want 40x20 (aspect kept)", b.Dx(), b.Dy())
	}
	// A cap larger than the crop changes nothing.
	cropped, ok = cropDisplayRectMax(full, disp, 10, 5, 40, 20, 500)
	if !ok {
		t.Fatal("loose maxWidth crop: got ok=false want true")
	}
	if b := cropped.Bounds(); b.Dx() != 80 || b.Dy() != 40 {
		t.Errorf("loose maxWidth crop size: got %dx%d want 80x40", b.Dx(), b.Dy())
	}
}

func TestGreyGridOf(t *testing.T) {
	// Uniform mid-grey bitmap: every cell of the 64x36 grid carries that value.
	grey := goimage.NewNRGBA(goimage.Rect(0, 0, 128, 72))
	for y := 0; y < 72; y++ {
		for x := 0; x < 128; x++ {
			grey.SetNRGBA(x, y, color.NRGBA{R: 120, G: 120, B: 120, A: 255})
		}
	}
	grid := greyGridOf(grey)
	if len(grid) != desktopStableGridW*desktopStableGridH {
		t.Fatalf("grid length: got %d want %d", len(grid), desktopStableGridW*desktopStableGridH)
	}
	for i, v := range grid {
		if v != 120 {
			t.Fatalf("grid[%d]: got %d want 120", i, v)
		}
	}

	// Left half black, right half white: the grid splits down the middle.
	half := goimage.NewNRGBA(goimage.Rect(0, 0, 64, 36))
	for y := 0; y < 36; y++ {
		for x := 0; x < 64; x++ {
			c := uint8(0)
			if x >= 32 {
				c = 255
			}
			half.SetNRGBA(x, y, color.NRGBA{R: c, G: c, B: c, A: 255})
		}
	}
	grid = greyGridOf(half)
	for gy := 0; gy < desktopStableGridH; gy++ {
		for gx := 0; gx < desktopStableGridW; gx++ {
			want := uint8(0)
			if gx >= desktopStableGridW/2 {
				want = 255
			}
			if got := grid[gy*desktopStableGridW+gx]; got != want {
				t.Fatalf("grid(%d,%d): got %d want %d", gx, gy, got, want)
			}
		}
	}

	if greyGridOf(nil) != nil {
		t.Error("greyGridOf(nil): got a grid want nil")
	}
	if greyGridOf(goimage.NewNRGBA(goimage.Rect(0, 0, 0, 0))) != nil {
		t.Error("greyGridOf(empty): got a grid want nil")
	}
}
