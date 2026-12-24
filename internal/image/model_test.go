package image

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func modelTestPNG(t *testing.T, w, h int, fill color.Color) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeJPEGDims(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, _, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return cfg.Width, cfg.Height
}

func TestFitForModel_DownscalesLongEdgeTo800(t *testing.T) {
	// Landscape: width is the long edge.
	out := FitForModel(Image{Data: modelTestPNG(t, 1600, 400, color.RGBA{200, 30, 30, 255}), MIME: MIMEPNG, Width: 1600, Height: 400})
	if out.MIME != MIMEJPEG {
		t.Fatalf("MIME = %q, want %q", out.MIME, MIMEJPEG)
	}
	if out.Width != 800 || out.Height != 200 {
		t.Fatalf("reported %dx%d, want 800x200", out.Width, out.Height)
	}
	if w, h := decodeJPEGDims(t, out.Data); w != 800 || h != 200 {
		t.Fatalf("encoded %dx%d, want 800x200", w, h)
	}
	// Portrait: height is the long edge.
	out = FitForModel(Image{Data: modelTestPNG(t, 400, 1600, color.RGBA{30, 30, 200, 255}), MIME: MIMEPNG, Width: 400, Height: 1600})
	if out.Width != 200 || out.Height != 800 {
		t.Fatalf("portrait reported %dx%d, want 200x800", out.Width, out.Height)
	}
}

func TestFitForModel_SmallImageKeepsSizeBecomesJPEG(t *testing.T) {
	src := modelTestPNG(t, 300, 200, color.RGBA{0, 128, 0, 255})
	out := FitForModel(Image{Data: src, MIME: MIMEPNG, Width: 300, Height: 200})
	if out.MIME != MIMEJPEG {
		t.Fatalf("MIME = %q, want %q (small images are still re-encoded)", out.MIME, MIMEJPEG)
	}
	if out.Width != 300 || out.Height != 200 {
		t.Fatalf("reported %dx%d, want 300x200 (never upscaled)", out.Width, out.Height)
	}
	if bytes.Equal(out.Data, src) {
		t.Fatal("data unchanged; want JPEG re-encode")
	}
}

func TestFitForModel_ExactlyAtCapIsNotResized(t *testing.T) {
	out := FitForModel(Image{Data: modelTestPNG(t, 800, 600, color.RGBA{0, 0, 0, 255}), MIME: MIMEPNG})
	if out.Width != 800 || out.Height != 600 {
		t.Fatalf("reported %dx%d, want 800x600", out.Width, out.Height)
	}
}

func TestFitForModel_PassthroughGIFAndWebP(t *testing.T) {
	var gbuf bytes.Buffer
	if err := gif.Encode(&gbuf, goimage.NewRGBA(goimage.Rect(0, 0, 50, 40)), nil); err != nil {
		t.Fatal(err)
	}
	gifBytes := gbuf.Bytes()
	out := FitForModel(Image{Data: gifBytes, MIME: MIMEGIF})
	if out.MIME != MIMEGIF || !bytes.Equal(out.Data, gifBytes) {
		t.Fatal("GIF must pass through unchanged (animation would be lost)")
	}
	// A minimal WebP canvas header: the package registers no WebP decoder, so
	// the bytes are handed downstream as they are.
	webp := []byte("RIFF\x1a\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x9f\x00\x4f\x00\x00\x00")
	out = FitForModel(Image{Data: webp, MIME: MIMEWEBP, Width: 160, Height: 80})
	if out.MIME != MIMEWEBP || !bytes.Equal(out.Data, webp) {
		t.Fatal("WebP must pass through unchanged (no decoder registered)")
	}
}

func TestFitForModel_PassthroughOnDecodeFailure(t *testing.T) {
	garbage := []byte("not an image at all")
	if out := FitForModel(Image{Data: garbage, MIME: MIMEPNG}); !bytes.Equal(out.Data, garbage) || out.MIME != MIMEPNG {
		t.Fatal("undecodable PNG must pass through unchanged")
	}
	if out := FitForModel(Image{}); len(out.Data) != 0 || out.MIME != "" {
		t.Fatal("empty image must pass through unchanged")
	}
	// A JPEG that starts right but is truncated: Decode fails, original returned.
	truncated := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0}
	if out := FitForModel(Image{Data: truncated, MIME: MIMEJPEG}); !bytes.Equal(out.Data, truncated) {
		t.Fatal("truncated JPEG must pass through unchanged")
	}
}

func TestFitForModel_SniffsMIMEWhenEmpty(t *testing.T) {
	out := FitForModel(Image{Data: modelTestPNG(t, 1200, 100, color.RGBA{1, 2, 3, 255})})
	if out.MIME != MIMEJPEG || out.Width != 800 {
		t.Fatalf("empty MIME should be sniffed and the image fitted: got %q %dx%d", out.MIME, out.Width, out.Height)
	}
}

func TestFitForModel_FlattensTransparencyOnWhite(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 64, 64)) // fully transparent
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	out := FitForModel(Image{Data: buf.Bytes(), MIME: MIMEPNG})
	dec, err := jpeg.Decode(bytes.NewReader(out.Data))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := dec.At(32, 32).RGBA()
	if r < 0xf000 || g < 0xf000 || b < 0xf000 {
		t.Fatalf("transparent pixel became (%d,%d,%d); want white", r>>8, g>>8, b>>8)
	}
}

func TestFitForModelBase64_RoundTripAndPassthrough(t *testing.T) {
	src := modelTestPNG(t, 1000, 500, color.RGBA{9, 9, 9, 255})
	mime, b64 := FitForModelBase64(MIMEPNG, base64.StdEncoding.EncodeToString(src))
	if mime != MIMEJPEG {
		t.Fatalf("mime = %q, want %q", mime, MIMEJPEG)
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodeJPEGDims(t, data); w != 800 || h != 400 {
		t.Fatalf("encoded %dx%d, want 800x400", w, h)
	}
	// Invalid base64 and undecodable bodies come back exactly as given.
	if m, b := FitForModelBase64(MIMEPNG, "!!!not base64!!!"); m != MIMEPNG || b != "!!!not base64!!!" {
		t.Fatal("invalid base64 must pass through unchanged")
	}
	in := base64.StdEncoding.EncodeToString([]byte("junk"))
	if m, b := FitForModelBase64(MIMEPNG, in); m != MIMEPNG || b != in {
		t.Fatal("undecodable body must pass through unchanged")
	}
}
