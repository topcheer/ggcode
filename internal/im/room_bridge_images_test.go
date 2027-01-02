package im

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
	"sync"
	"testing"
	"time"

	imagepkg "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/peers"
)

// Images over IM = Room (room_bridge_images.go): the human's IM message with
// media becomes a Room post carrying the images like the composer's paste.

// The IM line's marker is the Room's (peers.ImageMarker), so a digest and the
// Room view count the same way.
func TestRoomImageMarkerIsTheRooms(t *testing.T) {
	if roomImageMarker != peers.ImageMarker {
		t.Fatalf("im marker %q != peers marker %q", roomImageMarker, peers.ImageMarker)
	}
}

// imPNG is a 2x2 PNG.
func imPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encodeB64(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// SubmitImages makes the fleet test runner a peers.ImageRunner: the turn's
// image paths are recorded per wake (imageTurns).
func (r *roomTestRunner) SubmitImages(text string, images []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.texts = append(r.texts, text)
	r.images = append(r.images, append([]string(nil), images...))
	return nil
}

func (r *roomTestRunner) imageTurns() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]string, len(r.images))
	for i, imgs := range r.images {
		out[i] = append([]string(nil), imgs...)
	}
	return out
}

// imSaidImages is one HumanSayImages the bridge received.
type imSaidImages struct {
	text   string
	images []string
}

// fakeImageBridge is fakeRoomBridge plus im.RoomImageBridge: the host side
// that carries images (records what it is asked).
type fakeImageBridge struct {
	*fakeRoomBridge
	dir           string
	mu            sync.Mutex
	saidImages    []imSaidImages
	repliedImages []string // "text|images|token"
}

func (b *fakeImageBridge) AttachmentsDir() string { return b.dir }
func (b *fakeImageBridge) HumanSayImages(text string, images []string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.saidImages = append(b.saidImages, imSaidImages{text, append([]string(nil), images...)})
	return int64(len(b.saidImages)), nil
}
func (b *fakeImageBridge) HumanReplyImages(text string, images []string, replyTo int64) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.repliedImages = append(b.repliedImages, text+"|"+strings.Join(images, ",")+"|"+itoa(replyTo))
	return int64(len(b.repliedImages)), nil
}
func (b *fakeImageBridge) saidSoFar() []imSaidImages {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]imSaidImages(nil), b.saidImages...)
}

func newImageRelay(t *testing.T) (*RoomRelay, *fakeImageBridge, *roomRecorderSink) {
	t.Helper()
	bridge := &fakeImageBridge{fakeRoomBridge: &fakeRoomBridge{}, dir: filepath.Join(t.TempDir(), "room", "attachments")}
	sink := &roomRecorderSink{}
	return NewRoomRelay(bridge, sink, ToolLangEn), bridge, sink
}

// A human's IM message with media (the cached file Telegram / QQ hand over,
// the data Discord / Feishu / Slack hand over, and a document) attaches the
// images under the Room's attachments dir: the post carries their paths, the
// chat is told what attached and what did not, the other adapters see the
// markers, and the attached images' temp-file hints leave the post text.
func TestRoomRelayAttachesInboundImagesToThePost(t *testing.T) {
	r, bridge, sink := newImageRelay(t)
	png := imPNG(t)
	cached := filepath.Join(t.TempDir(), "ggcode-tg-123.jpg")
	if err := os.WriteFile(cached, png, 0o600); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(t.TempDir(), "spec.pdf")
	if err := os.WriteFile(doc, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	msg := InboundMessage{
		Envelope: Envelope{Adapter: "dummy", Platform: PlatformDummy},
		Text:     "@dev look at this",
		Attachments: []Attachment{
			{Kind: AttachmentImage, Name: "../../photo.jpg", MIME: "image/jpeg", Path: cached},
			{Kind: AttachmentImage, Name: "chart", MIME: "image/png", DataBase64: encodeB64(png)},
			{Kind: AttachmentFile, Name: "spec.pdf", MIME: "application/pdf", Path: doc},
		},
	}
	if !r.HandleInbound(context.Background(), msg) {
		t.Fatal("HandleInbound must take a message with media")
	}
	said := bridge.saidSoFar()
	if len(said) != 1 {
		t.Fatalf("HumanSayImages calls = %+v, want one", said)
	}
	got := said[0]
	if !strings.HasPrefix(got.text, "@dev look at this") || len(got.images) != 2 {
		t.Fatalf("post = %+v, want the text and two image paths", got)
	}
	for i, p := range got.images {
		if filepath.Dir(p) != bridge.dir {
			t.Errorf("image %d saved to %s, want under %s", i, p, bridge.dir)
		}
		if data, err := os.ReadFile(p); err != nil || !bytes.Equal(data, png) {
			t.Errorf("image %d at %s: %v", i, p, err)
		}
	}
	// The bytes say PNG though the adapter said JPEG: the saved name follows the
	// bytes, and the parent directories are gone.
	if base := filepath.Base(got.images[0]); !strings.HasSuffix(base, "-photo.png") || strings.Contains(base, "..") {
		t.Errorf("the adapter's name is sanitized into the attachments dir: %q", base)
	}
	// The attached images' hint lines ("[Attached photo.jpg path: /tmp/…]",
	// "[Attached image from remote IM]") leave the text; the document's path
	// hint stays so the model can read it.
	if strings.Contains(got.text, "photo.jpg path") || strings.Contains(got.text, "remote IM") {
		t.Errorf("attached images must not leave hint lines: %q", got.text)
	}
	if !strings.Contains(got.text, "[Attached spec.pdf path: "+doc+"]") {
		t.Errorf("the document's path hint stays in the post: %q", got.text)
	}
	// The chat is told: what attached, and that the document did not.
	_, _, echoes := sink.snapshot()
	if len(echoes) != 1 || !strings.HasPrefix(echoes[0], "@dev look at this") || !strings.HasSuffix(echoes[0], "] [image] [image]|dummy") {
		t.Fatalf("echo = %v, want the markers for the other adapters", echoes)
	}
	texts, _, _ := sink.snapshot()
	if len(texts) != 2 || !strings.HasPrefix(texts[0], "📎 2 image(s) attached") || !strings.Contains(texts[1], "spec.pdf is not an image") {
		t.Fatalf("notices = %v, want the attached count and the non-image line", texts)
	}
	// A plain bridge (no image support) is never asked for images here.
	if len(bridge.fakeRoomBridge.said) != 0 {
		t.Fatalf("HumanSay must not be used when images attached: %v", bridge.fakeRoomBridge.said)
	}
}

// Limits: five images keep four and the chat is told; an 11 MB image is
// refused with the limit named; an image the adapter only named by URL is
// not fetched (text-only, its hint line stays) and the chat is told.
func TestRoomRelayImageLimits(t *testing.T) {
	r, bridge, sink := newImageRelay(t)
	png := imPNG(t)
	var atts []Attachment
	for i := 0; i < 5; i++ {
		atts = append(atts, Attachment{Kind: AttachmentImage, Name: "shot.png", MIME: "image/png", DataBase64: encodeB64(png)})
	}
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "five", Attachments: atts})
	said := bridge.saidSoFar()
	if len(said) != 1 || len(said[0].images) != 4 {
		t.Fatalf("5 images -> %+v, want four kept", said)
	}
	texts, _, _ := sink.snapshot()
	if len(texts) != 2 || !strings.HasPrefix(texts[0], "📎 4 image(s) attached") || !strings.Contains(texts[1], "1 image(s) not attached: a message carries at most 4") {
		t.Fatalf("notices = %v, want the attached count and the cap", texts)
	}

	sink = &roomRecorderSink{}
	r.sink = sink
	big := append(append([]byte(nil), png...), make([]byte, 11<<20)...)
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "big",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "huge.png", MIME: "image/png", DataBase64: encodeB64(big)}}})
	if said := bridge.saidSoFar(); len(said) != 1 {
		t.Fatalf("an 11 MB image must not reach the bridge: %+v", said)
	}
	texts, _, _ = sink.snapshot()
	if len(texts) != 1 || !strings.Contains(texts[0], "huge.png was not attached: larger than 10 MB") {
		t.Fatalf("notices = %v, want the size limit named", texts)
	}
	if got := bridge.fakeRoomBridge.said; len(got) != 1 || !strings.HasPrefix(got[0], "big") || !strings.Contains(got[0], "[Attached image from remote IM]") {
		t.Fatalf("the post still goes out as text with the hint: %v", got)
	}

	// URL only: nothing to fetch here.
	sink = &roomRecorderSink{}
	r.sink = sink
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "link",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "far.png", MIME: "image/png", URL: "https://example.test/far.png"}}})
	if said := bridge.saidSoFar(); len(said) != 1 {
		t.Fatalf("a URL-only image must not attach: %+v", said)
	}
	texts, _, _ = sink.snapshot()
	if len(texts) != 1 || !strings.Contains(texts[0], "far.png was not attached: the adapter did not fetch the image") {
		t.Fatalf("notices = %v, want the unfetched line", texts)
	}
	if got := bridge.fakeRoomBridge.said; len(got) != 2 || !strings.Contains(got[1], "[Attached far.png url: https://example.test/far.png]") {
		t.Fatalf("the URL hint stays in the text: %v", got)
	}
}

// A host without the image bridge keeps IM text-only: the hint lines, no
// files, no notices.
func TestRoomRelayWithoutImageBridgeStaysTextOnly(t *testing.T) {
	bridge := &fakeRoomBridge{}
	sink := &roomRecorderSink{}
	r := NewRoomRelay(bridge, sink, ToolLangEn)
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "look",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "a.png", MIME: "image/png", DataBase64: encodeB64(imPNG(t))}}})
	said, _, _ := bridge.record()
	if len(said) != 1 || !strings.Contains(said[0], "[Attached image from remote IM]") {
		t.Fatalf("text-only host posts the legacy text: %v", said)
	}
	if texts, _, _ := sink.snapshot(); len(texts) != 0 {
		t.Fatalf("no notices without image support: %v", texts)
	}
}

// A reply carrying the reply token with images goes through HumanReplyImages,
// threaded under the question, with the asker mentioned.
func TestRoomRelayReplyWithImages(t *testing.T) {
	r, bridge, sink := newImageRelay(t)
	png := imPNG(t)
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "sure [reply_to=57]",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "a.png", MIME: "image/png", DataBase64: encodeB64(png)}}})
	bridge.mu.Lock()
	replied := append([]string(nil), bridge.repliedImages...)
	bridge.mu.Unlock()
	if len(replied) != 1 || !strings.HasPrefix(replied[0], "sure|") || !strings.HasSuffix(replied[0], "|57") {
		t.Fatalf("HumanReplyImages = %v, want the text, the path and the token", replied)
	}
	_, _, echoes := sink.snapshot()
	if len(echoes) != 1 || echoes[0] != "sure [image]|dummy" {
		t.Fatalf("echo = %v, want the markers", echoes)
	}
}

// An agent's Room post with image attachments relays with a marker per
// attachment; an image-only post relays too (its line is the marker).
func TestRoomRelayPostShowsMarkers(t *testing.T) {
	r, _, sink := newImageRelay(t)
	r.Post(RoomPost{ID: 1, From: "dev", Role: "dev", Kind: "post", Text: "see", Images: 2})
	r.Post(RoomPost{ID: 2, From: "dev", Role: "dev", Kind: "post", Images: 1})
	r.Close()
	texts, _, _ := sink.snapshot()
	if len(texts) != 1 || !strings.Contains(texts[0], "dev_dev: see [image] [image]") || !strings.Contains(texts[0], "dev_dev: [image]") {
		t.Fatalf("digest = %q, want a marker per attachment", texts[0])
	}
	if line := formatRoomLine(RoomPost{From: "dev", Role: "dev", Kind: "post", Text: "", Images: 0}, false); line != "dev_dev: " {
		t.Fatalf("a text-less post without images renders as before: %q", line)
	}
}

// A message with an image is never taken as an approval answer: the decision
// word with a photo attached is the human's post (with the photo).
func TestRoomRelayImageWithDecisionWordIsAPost(t *testing.T) {
	r, bridge, _ := newImageRelay(t)
	r.mu.Lock()
	r.approvals = append(r.approvals, roomApproval{no: 1, agent: "dev", id: "ap1", toolName: "write_file", input: "{}"})
	r.lastApprovalPromptAt = time.Now()
	r.mu.Unlock()
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "y",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "a.png", MIME: "image/png", DataBase64: encodeB64(imPNG(t))}}})
	if said := bridge.saidSoFar(); len(said) != 1 || said[0].text != "y" || len(said[0].images) != 1 {
		t.Fatalf("the word with a photo is a post: %+v", said)
	}
	if _, resolved, _ := bridge.fakeRoomBridge.record(); len(resolved) != 0 {
		t.Fatalf("no approval may be resolved: %v", resolved)
	}
}

// Through the real fleet (the host's seam): a media message from a bound
// chat becomes the human's Room post with the saved paths, and the seat it
// addresses is woken with them.
func TestRoomRelayMediaWakesTheSeatWithTheImage(t *testing.T) {
	f, runners := newIMTestFleet(t)
	bridge := &fleetImageBridgeForTest{fleetRoomBridgeForTest: fleetRoomBridgeForTest{f}, dir: imagepkg.AttachmentsDir(f.RoomDir())}
	sink := &roomRecorderSink{}
	r := NewRoomRelay(bridge, sink, ToolLangEn)
	runtime := runners["dev"]

	png := imPNG(t)
	r.HandleInbound(context.Background(), InboundMessage{Envelope: Envelope{Adapter: "dummy"}, Text: "@dev what is this?",
		Attachments: []Attachment{{Kind: AttachmentImage, Name: "shot.png", MIME: "image/png", DataBase64: encodeB64(png)}}})

	posts := humanPosts(f)
	if len(posts) != 1 || posts[0].Text != "@dev what is this?" || len(posts[0].Images) != 1 {
		t.Fatalf("human posts = %+v, want the text and one image path", posts)
	}
	path := posts[0].Images[0]
	if filepath.Dir(path) != bridge.dir {
		t.Fatalf("attachment at %s, want under %s", path, bridge.dir)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, png) {
		t.Fatalf("attachment bytes: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(runtime.imageTurns()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("dev was not woken with the image")
		}
		time.Sleep(5 * time.Millisecond)
	}
	turns := runtime.imageTurns()
	if len(turns[0]) != 1 || turns[0][0] != path {
		t.Fatalf("dev's turn images = %v, want the saved path", turns)
	}
	if got := runtime.list(); !strings.Contains(got[len(got)-1], "@dev what is this? [image]") {
		t.Fatalf("dev's digest = %q, want the marker", got[len(got)-1])
	}
}

// fleetImageBridgeForTest is the fleet side of the image seam, the way
// cmd/ggcode's fleetIM adapts *peers.Fleet.
type fleetImageBridgeForTest struct {
	fleetRoomBridgeForTest
	dir string
}

func (b *fleetImageBridgeForTest) AttachmentsDir() string { return b.dir }
func (b *fleetImageBridgeForTest) HumanSayImages(text string, images []string) (int64, error) {
	m, err := b.f.HumanSayImages(text, images)
	return m.ID, err
}
func (b *fleetImageBridgeForTest) HumanReplyImages(text string, images []string, replyTo int64) (int64, error) {
	m, err := b.f.HumanReplyImages(text, images, replyTo)
	return m.ID, err
}

var _ RoomImageBridge = (*fleetImageBridgeForTest)(nil)
