// sampling regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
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

// ---- from zz_issue1484_sampling_test.go ----

type fakeSamplingProvider struct {
	provider.Provider
	chat provider.ChatResponse
}

func (f *fakeSamplingProvider) Name() string { return "fake" }
func (f *fakeSamplingProvider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	resp := f.chat
	return &resp, nil
}

func samplingParams(maxTokens int) mcp.SamplingParams {
	return mcp.SamplingParams{
		Messages:  []mcp.SamplingMessage{{Role: "user", Content: mcp.SamplingContent{Type: "text", Text: "hi"}}},
		MaxTokens: maxTokens,
	}
}

func textResp(text string, outputTokens int, stopReason string) provider.ChatResponse {
	return provider.ChatResponse{
		Message:    provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock(text)}},
		Usage:      provider.TokenUsage{OutputTokens: outputTokens},
		StopReason: stopReason,
	}
}

func TestIssue1484C_TruthBeatsHeuristic(t *testing.T) {
	p := &fakeSamplingProvider{chat: textResp("cut", 30, "max_tokens")}
	res, err := mcpSamplingHandlerWith(context.Background(), samplingParams(64), p)
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "max_tokens" {
		t.Fatalf("provider-reported max_tokens must win, got %q", res.StopReason)
	}
}

func TestIssue1484C_NaturalLengthNotMisreported(t *testing.T) {
	p := &fakeSamplingProvider{chat: textResp("long natural answer", 100, "end_turn")}
	res, err := mcpSamplingHandlerWith(context.Background(), samplingParams(64), p)
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "end_turn" {
		t.Fatalf("natural length must not be misreported as max_tokens, got %q", res.StopReason)
	}
}

func TestIssue1484C_StopSequenceRelayed(t *testing.T) {
	p := &fakeSamplingProvider{chat: textResp("ok", 5, "stop_sequence")}
	res, err := mcpSamplingHandlerWith(context.Background(), samplingParams(64), p)
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "stop_sequence" {
		t.Fatalf("stop_sequence must be relayed, got %q", res.StopReason)
	}
}

func TestIssue1484C_NonMCPValueFoldsToEndTurn(t *testing.T) {
	p := &fakeSamplingProvider{chat: textResp("no", 5, "refusal")}
	res, err := mcpSamplingHandlerWith(context.Background(), samplingParams(64), p)
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "end_turn" {
		t.Fatalf("refusal must fold to end_turn, got %q", res.StopReason)
	}
}

func TestIssue1484C_HeuristicFallbackWhenProviderSilent(t *testing.T) {
	p := &fakeSamplingProvider{chat: textResp("cut", 100, "")}
	res, err := mcpSamplingHandlerWith(context.Background(), samplingParams(64), p)
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "max_tokens" {
		t.Fatalf("silent provider must keep length heuristic, got %q", res.StopReason)
	}
}

// ---- from zz_model_image_fit_test.go ----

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
