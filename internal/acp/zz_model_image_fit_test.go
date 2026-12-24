package acp

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"testing"
)

// Image blocks from an editor session (VS Code / Zed) reach the model fitted.
func TestACPImageBlockIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), 20, 180, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	blocks := acpToProviderContent([]ContentBlock{{Type: "text", Text: "look"}, {Type: "image", ImageMIME: "image/png", ImageData: base64.StdEncoding.EncodeToString(buf.Bytes())}})
	if len(blocks) != 2 || blocks[1].Type != "image" || blocks[1].ImageMIME != "image/jpeg" {
		t.Fatalf("image block = %+v, want image/jpeg", blocks)
	}
	data, err := base64.StdEncoding.DecodeString(blocks[1].ImageData)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}
