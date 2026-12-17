package tui2

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func writeTestPNGColor(t *testing.T, name string, r, g, b uint8) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 0xff})
		}
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

func copyTestFile(t *testing.T, src, name string) string {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestSetMessagesImageOrderAndContentDedupe(t *testing.T) {
	first := writeTestPNGColor(t, "first.png", 0xff, 0, 0)
	firstCopy := copyTestFile(t, first, "copy-first.png")
	second := writeTestPNGColor(t, "second.png", 0, 0, 0xff)

	sim := newSim(t, 110, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-order", Backend: &fakeBackend{}})
	startRun(t, app)

	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{
			{Role: "tool", ToolName: "run_command", ToolResult: "saved " + first},
			{Role: "assistant", Text: "between messages"},
			{Role: "tool", ToolName: "run_command", ToolResult: "saved " + firstCopy + " and " + second},
		})
		return true
	})

	entries := uiEval(t, app, func() []*Entry {
		return append([]*Entry(nil), sh.entries...)
	})
	wantKinds := []EntryKind{
		EntryTool, EntryImage, EntryAssistant, EntryTool, EntryImageAlias, EntryImage,
	}
	if len(entries) != len(wantKinds) {
		t.Fatalf("entries = %d, want %d", len(entries), len(wantKinds))
	}
	for i, want := range wantKinds {
		if entries[i].Kind != want {
			t.Fatalf("entry %d kind = %v, want %v", i, entries[i].Kind, want)
		}
	}
	anchor := entries[1]
	if anchor.Image.Label != "first.png" {
		t.Fatalf("anchor label = %q", anchor.Image.Label)
	}
	alias := entries[4]
	if alias.Image.Label != "copy-first.png" {
		t.Fatalf("alias label = %q", alias.Image.Label)
	}
	if alias.ImageAnchorID != anchor.ID || alias.ImageAnchorLabel != "first.png" {
		t.Fatalf("alias anchor = %q/%q, want %q/first.png", alias.ImageAnchorID, alias.ImageAnchorLabel, anchor.ID)
	}
	if entries[5].Image.Label != "second.png" {
		t.Fatalf("second image label = %q", entries[5].Image.Label)
	}
	waitText(t, app, sim, "SAME IMAGE")
}

func TestStreamingDuplicateImagesDedupeOnceAndStayInOrder(t *testing.T) {
	first := writeTestPNGColor(t, "stream-first.png", 0, 0xff, 0)
	firstCopy := copyTestFile(t, first, "stream-copy.png")
	second := writeTestPNGColor(t, "stream-second.png", 0xff, 0xff, 0)

	sim := newSim(t, 110, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	streamed := make(chan struct{})
	release := make(chan struct{})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"one"}`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "run_command"},
			Result: "saved " + first,
		})
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t2", Name: "run_command", Arguments: []byte(`{"command":"two"}`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t2", Name: "run_command"},
			Result: "saved " + firstCopy,
		})
		close(streamed)
		<-release
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventText,
			Text: "done\n\n![second](" + second + ")",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "image-stream", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "list images")
	select {
	case <-streamed:
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not stream duplicate tool result")
	}
	waitForUI(t, app, "streaming duplicate becomes a jump bar", func() bool {
		if !sh.running {
			return false
		}
		images, aliases := 0, 0
		for _, e := range sh.entries {
			switch e.Kind {
			case EntryImage:
				images++
			case EntryImageAlias:
				aliases++
			}
		}
		return images == 1 && aliases == 1
	})
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })

	entries := uiEval(t, app, func() []*Entry {
		return append([]*Entry(nil), sh.entries...)
	})
	var images, aliases int
	var kinds []EntryKind
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
		switch e.Kind {
		case EntryImage:
			images++
		case EntryImageAlias:
			aliases++
		}
	}
	if images != 2 || aliases != 1 {
		t.Fatalf("images=%d aliases=%d, want 2/1 (kinds=%v)", images, aliases, kinds)
	}
	var anchorID string
	for _, e := range entries {
		if e.Kind == EntryImage && e.Image.Label == "stream-first.png" {
			anchorID = e.ID
		}
	}
	if anchorID == "" {
		t.Fatalf("first image anchor missing: %v", kinds)
	}
	for _, e := range entries {
		if e.Kind == EntryImageAlias && e.ImageAnchorID != anchorID {
			t.Fatalf("alias anchor %q, want %q", e.ImageAnchorID, anchorID)
		}
	}
	// The duplicate tool result must not be rescanned into another alias at
	// turn completion.
	lastImage := -1
	assistant := -1
	aliasIdx := -1
	for i, e := range entries {
		switch {
		case e.Kind == EntryImage && e.Image.Label == "stream-second.png":
			lastImage = i
		case e.Kind == EntryAssistant && strings.Contains(e.Text, "done"):
			assistant = i
		case e.Kind == EntryImageAlias && e.Image.Label == "stream-copy.png":
			aliasIdx = i
		}
	}
	if lastImage < 0 || assistant < 0 || aliasIdx < 0 {
		t.Fatalf("missing expected entries: kinds=%v", kinds)
	}
	if !(aliasIdx < assistant && assistant < lastImage) {
		t.Fatalf("order alias=%d assistant=%d secondImage=%d", aliasIdx, assistant, lastImage)
	}
}

func TestImageAliasClickJumpsToAnchor(t *testing.T) {
	first := writeTestPNGColor(t, "jump-first.png", 0x80, 0, 0x80)
	firstCopy := copyTestFile(t, first, "jump-copy.png")

	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-jump", Backend: &fakeBackend{}})
	startRun(t, app)

	msgs := []Message{{Role: "tool", ToolName: "run_command", ToolResult: "saved " + first}}
	for i := 0; i < 16; i++ {
		msgs = append(msgs, Message{Role: "assistant", Text: "filler message to push the image off screen"})
	}
	msgs = append(msgs, Message{Role: "tool", ToolName: "run_command", ToolResult: "again " + firstCopy})
	uiEval(t, app, func() bool {
		sh.SetMessages(msgs)
		return true
	})
	waitText(t, app, sim, "SAME IMAGE")

	clickText(t, sim, app, "SAME IMAGE")
	waitForUI(t, app, "alias click highlights anchor", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryImage && e.Image.Label == "jump-first.png" {
				return e.Highlighted
			}
		}
		return false
	})
	waitText(t, app, sim, "IMAGE \u00b7 jump-first.png")
	waitText(t, app, sim, "Jumped to image: jump-first.png")
}
