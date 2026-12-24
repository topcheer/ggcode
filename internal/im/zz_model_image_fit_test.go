package im

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// An image attachment from an IM user reaches the model fitted: long edge
// capped, JPEG. The hint text is unaffected.
func TestInboundImageAttachmentIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1200, 300))
	for x := 0; x < 1200; x++ {
		for y := 0; y < 300; y++ {
			img.Set(x, y, color.RGBA{9, uint8(x % 256), 220, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	msg := InboundMessage{
		Text:        "what is this?",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "wide.png", MIME: "image/png", DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes())}},
	}
	var image *provider.ContentBlock
	blocks := msg.ProviderContent()
	for i := range blocks {
		if blocks[i].Type == "image" {
			image = &blocks[i]
		}
	}
	if image == nil {
		t.Fatal("no image block")
	}
	if image.ImageMIME != "image/jpeg" {
		t.Fatalf("image MIME = %q, want image/jpeg", image.ImageMIME)
	}
	data, err := base64.StdEncoding.DecodeString(image.ImageData)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}
