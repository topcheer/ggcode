package webui

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"testing"
)

// An uploaded image reaches the model fitted: long edge capped, JPEG.
func TestBuildUserContentImageIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{60, uint8(x % 256), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	msg := &wsUserMessage{Text: "describe"}
	msg.Images = append(msg.Images, struct {
		MIME string `json:"mime"`
		Data string `json:"data"`
	}{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes())})

	content := buildUserContent(msg, func(interface{}) {})
	if len(content) != 2 || content[1].Type != "image" || content[1].ImageMIME != "image/jpeg" {
		t.Fatalf("expected text+jpeg image blocks, got %+v", content)
	}
	data, err := base64.StdEncoding.DecodeString(content[1].ImageData)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}
