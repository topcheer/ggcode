package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// Every tool-result image passes the chat_tool_loop choke point fitted -
// plugin gRPC results included, since they arrive as plain Result.Images.
func TestToolResultImagesAreFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), 50, 160, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	registry := tool.NewRegistry()
	if err := registry.Register(mockTool{name: "shot", result: tool.Result{Content: "ok", Images: []tool.ResultImage{{MIME: "image/png", Base64: base64.StdEncoding.EncodeToString(buf.Bytes())}}}}); err != nil {
		t.Fatal(err)
	}
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("c1", "shot", []byte(`{}`))}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}},
	}}
	a := NewAgent(mp, registry, "", 2)
	a.SetSupportsVision(true)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	var fitted *provider.ContentImage
	for _, msgs := range mp.capturedMsgs {
		for _, m := range msgs {
			for _, b := range m.Content {
				if b.Type == "tool_result" && len(b.Images) > 0 {
					fitted = &b.Images[0]
				}
			}
		}
	}
	if fitted == nil {
		t.Fatal("no tool-result image reached the provider (vision off?)")
	}
	if fitted.MIME != "image/jpeg" {
		t.Fatalf("tool-result image MIME = %q, want image/jpeg", fitted.MIME)
	}
	data, err := base64.StdEncoding.DecodeString(fitted.Base64)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}

// A NoFit result image (a 1:1 observation shot whose coordinates the result
// text relies on) crosses the choke point exactly as produced. Dropping the
// exemption turns this red: the image would arrive as JPEG 800x200.
func TestToolResultNoFitImagePassesTheChokePointUntouched(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{10, uint8(x % 256), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	original := base64.StdEncoding.EncodeToString(buf.Bytes())
	registry := tool.NewRegistry()
	if err := registry.Register(mockTool{name: "observe", result: tool.Result{Content: "1.00x", Images: []tool.ResultImage{{MIME: "image/png", Base64: original, Width: 1600, Height: 400, NoFit: true}}}}); err != nil {
		t.Fatal(err)
	}
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("c1", "observe", []byte(`{}`))}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}},
	}}
	a := NewAgent(mp, registry, "", 2)
	a.SetSupportsVision(true)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	for _, msgs := range mp.capturedMsgs {
		for _, m := range msgs {
			for _, b := range m.Content {
				if b.Type == "tool_result" && len(b.Images) > 0 {
					if b.Images[0].MIME != "image/png" || b.Images[0].Base64 != original {
						t.Fatalf("NoFit image was changed at the choke point: %s (%d bytes of base64)", b.Images[0].MIME, len(b.Images[0].Base64))
					}
					return
				}
			}
		}
	}
	t.Fatal("no tool-result image reached the provider")
}
