package image

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func testBitmap(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 255 / max(w, 1)), G: uint8(y * 255 / max(h, 1)), B: 0x40, A: 0xff})
		}
	}
	return img
}

func TestFinalizeBitmap_PNGAndResize(t *testing.T) {
	img, err := FinalizeBitmap(testBitmap(400, 200), ScreenshotOptions{Format: "png", MaxWidth: 100})
	if err != nil {
		t.Fatalf("FinalizeBitmap: %v", err)
	}
	if img.MIME != MIMEPNG {
		t.Errorf("MIME: got %q want %q", img.MIME, MIMEPNG)
	}
	if img.Width != 100 || img.Height != 50 {
		t.Errorf("size: got %dx%d want 100x50", img.Width, img.Height)
	}
	decoded, err := decodeImageData(img.Data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := decoded.Bounds().Dx(); got != 100 {
		t.Errorf("decoded width: got %d want 100", got)
	}
}

func TestFinalizeBitmap_JPEGConversion(t *testing.T) {
	img, err := FinalizeBitmap(testBitmap(80, 60), ScreenshotOptions{Format: "jpeg", Quality: 70})
	if err != nil {
		t.Fatalf("FinalizeBitmap: %v", err)
	}
	if img.MIME != MIMEJPEG {
		t.Errorf("MIME: got %q want %q", img.MIME, MIMEJPEG)
	}
	if !bytes.HasPrefix(img.Data, []byte{0xFF, 0xD8, 0xFF}) {
		t.Error("jpeg data lacks the SOI marker")
	}
	if img.Width != 80 || img.Height != 60 {
		t.Errorf("size: got %dx%d want 80x60", img.Width, img.Height)
	}
}

func TestFinalizeBitmap_RawAndOutputPaths(t *testing.T) {
	dir := t.TempDir()
	rawOut := filepath.Join(dir, "raw.png")
	finalOut := filepath.Join(dir, "final.jpg")
	img, err := FinalizeBitmap(testBitmap(300, 150), ScreenshotOptions{
		Format: "jpeg", Quality: 80, MaxWidth: 150, RawOutputPath: rawOut, OutputPath: finalOut,
	})
	if err != nil {
		t.Fatalf("FinalizeBitmap: %v", err)
	}
	rawBytes, err := os.ReadFile(rawOut)
	if err != nil {
		t.Fatalf("raw file: %v", err)
	}
	rawImg, err := decodeImageData(rawBytes)
	if err != nil {
		t.Fatalf("decode raw: %v", err)
	}
	if got := rawImg.Bounds().Dx(); got != 300 {
		t.Errorf("raw width: got %d want the full-resolution 300", got)
	}
	finalBytes, err := os.ReadFile(finalOut)
	if err != nil {
		t.Fatalf("final file: %v", err)
	}
	if !bytes.Equal(finalBytes, img.Data) {
		t.Error("output file does not match the returned bytes")
	}
	if img.Width != 150 || img.Height != 75 {
		t.Errorf("final size: got %dx%d want 150x75", img.Width, img.Height)
	}
}

func TestFinalizeBitmap_EmptyImage(t *testing.T) {
	if _, err := FinalizeBitmap(image.NewRGBA(image.Rect(0, 0, 0, 0)), ScreenshotOptions{}); err == nil {
		t.Error("FinalizeBitmap(empty): got nil error want an error")
	}
}
