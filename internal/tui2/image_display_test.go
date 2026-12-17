package tui2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestExtractImageCandidates(t *testing.T) {
	path := writeTestPNG(t)
	text := "Here is ![dot](" + path + ")\nand bare " + path + "\nurl https://example.com/a.png"
	cands := extractImageCandidates(text)
	found := false
	for _, c := range cands {
		if c == path {
			found = true
		}
		if strings.Contains(c, "://") {
			t.Fatalf("URL should be ignored: %q", c)
		}
	}
	if !found {
		t.Fatalf("candidates = %v, want %q", cands, path)
	}
}

func TestAssistantImageDetectionCreatesThumbnailAndPreview(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Here it is\n\n![dot](" + path + ")"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "image-detect", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "show the image")
	waitForUI(t, app, "image entry detected", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryImage && e.Image.Label == "dot.png" {
				return true
			}
		}
		return false
	})
	waitText(t, app, sim, "IMAGE")
	waitText(t, app, sim, "\u2580")

	clickText(t, sim, app, "IMAGE \u00b7 dot.png")
	waitForUI(t, app, "preview overlay opens", func() bool { return sh.imagePreview != nil })
	waitText(t, app, sim, "esc close")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "preview overlay closes", func() bool { return sh.imagePreview == nil })
}

func TestToolResultImageDetectionCreatesThumbnail(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"screenshot"}`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "run_command"},
			Result: "saved to " + path,
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "image-tool", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "take screenshot")
	waitForUI(t, app, "tool image entry detected", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryImage && e.Image.Source == "tool" && e.Image.Label == "dot.png" {
				return true
			}
		}
		return false
	})
	waitText(t, app, sim, "IMAGE \u00b7 dot.png \u00b7 tool")
	waitText(t, app, sim, "\u2580")
}

func TestResolveImagePathFileURIAndTilde(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "image-path"})
	if got := sh.resolveImagePath("file://" + path); got != path {
		t.Fatalf("file URI resolved to %q, want %q", got, path)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(home, "dot.png")
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sh.resolveImagePath("~/dot.png"); got != dst {
		t.Fatalf("tilde path resolved to %q, want %q", got, dst)
	}
	if w, h, ok := imageRefDimensions(ImageRef{Path: dst}); !ok || w != 2 || h != 2 {
		t.Fatalf("imageRefDimensions = %d,%d,%v", w, h, ok)
	}
}
