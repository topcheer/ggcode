package qrcode

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
)

func TestRenderCompactBasic(t *testing.T) {
	out, err := RenderCompact("https://example.etunnel.dev/#token=abc123")
	if err != nil {
		t.Fatalf("RenderCompact: %v", err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 8 {
		t.Fatalf("QR too small: %d lines", len(lines))
	}
	// Half-block renderer: every line uses only the four half/full-block runes or space.
	for i, l := range lines {
		for _, r := range l {
			switch r {
			case '█', '▀', '▄', ' ':
			default:
				t.Fatalf("line %d has non-block rune %q", i, r)
			}
		}
	}
}

func TestRenderCompactEmpty(t *testing.T) {
	if _, err := RenderCompact("   "); err == nil {
		t.Fatal("blank content must error")
	}
}

func TestRenderFromPNG(t *testing.T) {
	const content = "sgapi:/v1/qrcodelink?uri=tsdevice-uuid%3D%3Dgh2%2Babcd&device_name=ggcode"
	// Rasterize our own bitmap the way a login service hands out QR images:
	// black modules on white, 8px per module, a 4-module quiet zone.
	bitmap, err := Bitmap(content)
	if err != nil {
		t.Fatalf("Bitmap: %v", err)
	}
	const scale, quiet = 8, 4
	side := (len(bitmap) + quiet*2) * scale
	img := image.NewPaletted(image.Rect(0, 0, side, side), color.Palette{color.White, color.Black})
	black := image.NewUniform(color.Black)
	for r, row := range bitmap {
		for c, on := range row {
			if !on {
				continue
			}
			x0 := (c + quiet) * scale
			y0 := (r + quiet) * scale
			draw.Draw(img, image.Rect(x0, y0, x0+scale, y0+scale), black, image.Point{}, draw.Src)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	got, err := RenderFromPNG(buf.Bytes())
	if err != nil {
		t.Fatalf("RenderFromPNG: %v", err)
	}
	want, err := RenderCompact(content)
	if err != nil {
		t.Fatalf("RenderCompact: %v", err)
	}
	if got != want {
		t.Fatalf("RenderFromPNG re-rendered a different code:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderFromPNGGarbage(t *testing.T) {
	if _, err := RenderFromPNG([]byte("not a png")); err == nil {
		t.Fatal("RenderFromPNG(garbage) succeeded, want decode error")
	}
	// A valid PNG without a QR code must fail too, not render an empty code.
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if _, err := RenderFromPNG(buf.Bytes()); err == nil {
		t.Fatal("RenderFromPNG(blank PNG) succeeded, want content decode error")
	}
}
