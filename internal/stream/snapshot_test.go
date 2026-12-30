package stream

import (
	"image"
	"testing"
)

func TestDirectRendererReturnsRGBAForManager(t *testing.T) {
	r := NewDirectRenderer(320, 240, 14, "", 0, 0)
	img, err := r.Render("Test frame content")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	expectedSize := 320 * 240 * 4
	if len(img.Pix) != expectedSize {
		t.Errorf("Pix len = %d, want %d", len(img.Pix), expectedSize)
	}
	if img.Stride != 320*4 {
		t.Errorf("Stride = %d, want %d", img.Stride, 320*4)
	}

	if img.Rect.Min.X != 0 || img.Rect.Min.Y != 0 {
		t.Errorf("Rect.Min = %v, want (0,0)", img.Rect.Min)
	}
	if img.Stride != img.Rect.Dx()*4 {
		t.Errorf("not contiguous: stride=%d dx*4=%d", img.Stride, img.Rect.Dx()*4)
	}
}

func TestCaptureAndEncodeFrameResizeMismatch(t *testing.T) {
	mgr := NewManager(StreamConfig{Width: 100, Height: 100, FPS: 10, Quality: 20, FontSize: 12})

	mgr.renderer = NewDirectRenderer(50, 50, 14, "", 0, 0)

	mgr.encoder = NewEncoder(100, 100, 26, 15, "software")

	img, err := mgr.renderer.Render("test")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	if img.Rect.Dx() != 50 || img.Rect.Dy() != 50 {
		t.Fatalf("renderer size = %dx%d, want 50x50", img.Rect.Dx(), img.Rect.Dy())
	}

	resized := resizeImage(img, 100, 100)
	if resized.Bounds().Dx() != 100 || resized.Bounds().Dy() != 100 {
		t.Errorf("resized = %dx%d, want 100x100", resized.Bounds().Dx(), resized.Bounds().Dy())
	}

	rgba, ok := resized.(*image.RGBA)
	if !ok {
		t.Error("resized is not *image.RGBA")
		return
	}
	if len(rgba.Pix) != 100*100*4 {
		t.Errorf("resized Pix len = %d, want %d", len(rgba.Pix), 100*100*4)
	}
}
