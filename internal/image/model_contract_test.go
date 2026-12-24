package image

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"testing"

	xdraw "golang.org/x/image/draw"
)

// fitTestJPEG encodes a w x h opaque JPEG at the given quality.
func fitTestJPEG(t *testing.T, w, h, quality int) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 64, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// referenceEncode runs the fitter's own pipeline on src with the given
// quality, so the test can pin the exact bytes ModelImageJPEGQuality yields.
func referenceEncode(t *testing.T, src []byte, quality int) []byte {
	t.Helper()
	decoded, _, err := goimage.Decode(bytes.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	flat := flattenOnWhite(decoded)
	nw, nh := fitLongEdge(flat.Bounds().Dx(), flat.Bounds().Dy())
	out := goimage.NewRGBA(goimage.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(out, out.Bounds(), flat, flat.Bounds(), xdraw.Src, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The quality constant is load-bearing: a q70 -> q7 mutation must fail here.
func TestFitForModel_PinsJPEGQuality70(t *testing.T) {
	src := modelTestPNG(t, 1000, 500, color.RGBA{200, 40, 40, 255})
	got := FitForModel(Image{Data: src, MIME: MIMEPNG}).Data
	if want := referenceEncode(t, src, 70); !bytes.Equal(got, want) {
		t.Fatalf("fitted bytes differ from a q70 encode of the same bitmap (%d vs %d bytes)", len(got), len(want))
	}
	if other := referenceEncode(t, src, 7); bytes.Equal(got, other) {
		t.Fatal("fitted bytes equal a q7 encode; quality is not pinned")
	}
	if ModelImageJPEGQuality != 70 {
		t.Fatalf("ModelImageJPEGQuality = %d, want 70", ModelImageJPEGQuality)
	}
}

// A JPEG already within the cap and upright is returned untouched, which is
// also what makes a second fit at a downstream choke point a no-op.
func TestFitForModel_SmallJPEGPassesThroughAndFitIsIdempotent(t *testing.T) {
	src := fitTestJPEG(t, 300, 200, 92)
	out := FitForModel(Image{Data: src, MIME: MIMEJPEG})
	if !bytes.Equal(out.Data, src) || out.MIME != MIMEJPEG {
		t.Fatal("a small upright JPEG must pass through unchanged (no second encode)")
	}
	big := FitForModel(Image{Data: fitTestJPEG(t, 1600, 400, 92), MIME: MIMEJPEG})
	again := FitForModel(big)
	if !bytes.Equal(again.Data, big.Data) {
		t.Fatal("fitting an already-fitted JPEG must be a no-op")
	}
}

// An orientation-6 photo is uprighted before the fit: the long edge is the
// displayed one, not the stored one.
func TestFitForModel_HonoursEXIFOrientation(t *testing.T) {
	src := jpegWithOrientation(t, fitTestJPEG(t, 400, 1600, 95), 6)
	out := FitForModel(Image{Data: src, MIME: MIMEJPEG, Width: 400, Height: 1600})
	if out.Width != 800 || out.Height != 200 {
		t.Fatalf("orientation-6 400x1600 fitted to %dx%d, want 800x200 (upright)", out.Width, out.Height)
	}
	if w, h := decodeJPEGDims(t, out.Data); w != 800 || h != 200 {
		t.Fatalf("encoded %dx%d, want 800x200", w, h)
	}
}

// The format comes from the bytes: a GIF mislabelled image/png passes through
// and reaches the provider as image/gif.
func TestFitForModel_TrustsBytesOverDeclaredMIME(t *testing.T) {
	var gbuf bytes.Buffer
	if err := gif.Encode(&gbuf, goimage.NewRGBA(goimage.Rect(0, 0, 40, 30)), nil); err != nil {
		t.Fatal(err)
	}
	gifBytes := gbuf.Bytes()
	out := FitForModel(Image{Data: gifBytes, MIME: MIMEPNG})
	if out.MIME != MIMEGIF || !bytes.Equal(out.Data, gifBytes) {
		t.Fatalf("mislabelled GIF = %s (%d bytes), want image/gif passthrough", out.MIME, len(out.Data))
	}
	mime, b64 := FitForModelBase64(MIMEPNG, base64.StdEncoding.EncodeToString(gifBytes))
	if mime != MIMEGIF || b64 != base64.StdEncoding.EncodeToString(gifBytes) {
		t.Fatalf("FitForModelBase64 = %s, want image/gif with the original body", mime)
	}
}

// A small sideways JPEG is still turned: the passthrough only covers upright
// images (dropping the orientation turn in FitForModel must fail here).
func TestFitForModel_SmallSidewaysJPEGIsTurned(t *testing.T) {
	src := jpegWithOrientation(t, fitTestJPEG(t, 300, 200, 95), 6)
	out := FitForModel(Image{Data: src, MIME: MIMEJPEG})
	if bytes.Equal(out.Data, src) {
		t.Fatal("a sideways JPEG must not pass through unchanged")
	}
	if w, h := decodeJPEGDims(t, out.Data); w != 200 || h != 300 {
		t.Fatalf("turned to %dx%d, want 200x300 (orientation 6 rotates 90 CW)", w, h)
	}
}
