package agentruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"testing"

	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/provider"
)

// Image content in an MCP sampling request reaches the model fitted.
func TestMCPSamplingImageIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{30, uint8(x % 256), 170, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := &recordingSamplingProvider{chat: textResp("ok", 1, "end_turn")}
	params := mcp.SamplingParams{
		Messages: []mcp.SamplingMessage{{Role: "user", Content: mcp.SamplingContent{
			Type: "image", MIMEType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes()),
		}}},
		MaxTokens: 16,
	}
	if _, err := mcpSamplingHandlerWith(context.Background(), params, p); err != nil {
		t.Fatal(err)
	}
	var image *provider.ContentBlock
	for i := range p.gotMsgs {
		for j := range p.gotMsgs[i].Content {
			if p.gotMsgs[i].Content[j].Type == "image" {
				image = &p.gotMsgs[i].Content[j]
			}
		}
	}
	if image == nil {
		t.Fatal("no image block reached the provider")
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
