package tui2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Pasting an image in the Room (room_view_images.go): Ctrl+V attaches the
// clipboard's image to the next post under the Room's attachments dir, the
// strip names it, Enter hands it to OnSayImages, and a row with images shows
// one [image] marker per attachment.

// roomSaidImages is one submit OnSayImages received.
type roomSaidImages struct {
	text   string
	images []string
}

type roomImageRecorder struct {
	mu   sync.Mutex
	said []roomSaidImages
}

func (r *roomImageRecorder) record(text string, images []string) {
	r.mu.Lock()
	r.said = append(r.said, roomSaidImages{text, append([]string(nil), images...)})
	r.mu.Unlock()
}

func (r *roomImageRecorder) soFar() []roomSaidImages {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]roomSaidImages(nil), r.said...)
}

// newRoomViewWithImages is newRoomView (English keys, 120x30) with a Room
// attachments dir and a clipboard image provider; it returns the room dir
// the view saves into.
func newRoomViewWithImages(t *testing.T, clipboard func() ([]ggimage.Image, error)) (*RoomView, *opentui.App, tcell.SimulationScreen, *roomImageRecorder, string) {
	t.Helper()
	rec := &roomImageRecorder{}
	dir := t.TempDir()
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:             app,
		Tr:              func(s string) string { return s },
		OnSay:           func(string) {},
		OnSayImages:     func(text string, images []string) { rec.record(text, images) },
		AttachmentsDir:  func() string { return ggimage.AttachmentsDir(dir) },
		ClipboardImages: clipboard,
	})
	v.Update(roomTestSnapshot())
	NewScreens(app).Show(v.Frame())
	roomRunAtSizeWH(t, app, sim, v.Frame(), roomTestW, roomTestH)
	return v, app, sim, rec, dir
}

// roomPNGBytes is a 2x2 PNG.
func roomPNGBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(writeTestPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRoomCtrlVAttachesClipboardImageToTheNextPost(t *testing.T) {
	data := roomPNGBytes(t)
	v, app, sim, rec, dir := newRoomViewWithImages(t, func() ([]ggimage.Image, error) {
		return []ggimage.Image{{Data: data, MIME: "image/png", Width: 2, Height: 2}}, nil
	})
	waitText(t, app, sim, "AGENTS")

	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	waitForUI(t, app, "image attached to the pending post", func() bool { return len(v.pendingImages) == 1 })
	path := v.pendingImages[0]
	if filepath.Dir(path) != filepath.Join(dir, "attachments") {
		t.Fatalf("attachment saved to %s, want under %s", path, filepath.Join(dir, "attachments"))
	}
	if saved, err := os.ReadFile(path); err != nil || string(saved) != string(data) {
		t.Fatalf("attachment bytes differ: %v", err)
	}
	// The strip names the pending image; the placeholder counts it.
	roomWaitText(t, app, sim, "1 image(s) attached · Enter sends · Backspace removes")
	if got := v.composer.Placeholder; !strings.Contains(got, "1 image(s) attached") {
		t.Fatalf("placeholder = %q, want the pending count", got)
	}

	sim.InjectKeyBytes([]byte("@alpha look"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "post submitted with its image", func() bool { return len(rec.soFar()) == 1 })
	got := rec.soFar()[0]
	if got.text != "@alpha look" || len(got.images) != 1 || got.images[0] != path {
		t.Fatalf("OnSayImages = %+v, want the text and the attachment path", got)
	}
	if len(v.pendingImages) != 0 {
		t.Fatalf("pending images = %v, want cleared by the submit", v.pendingImages)
	}
}

func TestRoomRowShowsImageMarkerPerAttachment(t *testing.T) {
	tests := []struct {
		row  RoomRow
		want string
	}{
		{RoomRow{Text: "look", Images: 2}, "look [image] [image]"},
		{RoomRow{Text: "", Images: 1}, "[image]"},
		{RoomRow{Text: "answer", Images: 1, InReplyTo: 4}, "↳ answer [image]"},
		{RoomRow{Text: "plain"}, "plain"},
	}
	for _, tc := range tests {
		if got := messageText(tc.row); got != tc.want {
			t.Errorf("messageText(%+v) = %q, want %q", tc.row, got, tc.want)
		}
	}
	// On screen: a post with two attachments renders two markers; the human's
	// own row (plain text) and a seat's row (markdown) alike.
	v, app, sim, _, _ := newRoomViewWithImages(t, func() ([]ggimage.Image, error) {
		return nil, ggimage.ErrClipboardImageUnavailable
	})
	snap := RoomSnapshot{
		Messages: []RoomRow{
			{From: "human", Text: "two shots", At: time.Now(), Kind: peers.KindPost, Images: 2},
			{From: "alpha", Text: "see this", At: time.Now(), Kind: peers.KindPost, Images: 1},
		},
		Agents: roomTestSnapshot().Agents,
	}
	uiEval(t, app, func() bool { v.Update(snap); return true })
	text := roomWaitText(t, app, sim, "twoshots[image][image]")
	if !strings.Contains(strings.ReplaceAll(text, " ", ""), "seethis[image]") {
		t.Fatalf("the seat's markdown row shows its marker; screen:\n%s", uiText(t, app, sim))
	}
}

func TestRoomPasteLimitsFourImagesAndTenMegabytes(t *testing.T) {
	data := roomPNGBytes(t)
	var clip []ggimage.Image
	v, app, sim, _, _ := newRoomViewWithImages(t, func() ([]ggimage.Image, error) { return clip, nil })
	waitText(t, app, sim, "AGENTS")

	// An 11 MB image is refused before it is written: nothing attaches, the
	// strip names the limit.
	big := append(append([]byte(nil), data...), make([]byte, 11<<20)...)
	clip = []ggimage.Image{{Data: big, MIME: "image/png"}}
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	roomWaitText(t, app, sim, "Image not attached: larger than 10 MB")
	if len(v.pendingImages) != 0 {
		t.Fatalf("pending = %d, want none", len(v.pendingImages))
	}

	// Five images: four attach, the strip says the fifth did not.
	clip = nil
	for i := 0; i < 5; i++ {
		clip = append(clip, ggimage.Image{Data: data, MIME: "image/png", Width: 2, Height: 2})
	}
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	waitForUI(t, app, "four images attached", func() bool { return len(v.pendingImages) == 4 })
	roomWaitText(t, app, sim, "At most 4 images per message · 1 not attached")

	// Backspace on the empty composer drops the newest pending image.
	sim.InjectKey(tcell.KeyBackspace, 0, 0)
	waitForUI(t, app, "newest image removed", func() bool {
		return len(v.pendingImages) == 3 && strings.HasPrefix(v.stripNotice, "Removed ")
	})

	// A non-image is refused with its own notice.
	clip = []ggimage.Image{{Data: []byte("plain text, not an image"), MIME: "image/png"}}
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	roomWaitText(t, app, sim, "Image not attached: not an image file")
	if len(v.pendingImages) != 3 {
		t.Fatalf("pending = %d, want 3", len(v.pendingImages))
	}
}

// Without a Room to keep images in (no AttachmentsDir) Ctrl+V attaches
// nothing and the key goes on to the text paste, as before.
func TestRoomPasteWithoutAttachmentsDirFallsThrough(t *testing.T) {
	data := roomPNGBytes(t)
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:             app,
		OnSay:           func(string) {},
		ClipboardImages: func() ([]ggimage.Image, error) { return []ggimage.Image{{Data: data, MIME: "image/png"}}, nil },
	})
	v.Update(roomTestSnapshot())
	NewScreens(app).Show(v.Frame())
	roomRunAtSize(t, app, sim, v.Frame())
	sim.InjectKey(tcell.KeyRune, 'v', tcell.ModCtrl)
	waitForUI(t, app, "key handled", func() bool { return true })
	uiEval(t, app, func() bool {
		if len(v.pendingImages) != 0 {
			t.Errorf("pending = %v, want none without an attachments dir", v.pendingImages)
		}
		return true
	})
}

type pasteTurn struct {
	prompt string
	req    TurnRequest
}

// A seat woken with a Room post's images (peerSeat.SubmitImages ->
// Shell.SubmitExternalImages) gets the same turn a pasted image produces:
// a text block with the "[Attached image path(s)]" hint and an image block;
// a path that cannot be read is rejected with a notice and never blocks the
// turn (the text keeps its markers).
func TestSubmitExternalImagesSendsThePasteTurn(t *testing.T) {
	path := writeTestPNG(t)
	reqCh := make(chan pasteTurn, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		reqCh <- pasteTurn{prompt, req}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "room-images", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	if reason := sh.SubmitExternalImages("", "look [image]", []string{path}); reason != "" {
		t.Fatalf("SubmitExternalImages = %q, want submitted", reason)
	}
	select {
	case got := <-reqCh:
		req := got.req
		if len(req.Content) != 2 || req.Content[0].Type != "text" || req.Content[1].Type != "image" {
			t.Fatalf("content = %+v, want text + image", req.Content)
		}
		if !strings.Contains(req.Content[0].Text, "look [image]") || !strings.Contains(req.Content[0].Text, "[Attached image path(s): "+path+"]") {
			t.Fatalf("text block = %q, want the markers and the path hint", req.Content[0].Text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("turn request not received")
	}

	// An unreadable path: the turn still starts (text-only, like any turn
	// without images), with a notice in the panel.
	missing := filepath.Join(t.TempDir(), "gone.png")
	if reason := sh.SubmitExternalImages("", "second [image]", []string{missing}); reason != "" {
		t.Fatalf("SubmitExternalImages(missing) = %q, want submitted", reason)
	}
	select {
	case got := <-reqCh:
		if len(got.req.Content) != 0 || !strings.Contains(got.prompt, "second [image]") {
			t.Fatalf("turn = %q / %+v, want the marker text as a text-only turn", got.prompt, got.req.Content)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("turn request not received")
	}
	if got := strings.Join(entriesText(sh), "\n"); !strings.Contains(got, "Room image rejected: gone.png") {
		t.Fatalf("entries = %q, want the rejection notice", got)
	}
}

// The composer's key hook: Ctrl+V is the image key only with Ctrl (Shift or
// Alt with it is not), and the view without a composer ignores it.
func TestRoomImageKeyChord(t *testing.T) {
	v := &RoomView{}
	if v.imageKey(&core.KeyEvent{Key: core.KeyRune, Rune: 'v', Mods: core.ModCtrl}) {
		t.Fatal("a view without a composer must not claim the key")
	}
}
