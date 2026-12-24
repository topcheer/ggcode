package main

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"testing"
)

// Image on stdin reaches the model fitted: long edge capped, JPEG.
func TestBuildPipePromptImageIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), 7, 200, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	_, blocks, err := buildPipePrompt("describe", b.Bytes())
	if err != nil {
		t.Fatalf("buildPipePrompt: %v", err)
	}
	if len(blocks) != 2 || blocks[1].Type != "image" || blocks[1].ImageMIME != "image/jpeg" {
		t.Fatalf("expected text+jpeg image blocks, got %+v", blocks)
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
