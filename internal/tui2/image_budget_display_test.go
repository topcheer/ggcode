package tui2

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	ggimage "github.com/topcheer/ggcode/internal/image"
)

// The display-side decoders (transcript thumbnail, native re-encode, preview
// transform) used to call stdlib image.Decode, which allocates the full bitmap
// from the header: a tiny PNG declaring 65535x65535 asks for ~17 GB before a
// pixel is read, and the transcript path (a path merely mentioned in text) has
// no ggimage.Decode on the way in. They must go through the pixel budget. The
// budget is lowered for the test so only ordinary 20x20 images are decoded.
func TestDisplayImageDecodeRejectsOverBudgetImages(t *testing.T) {
	var pb, jb bytes.Buffer
	src := image.NewRGBA(image.Rect(0, 0, 20, 20))
	if err := png.Encode(&pb, src); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jb, src, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	pngData, jpegData := pb.Bytes(), jb.Bytes()

	// In budget (50M pixels) everything decodes as before.
	if _, err := decodeImageRef(ImageRef{Data: pngData}); err != nil {
		t.Fatalf("in-budget PNG must decode: %v", err)
	}
	if _, ok := transformPreviewRef(ImageRef{Data: pngData}, 2, 0); !ok {
		t.Fatal("in-budget PNG must transform")
	}

	restore := ggimage.SetDecodePixelBudget(100) // 20x20 = 400 pixels > 100
	defer restore()

	if _, err := decodeImageRef(ImageRef{Data: pngData}); err == nil || !strings.Contains(err.Error(), "pixel limit") {
		t.Fatalf("decodeImageRef must reject an over-budget PNG, got %v", err)
	}
	// PNG passes through encodeNativeImage undecoded, so the re-encode path is
	// exercised with a JPEG.
	if data, err := encodeNativeImage(ImageRef{Data: jpegData}); err == nil || !strings.Contains(err.Error(), "pixel limit") {
		t.Fatalf("encodeNativeImage must reject an over-budget JPEG, got %d bytes, err %v", len(data), err)
	}
	if _, ok := transformPreviewRef(ImageRef{Data: pngData}, 2, 0); ok {
		t.Fatal("transformPreviewRef must refuse an over-budget image")
	}
}
