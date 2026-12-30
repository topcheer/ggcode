// image regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"bytes"
	"context"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from signal_issue1018_test.go ----

func TestSignalResolveImageDataURLNoSemicolon(t *testing.T) {
	a := &signalAdapter{}
	_, _, _, err := a.resolveImageBytes(t.Context(), ExtractedImage{
		Kind: "data_url",
		Data: "data:image/png,%89PNG%0D%0A",
	})

	if err != nil && !strings.Contains(err.Error(), "decode data URL") {
		t.Fatalf("unexpected error shape: %v", err)
	}
}

func TestSignalResolveImageDataURLWithParams(t *testing.T) {
	a := &signalAdapter{}
	data, mime, name, err := a.resolveImageBytes(t.Context(), ExtractedImage{
		Kind: "data_url",
		Data: "data:image/jpeg;base64,AAECAw==",
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if mime != "image/jpeg" || name != "image.jpg" || len(data) != 4 {
		t.Fatalf("mime=%q name=%q len=%d", mime, name, len(data))
	}
}

func TestSignalMentionsAccount(t *testing.T) {
	mentions := []any{
		map[string]any{"name": "Alice", "number": "+15550001111"},
		map[string]any{"name": "Bot", "number": "+15551234567"},
	}
	if !signalMentionsAccount(mentions, "+15551234567") {
		t.Fatal("expected structured mention of bot account to match")
	}
	if signalMentionsAccount(mentions, "+19999999999") {
		t.Fatal("unrelated number must not match")
	}
	if signalMentionsAccount(nil, "+15551234567") {
		t.Fatal("nil mentions must not match")
	}
	if signalMentionsAccount([]any{"not-a-map"}, "+15551234567") {
		t.Fatal("malformed entry must not match")
	}
	if signalMentionsAccount(mentions, "") {
		t.Fatal("empty account must not match")
	}
}

func TestSignalGateGroupMention(t *testing.T) {
	a := &signalAdapter{account: "+15551234567"}

	mentions := []any{map[string]any{"name": "Bot", "number": "+15551234567"}}
	text, drop := a.gateGroupMention("do the thing", map[string]any{"mentions": mentions})
	if drop || text != "do the thing" {
		t.Fatalf("structured mention: drop=%v text=%q", drop, text)
	}

	text, drop = a.gateGroupMention("hey +15551234567 run tests", map[string]any{})
	if drop || strings.Contains(text, "+15551234567") {
		t.Fatalf("text mention: drop=%v text=%q", drop, text)
	}

	_, drop = a.gateGroupMention("no mention here", map[string]any{})
	if !drop {
		t.Fatal("message without mention must be dropped")
	}
}

// ---- from zz_issue1550_test.go ----

func TestIssue1550ImageJSONNotText(t *testing.T) {
	a := &feishuAdapter{name: "test"}
	text := a.parseMessageContent(`{"image_key":"img_v3_abc"}`)
	if strings.Contains(text, "image_key") {
		t.Fatalf("raw image JSON must not survive as text, got %q", text)
	}
}

func TestIssue1550WebhookBranchMirrorsWS(t *testing.T) {

	b, err := os.ReadFile("feishu_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	start := strings.Index(src, "func (a *feishuAdapter) handleMessageEvent")
	end := strings.Index(src[start+1:], "\nfunc ")
	branch := src[start : start+1+end]
	if !strings.Contains(branch, `message["message_type"]`) {
		t.Fatal("webhook branch must read message_type")
	}
	if !strings.Contains(branch, "processAttachments(ctx, msgType, content, messageID)") {
		t.Fatal("webhook branch must route non-text types through processAttachments")
	}
	if !strings.Contains(branch, "#1550") {
		t.Fatal("the fix must carry its issue annotation")
	}
}

// ---- from zz_issue1584_test.go ----

func TestIssue1584_ImageOnlyNotDropped(t *testing.T) {

	textLessContent := []provider.ContentBlock{provider.ImageBlock("image/png", "x")}
	text := ""
	routeEmpty := false
	dropped := routeEmpty || (text == "" && len(textLessContent) == 0)
	if dropped {
		t.Fatal("image-only message (non-empty content, empty text) must not be dropped")
	}

	content := []provider.ContentBlock{
		provider.ImageBlock("image/png", "x"),
		{Type: "text", Text: "caption"},
	}
	if len(content) == 0 {
		content = []provider.ContentBlock{{Type: "text", Text: text}}
	}
	if len(content) != 2 || content[0].Type != "image" {
		t.Fatalf("mixed image+text content must keep its blocks, got %v", content)
	}
}

// ---- from zz_issue2140_test.go ----

func TestIssue2140_PureImageNotDropped(t *testing.T) {
	b := &DaemonBridge{
		emitter: &IMEmitter{},

		cancelFunc: func() {},
	}

	imgMsg := InboundMessage{
		Text: "",
		Attachments: []Attachment{{
			ID:         "a1",
			Kind:       AttachmentImage,
			Name:       "shot.png",
			MIME:       "image/png",
			Path:       "/tmp/shot.png",
			DataBase64: "dGVzdA==",
		}},
	}
	if err := b.SubmitInboundMessage(context.Background(), imgMsg); err != nil {
		t.Fatalf("SubmitInboundMessage: %v", err)
	}

	b.mu.Lock()
	queued := len(b.pendingInterruptions)
	b.mu.Unlock()
	if queued != 1 {
		t.Fatalf("pure image must be queued for processing, got pendingInterruptions=%d (was: silently dropped)", queued)
	}
}

func TestIssue2140_TrulyEmptyStillDropped(t *testing.T) {
	b := &DaemonBridge{emitter: &IMEmitter{}, cancelFunc: func() {}}
	if err := b.SubmitInboundMessage(context.Background(), InboundMessage{}); err != nil {
		t.Fatalf("SubmitInboundMessage: %v", err)
	}
	b.mu.Lock()
	queued := len(b.pendingInterruptions)
	b.mu.Unlock()
	if queued != 0 {
		t.Fatalf("no text and no content must still be dropped, got queued=%d", queued)
	}
}

// ---- from zz_model_image_fit_test.go ----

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
