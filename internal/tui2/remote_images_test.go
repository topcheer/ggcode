package tui2

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func testPNGBase64(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// Remote image blocks (WebUI upload, tunnel picture, IM attachment) must reach
// the model like a pasted image instead of being dropped.
func TestSubmitExternalContentAttachesImages(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	type turn struct {
		prompt  string
		content []provider.ContentBlock
	}
	turns := make(chan turn, 4)
	fake := &fakeBackend{}
	fake.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		turns <- turn{prompt: prompt, content: req.Content}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "remote-image", Backend: fake})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	if reason := sh.SubmitExternalContent("ggcode03", "what is this?", []provider.ContentBlock{
		provider.ImageBlock("image/png", testPNGBase64(t)),
	}); reason != "" {
		t.Fatalf("image prompt was not accepted: %q", reason)
	}
	select {
	case got := <-turns:
		if !strings.Contains(got.prompt, "what is this?") {
			t.Fatalf("prompt = %q, want the submitted text", got.prompt)
		}
		if len(got.content) == 0 || got.content[0].Type != "text" || !strings.Contains(got.content[0].Text, "Attached image path(s)") {
			t.Fatalf("content = %+v, want the text block to carry the attachment hint", got.content)
		}
		images := 0
		for _, blk := range got.content {
			if blk.Type == "image" && strings.HasPrefix(blk.ImageMIME, "image/") && blk.ImageData != "" {
				images++
			}
		}
		if images != 1 {
			t.Fatalf("content blocks = %+v, want one image block", got.content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("turn with the remote image never started")
	}

	// An image-only message still starts a turn instead of vanishing.
	if reason := sh.SubmitExternalContent("ggcode03", "", []provider.ContentBlock{
		provider.ImageBlock("image/png", testPNGBase64(t)),
	}); reason != "" {
		t.Fatalf("image-only message was not accepted: %q", reason)
	}
	select {
	case got := <-turns:
		if strings.TrimSpace(got.prompt) == "" {
			t.Fatal("image-only message produced an empty prompt")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("image-only turn never started")
	}

	// Undecodable image data is reported back, not silently dropped.
	if reason := sh.SubmitExternalContent("ggcode03", "", []provider.ContentBlock{
		provider.ImageBlock("image/png", "not-base64!!"),
	}); reason == "" {
		t.Fatal("an unreadable image must be reported to the sender")
	}
	select {
	case got := <-turns:
		t.Fatalf("unreadable image started a turn: %q", got.prompt)
	default:
	}

	// Empty message: nothing happens, no reason.
	if reason := sh.SubmitExternalContent("ggcode03", "   ", nil); reason != "" {
		t.Fatalf("empty message returned a reason: %q", reason)
	}
}
