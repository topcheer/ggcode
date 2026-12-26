package image

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
)

// DecodeVerified is the display-side decoder (transcript thumbnails, native
// re-encode, preview transforms). It must apply the same pixel budget as
// Decode before the allocating image.Decode: the budget is lowered here so a
// plain 20x20 PNG exercises the rejection path without any real bomb header.
func TestDecodeVerifiedEnforcesPixelBudget(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 20, 20))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()

	if DecodePixelBudget() != MaxPixels {
		t.Fatalf("default budget = %d, want MaxPixels %d", DecodePixelBudget(), MaxPixels)
	}
	if _, err := DecodeVerified(data); err != nil {
		t.Fatalf("default budget must decode a 20x20 PNG: %v", err)
	}

	restore := SetDecodePixelBudget(100) // 20x20 = 400 pixels > 100
	defer restore()
	if DecodePixelBudget() != 100 {
		t.Fatalf("budget after override = %d, want 100", DecodePixelBudget())
	}
	if _, err := DecodeVerified(data); err == nil || !strings.Contains(err.Error(), "pixel limit") {
		t.Fatalf("DecodeVerified must reject a 400-pixel image under a 100-pixel budget, got %v", err)
	}
	// The paste path's Decode honours the same budget.
	if _, err := Decode(data); err == nil || !strings.Contains(err.Error(), "pixel limit") {
		t.Fatalf("Decode must reject a 400-pixel image under a 100-pixel budget, got %v", err)
	}

	restore()
	if DecodePixelBudget() != MaxPixels {
		t.Fatalf("restore must bring the budget back to MaxPixels, got %d", DecodePixelBudget())
	}
	if _, err := DecodeVerified(data); err != nil {
		t.Fatalf("restored budget must decode again: %v", err)
	}
}

// A header the stdlib cannot parse is reported, not decoded.
func TestDecodeVerifiedRejectsUndecodableData(t *testing.T) {
	if _, err := DecodeVerified([]byte("not an image")); err == nil {
		t.Fatal("garbage must fail")
	}
	big := make([]byte, MaxSize+1)
	if _, err := DecodeVerified(big); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized input must fail the byte cap before any decode, got %v", err)
	}
}
