package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/go-opentui/opentui"
)

// An IM message that only carries an image must still reach the agent.
func TestIMBridgeForwardsImageAttachments(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	submitted := make(chan string, 4)
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "im-image",
		OnSubmit:     func(text string) { submitted <- text },
		OnUserPrompt: func(string, string) {},
	})
	startTUI2App(t, app)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	bridge := &tui2IMBridge{shell: func() *tui2.Shell { return sh }, emitter: sink, lang: "en"}
	msg := im.InboundMessage{
		Envelope: im.Envelope{Adapter: "ggcode03", ReceivedAt: time.Now()},
		Attachments: []im.Attachment{{
			Kind:       im.AttachmentImage,
			MIME:       "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		}},
	}
	if err := bridge.SubmitInboundMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-submitted:
		if p == "" {
			t.Fatal("image-only IM message produced an empty prompt")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image-only IM message was dropped")
	}
	if len(sink.texts) != 0 {
		t.Fatalf("no rejection expected, got %q", sink.texts)
	}
}

func TestTunnelImageBlocks(t *testing.T) {
	blocks := tunnelImageBlocks([]tunnel.ImageData{
		{MIME: "image/png", Data: "abc"},
		{MIME: "image/jpeg", Data: ""},
	})
	if len(blocks) != 1 || blocks[0].ImageMIME != "image/png" || blocks[0].ImageData != "abc" {
		t.Fatalf("tunnelImageBlocks = %+v, want the single non-empty image", blocks)
	}
	if tunnelImageBlocks(nil) != nil && len(tunnelImageBlocks(nil)) != 0 {
		t.Fatal("no images should yield no blocks")
	}
}

func TestIMPromptTextPreservesVoiceAndFileAttachments(t *testing.T) {
	voice := im.InboundMessage{
		Attachments: []im.Attachment{{Kind: im.AttachmentVoice, Transcript: "build the project"}},
	}
	if got := imPromptText(voice, ""); got != "build the project" {
		t.Fatalf("voice-only prompt = %q, want transcript", got)
	}
	file := im.InboundMessage{
		Text: "please read this",
		Attachments: []im.Attachment{{
			Kind: im.AttachmentFile, Name: "notes.txt", Path: "/tmp/notes.txt",
		}},
	}
	got := imPromptText(file, file.Text)
	if !strings.Contains(got, "please read this") || !strings.Contains(got, "/tmp/notes.txt") {
		t.Fatalf("file prompt = %q, want caption and path hint", got)
	}
	captionedVoice := im.InboundMessage{
		Text:        "listen",
		Attachments: []im.Attachment{{Kind: im.AttachmentVoice, Transcript: "transcribed"}},
	}
	if got := imPromptText(captionedVoice, captionedVoice.Text); !strings.Contains(got, "listen") || !strings.Contains(got, "transcribed") {
		t.Fatalf("captioned voice prompt = %q, want both parts", got)
	}
}
