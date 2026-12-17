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

	"github.com/gdamore/tcell/v2"
	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func writeTestPNG(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dot.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImageSlashAttachesImageToNextTurn(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	reqCh := make(chan TurnRequest, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		reqCh <- req
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "image-attach", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending", func() bool { return len(sh.pendingImages) == 1 })
	typeAndEnter(sim, "describe this")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })

	select {
	case req := <-reqCh:
		if len(req.Content) != 2 {
			t.Fatalf("content blocks = %d, want text + image", len(req.Content))
		}
		if req.Content[0].Type != "text" || req.Content[1].Type != "image" {
			t.Fatalf("content types = %s, %s", req.Content[0].Type, req.Content[1].Type)
		}
		if req.Content[1].ImageMIME != "image/png" || req.Content[1].ImageData == "" {
			t.Fatalf("image block = %+v", req.Content[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("turn request not received")
	}
	if len(sh.pendingImages) != 0 {
		t.Fatalf("pending images = %d, want consumed", len(sh.pendingImages))
	}
}

func TestImageSlashListAndClear(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-list", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending", func() bool { return len(sh.pendingImages) == 1 })
	typeAndEnter(sim, "/image list")
	waitForUI(t, app, "image listed", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "dot.png")
	})
	typeAndEnter(sim, "/image clear")
	waitForUI(t, app, "images cleared", func() bool {
		return len(sh.pendingImages) == 0 && strings.Contains(strings.Join(entriesText(sh), "\n"), "Cleared 1 image(s).")
	})
}

func TestCtrlVPastesClipboardImage(t *testing.T) {
	path := writeTestPNG(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "clipboard-image", Backend: &fakeBackend{},
		ClipboardImageProvider: func() ([]ggimage.Image, error) {
			return []ggimage.Image{{Data: data, MIME: "image/png", Width: 2, Height: 2}}, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	waitForUI(t, app, "clipboard image attached", func() bool {
		return len(sh.pendingImages) == 1 && sh.pendingImages[0].img.MIME == "image/png"
	})
	if got := strings.Join(entriesText(sh), "\n"); !strings.Contains(got, "Attached 1 clipboard image(s).") {
		t.Fatalf("entries = %q, want attachment notice", got)
	}
}

func TestCtrlVFallsBackToTextPaste(t *testing.T) {
	sim := newSim(t, 100, 30)
	sim.SetClipboard([]byte("pasted text"))
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "clipboard-text", Backend: &fakeBackend{},
		ClipboardImageProvider: func() ([]ggimage.Image, error) {
			return nil, ggimage.ErrClipboardImageUnavailable
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	waitForUI(t, app, "clipboard text pasted", func() bool {
		return strings.Contains(sh.composer.Value(), "pasted text") && len(sh.pendingImages) == 0
	})
}
