package pix

import (
	"image"
	"testing"
)

func TestBGRAToNRGBASwapsChannelsAndForcesAlpha(t *testing.T) {
	// Two pixels in one row plus one in a padded second row: B,G,R,A order.
	p := []byte{
		1, 2, 3, 0, 4, 5, 6, 0,
		7, 8, 9, 0, 0, 0, 0, 0,
	}
	img := BGRAToNRGBA(p, 1, 2, 8)
	if got := img.Bounds(); got != image.Rect(0, 0, 1, 2) {
		t.Fatalf("bounds = %v, want 1x2", got)
	}
	r, g, b, a := img.At(0, 0).RGBA()
	if r>>8 != 3 || g>>8 != 2 || b>>8 != 1 || a>>8 != 0xFF {
		t.Fatalf("pixel (0,0) = (%d,%d,%d,%d), want (3,2,1,255)", r>>8, g>>8, b>>8, a>>8)
	}
	r, g, b, _ = img.At(0, 1).RGBA()
	if r>>8 != 9 || g>>8 != 8 || b>>8 != 7 {
		t.Fatalf("second row read through the stride = (%d,%d,%d), want (9,8,7)", r>>8, g>>8, b>>8)
	}
}

func TestBGRAToNRGBADegenerate(t *testing.T) {
	if got := BGRAToNRGBA(nil, 0, 3, 0); got.Bounds() != image.Rect(0, 0, 0, 0) {
		t.Fatalf("zero width should give an empty image, got %v", got.Bounds())
	}
}

func TestFitMaxEdgeScalesLongEdge(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 400, 200))
	out := FitMaxEdge(src, 100)
	if w, h := out.Bounds().Dx(), out.Bounds().Dy(); w != 100 || h != 50 {
		t.Fatalf("FitMaxEdge(400x200, 100) = %dx%d, want 100x50", w, h)
	}
	tall := image.NewNRGBA(image.Rect(0, 0, 100, 300))
	out = FitMaxEdge(tall, 60)
	if w, h := out.Bounds().Dx(), out.Bounds().Dy(); w != 20 || h != 60 {
		t.Fatalf("FitMaxEdge(100x300, 60) = %dx%d, want 20x60", w, h)
	}
}

func TestFitMaxEdgeKeepsSharpnessNearOneToOne(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1920, 1080))
	// Downscale below the fast threshold must use the sharp kernel: the
	// result still exists with the right size for both kernels, so this only
	// pins the dimensions of the slow path.
	out := FitMaxEdge(src, 1280)
	if w, h := out.Bounds().Dx(), out.Bounds().Dy(); w != 1280 || h != 720 {
		t.Fatalf("FitMaxEdge(1920x1080, 1280) = %dx%d, want 1280x720", w, h)
	}
}

func TestFitMaxEdgeLeavesFittingImagesAlone(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	if got := FitMaxEdge(src, 100); got != image.Image(src) {
		t.Fatalf("an image that fits should be returned unchanged")
	}
	if got := FitMaxEdge(src, 0); got != image.Image(src) {
		t.Fatalf("maxEdge <= 0 should mean no scaling")
	}
}
