package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/im"
	imagepkg "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The host seam for Room images (owner request 2027-01-02): the fleetUI gives
// the Room composer the Room's attachments dir and posts a submit with images
// through the fleet (HumanSayImages); the IM bridge (fleetIM) carries a
// chat's photos the same way; the Room view's rows count the attachments.

// SubmitImages makes the cmd test runner a peers.ImageRunner (imageTurns
// reads the paths back).
func (r *fakeRunner) SubmitImages(text string, images []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.texts = append(r.texts, text)
	r.images = append(r.images, append([]string(nil), images...))
	return nil
}

func (r *fakeRunner) imageTurns() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]string, len(r.images))
	for i, imgs := range r.images {
		out[i] = append([]string(nil), imgs...)
	}
	return out
}

// hostPNG is a 2x2 PNG.
func hostPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func hostHumanPosts(f *peers.Fleet) []peers.Message {
	var out []peers.Message
	for _, m := range f.Room().Messages() {
		if m.From == peers.Human {
			out = append(out, m)
		}
	}
	return out
}

// waitRoomImages polls cond (Room state, runner turns) for up to two seconds.
func waitRoomImages(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The IM bridge is an im.RoomImageBridge over the fleet: its attachments dir
// is the Room's, and a photo from the chat becomes the human's post with the
// saved path, waking the seat it names with the image.
func TestFleetIMCarriesImagesIntoTheRoom(t *testing.T) {
	f, runners := newIMTestFleet(t)
	mgr := im.NewManager()
	fim := newFleetIM(mgr, f, &peerHost{}, nil)
	var bridge im.RoomImageBridge = fim
	if got, want := bridge.AttachmentsDir(), imagepkg.AttachmentsDir(f.RoomDir()); got != want {
		t.Fatalf("AttachmentsDir = %q, want %q", got, want)
	}
	png := hostPNG(t)
	if !fim.relay.HandleInbound(context.Background(), im.InboundMessage{
		Envelope:    im.Envelope{Adapter: "dummy", Platform: im.PlatformDummy},
		Text:        "@reviewer what is this?",
		Attachments: []im.Attachment{{Kind: im.AttachmentImage, Name: "shot.png", MIME: "image/png", DataBase64: base64.StdEncoding.EncodeToString(png)}},
	}) {
		t.Fatal("the relay must take a message with a photo")
	}
	posts := hostHumanPosts(f)
	if len(posts) != 1 || posts[0].Text != "@reviewer what is this?" || len(posts[0].Images) != 1 {
		t.Fatalf("human posts = %+v, want the text and one image path", posts)
	}
	path := posts[0].Images[0]
	if filepath.Dir(path) != bridge.AttachmentsDir() {
		t.Fatalf("attachment at %s, want under %s", path, bridge.AttachmentsDir())
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, png) {
		t.Fatalf("attachment bytes: %v", err)
	}
	runner := runners["reviewer"]
	waitRoomImages(t, "reviewer woken with the image", func() bool { return len(runner.imageTurns()) > 0 })
	if turns := runner.imageTurns(); len(turns[0]) != 1 || turns[0][0] != path {
		t.Fatalf("reviewer's turn images = %v, want the saved path", turns)
	}
	// The relay's line for a post with images counts them.
	d := peers.RoomPostData{Text: "see", Images: 2}
	if imRoomPost(f, 9, d).Images != 2 {
		t.Fatal("imRoomPost carries the image count")
	}
}

// roomRowOf counts the message's attachments for the Room view's markers.
func TestRoomRowOfCountsImages(t *testing.T) {
	if got := roomRowOf(peers.Message{Text: "x", Images: []string{"a.png", "b.png"}}); got.Images != 2 {
		t.Fatalf("row images = %d, want 2", got.Images)
	}
	if got := roomRowOf(peers.Message{Text: "x"}); got.Images != 0 {
		t.Fatalf("row images = %d, want 0", got.Images)
	}
}

// The Room composer's submit with pasted images: a post goes through
// HumanSayImages and wakes the named seat with the path; a slash command
// never carries an image - it runs and the Room says so.
func TestFleetUIOnSayImagesPostsAndCommandsCarryNone(t *testing.T) {
	f, runners := newIMTestFleet(t)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {}, ActiveSessionID: "s-home"})
	host := &peerHost{fleet: f, app: app, homeShell: func() *tui2.Shell { return home }}
	ui := newFleetUI(app, f, host, zhTestConfig())
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()

	png := hostPNG(t)
	path, err := imagepkg.SaveAttachment(imagepkg.AttachmentsDir(f.RoomDir()), "shot.png", png)
	if err != nil {
		t.Fatal(err)
	}
	app.Post(func() { ui.onSayImages("@reviewer look", []string{path}) })
	waitRoomImages(t, "the post to land", func() bool { return len(hostHumanPosts(f)) > 0 })
	posts := hostHumanPosts(f)
	if posts[0].Text != "@reviewer look" || len(posts[0].Images) != 1 {
		t.Fatalf("post = %+v", posts[0])
	}
	if turns := runners["reviewer"].imageTurns(); len(turns) == 0 || turns[0][0] != path {
		t.Fatalf("reviewer's turn images = %v, want %s", turns, path)
	}

	before := len(f.Room().Messages())
	app.Post(func() { ui.onSayImages("/help", []string{path}) })
	waitRoomImages(t, "the command's notices", func() bool { return len(f.Room().Messages()) > before })
	var sawImagesNotice bool
	for _, m := range f.Room().Since(0) {
		// The notice goes through the home shell's language (ui.tr): English
		// or Chinese by what the test's shells speak.
		if m.Kind == peers.KindNotice && (strings.Contains(m.Text, "not attached to a command") || strings.Contains(m.Text, "命令")) {
			sawImagesNotice = true
		}
	}
	if !sawImagesNotice {
		t.Fatal("a slash command with pasted images must say they were not attached")
	}
	if posts := hostHumanPosts(f); len(posts) != 1 {
		t.Fatalf("the command must not post: %+v", posts)
	}
	// An image-only submit is a post with an empty text (its markers are
	// what every reader sees).
	app.Post(func() { ui.onSayImages("", []string{path}) })
	waitRoomImages(t, "the image-only post", func() bool { return len(hostHumanPosts(f)) >= 2 })
	if posts := hostHumanPosts(f); posts[1].Text != "" || len(posts[1].Images) != 1 {
		t.Fatalf("image-only post = %+v", posts[1])
	}
}

var _ peers.ImageRunner = (*fakeRunner)(nil)
