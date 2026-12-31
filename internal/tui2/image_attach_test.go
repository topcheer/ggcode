package tui2

import (
	"context"
	"errors"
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
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/imageproto"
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
		// The model-bound copy is fitted: JPEG, long edge capped (image.FitForModel).
		if req.Content[1].ImageMIME != "image/jpeg" || req.Content[1].ImageData == "" {
			t.Fatalf("image block = %+v", req.Content[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("turn request not received")
	}
	if len(sh.pendingImages) != 0 {
		t.Fatalf("pending images = %d, want consumed", len(sh.pendingImages))
	}
}

// An @mention that fails to expand fails the turn before the model sees the
// images taken for it: they go back on the composer (preview row, placeholder
// count) so the human can retry, and the retry carries them (audit follow-up
// 6).
func TestExpandFailureRestoresPendingImages(t *testing.T) {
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
	sh := New(Options{App: app, SessionName: "image-expand", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending", func() bool { return len(sh.pendingImages) == 1 })

	orig := expandFileMentions
	expandFileMentions = func(string, string) (string, error) { return "", errors.New("mention boom") }
	t.Cleanup(func() { expandFileMentions = orig })
	// Submitted through Submit rather than typed: a typed "@" opens the
	// mention completer, which takes the Enter.
	uiEval(t, app, func() bool { sh.Submit("look at @missing.txt"); return true })
	waitForUI(t, app, "failed expand restores the image", func() bool {
		if sh.running || len(sh.pendingImages) != 1 || !sh.composerPreview.Visible ||
			!strings.Contains(sh.composer.Placeholder, "1 image(s) attached") {
			return false
		}
		for _, e := range sh.entries {
			if e.Kind == EntryError && strings.Contains(e.Text, "mention boom") {
				return true
			}
		}
		return false
	})
	select {
	case req := <-reqCh:
		t.Fatalf("the backend must not run when the expand fails: %+v", req.Content)
	case <-time.After(200 * time.Millisecond):
	}
	expandFileMentions = orig

	uiEval(t, app, func() bool { sh.Submit("describe @missing.txt"); return true })
	waitForUI(t, app, "retry consumes the restored image", func() bool { return !sh.running && len(sh.pendingImages) == 0 })
	select {
	case req := <-reqCh:
		if len(req.Content) != 2 || req.Content[1].Type != "image" {
			t.Fatalf("retry content = %+v, want text + the restored image", req.Content)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retry turn request not received")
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

func TestCtrlVMultilineStaysInComposer(t *testing.T) {
	sim := newSim(t, 100, 30)
	sim.SetClipboard([]byte("line one\nline two"))
	prompts := make(chan string, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		prompts <- prompt
		return nil
	}
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "clipboard-multiline", Backend: backend,
		ClipboardImageProvider: func() ([]ggimage.Image, error) {
			return nil, ggimage.ErrClipboardImageUnavailable
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	waitForUI(t, app, "multiline paste kept in composer", func() bool {
		return sh.composer.Value() == "line one\nline two"
	})
	select {
	case prompt := <-prompts:
		t.Fatalf("paste submitted a prompt %q", prompt)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestPendingImageCardStyleAndDeletion(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "pending-style", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending", func() bool { return len(sh.pendingImages) == 1 })
	waitText(t, app, sim, "PENDING")
	waitText(t, app, sim, "remove (Del)")

	header := uiEval(t, app, func() string {
		if sh.composerPreviewText == nil {
			return ""
		}
		return sh.composerPreviewText.Value
	})
	if !strings.Contains(header, "PENDING") || strings.Contains(header, "IMAGE ") {
		t.Fatalf("pending header = %q, want distinct PENDING style", header)
	}
	width := uiEval(t, app, func() core.Dimension {
		if sh.composerPreviewImage == nil {
			return core.Dimension{}
		}
		return sh.composerPreviewImage.Style.Width
	})
	if width.Unit != core.UnitPoints || width.Value > imageThumbMaxCols {
		t.Fatalf("pending thumbnail width = %+v, want compact fixed cols <= %d", width, imageThumbMaxCols)
	}

	// Backspace on an empty composer removes the pending attachment.
	sim.InjectKey(tcell.KeyBackspace, 0, 0)
	waitForUI(t, app, "pending image removed by backspace", func() bool {
		return len(sh.pendingImages) == 0 && !sh.composerPreview.Visible
	})
	waitNoText(t, app, sim, "PENDING")

	// The visible remove button also deletes the pending thumbnail.
	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending again", func() bool { return len(sh.pendingImages) == 1 })
	waitText(t, app, sim, "remove (Del)")
	clickText(t, sim, app, "remove (Del)")
	waitForUI(t, app, "pending image removed by click", func() bool {
		return len(sh.pendingImages) == 0 && !sh.composerPreview.Visible
	})
}

func TestImageThumbnailIsSmallAndLeftAligned(t *testing.T) {
	path := writeTestPNG(t)
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "Here\n\n![dot](" + path + ")"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "thumb-small", Backend: backend,
		ImageProtocol: imageproto.HalfBlock,
	})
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

	cols, rows := imageThumbCellSize(ImageRef{Path: path, Label: "dot.png"}, imageThumbRows)
	if cols > imageThumbMaxCols || rows > imageThumbRows {
		t.Fatalf("thumb cells = %dx%d, want <= %dx%d", cols, rows, imageThumbMaxCols, imageThumbRows)
	}
	text := uiText(t, app, sim)
	labelCol := -1
	thumbMin, thumbMax := -1, -1
	for _, line := range strings.Split(text, "\n") {
		runes := []rune(line)
		if labelCol < 0 && strings.Contains(line, "IMAGE \u00b7") {
			for i, r := range runes {
				if r == 'I' {
					labelCol = i
					break
				}
			}
		}
		if !strings.ContainsRune(line, '\u2580') {
			continue
		}
		for i, r := range runes {
			if r == '\u2580' {
				if thumbMin < 0 {
					thumbMin = i
				}
				thumbMax = i
			}
		}
	}
	if labelCol < 0 || thumbMin < 0 {
		t.Fatalf("thumbnail not found on screen:\n%s", text)
	}
	if thumbMin > labelCol+1 {
		t.Fatalf("thumbnail starts at col %d, label at %d; want left-aligned", thumbMin, labelCol)
	}
	if span := thumbMax - thumbMin + 1; span > imageThumbMaxCols {
		t.Fatalf("thumbnail spans %d cols, want <= %d (not full-row centered)", span, imageThumbMaxCols)
	}
}
