package peers

import (
	"bytes"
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
)

// SubmitImages makes the fake runner a peers.ImageRunner: a wake with images
// records the turn's text and its paths (what the seat would read as image
// input); a text-only wake still goes through Submit.
func (r *fakeRunner) SubmitImages(text string, images []string) error {
	r.mu.Lock()
	r.submitted = append(r.submitted, text)
	r.images = append(r.images, append([]string(nil), images...))
	r.busy = true
	r.mu.Unlock()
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

// tinyPNG returns a 2x2 PNG.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// saveImages stores n PNGs as the Room's attachments and returns their paths.
func saveImages(t *testing.T, f *Fleet, n int) []string {
	t.Helper()
	data := tinyPNG(t)
	paths := make([]string, 0, n)
	for i := 0; i < n; i++ {
		path, err := imagepkg.SaveAttachment(imagepkg.AttachmentsDir(f.RoomDir()), "shot.png", data)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

func noticeTexts(f *Fleet) []string {
	var out []string
	for _, m := range f.Room().Messages() {
		if m.Kind == KindNotice && strings.Contains(m.Text, "not attached") {
			out = append(out, m.Text)
		}
	}
	return out
}

// A Room post with images wakes the seats it addresses with the image paths
// (the runner's image turn); a member it does not wake reads markers only;
// the digest every seat reads shows one marker per attachment.
func TestRoomPostWithImagesWakesAddressedSeatWithPaths(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "glm-5.3")
	rv, _ := f.Build(AgentSpec{Name: "reviewer"})
	f.Spawn(AgentSpec{Name: "reviewer", Role: "reviewer", Workspace: "/wt/rv", SpawnedBy: "dev"}, rv, "glm-5.3")
	wd, _ := f.Build(AgentSpec{Name: "watcher"})
	f.Spawn(AgentSpec{Name: "watcher", Role: "watcher", Workspace: "/wt/w", SpawnedBy: "dev"}, wd, "glm-5.3")
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	// dev (home) is not mentioned; watcher subscribes all.
	f.room.SetSubscription("watcher", SubAll)
	images := saveImages(t, f, 2)

	m, err := f.HumanSayImages("@reviewer look at these", images)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Images) != 2 || m.Images[0] != images[0] || m.Images[1] != images[1] {
		t.Fatalf("the post must carry the image paths, got %v", m.Images)
	}
	got := waitSubmitted(t, runners["reviewer"], 1)
	if !strings.Contains(got[0], "> human: @reviewer look at these [image] [image]") {
		t.Fatalf("the digest shows a marker per attachment, got %q", got[0])
	}
	turns := runners["reviewer"].imageTurns()
	if len(turns) != 1 || len(turns[0]) != 2 || turns[0][0] != images[0] || turns[0][1] != images[1] {
		t.Fatalf("the addressed seat must be woken with the image paths, got %v", turns)
	}
	// The all-subscriber is woken by the same post and gets the images too.
	if got := waitSubmitted(t, runners["watcher"], 1); !strings.Contains(got[0], "[image] [image]") {
		t.Fatalf("the digest for watcher = %q", got[0])
	}
	if turns := runners["watcher"].imageTurns(); len(turns) != 1 || len(turns[0]) != 2 {
		t.Fatalf("a seat the post wakes through its subscription gets the images, got %v", turns)
	}
	// dev was neither mentioned nor subscribed: not woken, markers only when
	// it reads the Room.
	if len(runners["dev"].texts()) != 0 || len(runners["dev"].imageTurns()) != 0 {
		t.Fatal("a member the post does not address must not be woken")
	}
	digest := FormatDigest("dev", f.Room().Messages())
	if !strings.Contains(digest, "> human: @reviewer look at these [image] [image]") {
		t.Fatalf("room_history / the digest shows markers for a non-addressed member, got %q", digest)
	}
	if len(noticeTexts(f)) != 0 {
		t.Fatalf("a valid post earns no notice, got %v", noticeTexts(f))
	}
}

// A single-agent fleet delivers the human's message verbatim (plain) - with
// the images of the post, and the markers in the text.
func TestPlainHumanMessageCarriesImages(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "glm-5.3")
	images := saveImages(t, f, 1)
	if _, err := f.HumanSayImages("what is this?", images); err != nil {
		t.Fatal(err)
	}
	got := waitSubmitted(t, runners["dev"], 1)
	if got[0] != "what is this? [image]" {
		t.Fatalf("plain delivery = %q, want the text with its marker", got[0])
	}
	if turns := runners["dev"].imageTurns(); len(turns) != 1 || len(turns[0]) != 1 || turns[0][0] != images[0] {
		t.Fatalf("the home seat must get the image path, got %v", turns)
	}
}

// An image-only post (the IM photo with no caption) is a post with an empty
// text: the digest line is the marker.
func TestImageOnlyPostWakesWithMarkers(t *testing.T) {
	f, runners, _ := newTestFleet(t, 6)
	home, _ := f.Build(AgentSpec{Name: "dev"})
	f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, home, "glm-5.3")
	images := saveImages(t, f, 1)
	m, err := f.HumanSayImages("", images)
	if err != nil {
		t.Fatal(err)
	}
	if m.Text != "" || m.MarkerText() != ImageMarker {
		t.Fatalf("image-only post: text %q, marker %q", m.Text, m.MarkerText())
	}
	got := waitSubmitted(t, runners["dev"], 1)
	if got[0] != ImageMarker {
		t.Fatalf("plain delivery of an image-only post = %q", got[0])
	}
	if _, err := f.HumanSayImages("", nil); err == nil {
		t.Fatal("a post with neither text nor an image is refused")
	}
}

// Images persist with the message in room.jsonl (replayed after a restart)
// and ride the room_post event as a count.
func TestImagesPersistInRoomLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "room.jsonl")
	data := tinyPNG(t)
	img1, err := imagepkg.SaveAttachment(imagepkg.AttachmentsDir(dir), "a.png", data)
	if err != nil {
		t.Fatal(err)
	}
	img2, err := imagepkg.SaveAttachment(imagepkg.AttachmentsDir(dir), "b.png", data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := OpenRoomAt(path)
	if err != nil {
		t.Fatal(err)
	}
	var gotID int64
	r.OnPost = func(m Message) { gotID = m.ID }
	m, err := r.PostImages(Human, "two shots", []string{img1, img2})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != 1 || gotID != 1 {
		t.Fatalf("PostImages goes through Append (OnPost sees id 1), got %d / %d", m.ID, gotID)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"images":[`) || strings.Contains(string(raw), `"images":null`) {
		t.Fatalf("room.jsonl must carry the images field with its paths: %s", raw)
	}
	again, err := OpenRoomAt(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	msgs := again.Messages()
	if len(msgs) != 1 || len(msgs[0].Images) != 2 || msgs[0].Images[0] != img1 || msgs[0].Images[1] != img2 || msgs[0].Text != "two shots" {
		t.Fatalf("replayed message = %+v, want text and both image paths", msgs)
	}
	if d := roomPostData(msgs[0]); d.Images != 2 {
		t.Fatalf("room_post event carries the count, got %d", d.Images)
	}
	// A text-only message round-trips with no images, as before.
	txt, err := again.Post(Human, "plain", KindPost)
	if err != nil || txt.Images != nil {
		t.Fatalf("plain post: %+v %v", txt, err)
	}
}

// Limits: more images than a message carries keeps the first four and posts
// a notice; a reference that is not a readable attachment under the Room's
// directory is dropped with its own notice and never blocks the post.
func TestHumanSayImagesLimitsAndUnsafePaths(t *testing.T) {
	f, _, _ := newTestFleet(t, 6)
	images := saveImages(t, f, 5)
	m, err := f.HumanSayImages("five", images)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Images) != 4 {
		t.Fatalf("5 images -> %d kept, want 4", len(m.Images))
	}
	for i := 0; i < 4; i++ {
		if m.Images[i] != images[i] {
			t.Fatalf("the first four are kept in order, got %v", m.Images)
		}
	}
	notices := noticeTexts(f)
	if len(notices) != 1 || !strings.Contains(notices[0], "1 image(s) were not attached: a message carries at most 4") {
		t.Fatalf("the cap notice = %v", notices)
	}

	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, tinyPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err = f.HumanSayImages("unsafe", []string{"../../etc/passwd", outside, "", images[0]})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Images) != 1 || m.Images[0] != images[0] {
		t.Fatalf("only the readable attachment is kept, got %v", m.Images)
	}
	notices = noticeTexts(f)
	if len(notices) != 2 || !strings.Contains(notices[1], "2 image(s) were not attached: the file could not be read") {
		t.Fatalf("the invalid-reference notice = %v", notices)
	}
}

// ImagesFor: the trigger's images first, then those of unread messages that
// address the member, never those of other unread messages; deduplicated and
// capped at four.
func TestImagesFor(t *testing.T) {
	trigger := Message{ID: 3, From: Human, Text: "now", Images: []string{"c.png"}}
	unread := []Message{
		{ID: 1, From: Human, Text: "@dev earlier", Mentions: []string{"dev"}, Images: []string{"a.png"}},
		{ID: 2, From: Human, Text: "for someone else", Mentions: []string{"other"}, Images: []string{"b.png"}},
		Message{ID: 3, From: Human, Text: "now", Images: []string{"c.png"}},
		{ID: 4, From: Human, Text: "@dev later", Mentions: []string{"dev"}, Images: []string{"a.png", "d.png", "e.png"}},
	}
	got := ImagesFor("dev", trigger, unread, nil)
	want := []string{"c.png", "a.png", "d.png", "e.png"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ImagesFor = %v, want %v", got, want)
	}
	if got := ImagesFor("other", Message{ID: 2, Images: []string{"b.png"}}, unread, nil); strings.Join(got, ",") != "b.png" {
		t.Fatalf("ImagesFor(other) = %v, want b.png only", got)
	}
	// A member no unread message addresses gets nothing, even when the trigger
	// is one of the unread (text-only) rows.
	if got := ImagesFor("nobody", Message{ID: 3}, unread, nil); len(got) != 0 {
		t.Fatalf("no images for a member nothing addresses: %v", got)
	}
	// A text-only trigger still carries the images of unread messages that
	// address the member (they are its unread mentions).
	if got := ImagesFor("dev", Message{ID: 3}, unread, nil); strings.Join(got, ",") != "a.png,d.png,e.png" {
		t.Fatalf("ImagesFor(dev, text-only trigger) = %v", got)
	}
}

// A runner that is not an ImageRunner is woken with the text only: the
// markers are all it sees.
func TestRunnerWithoutImagesGetsMarkersOnly(t *testing.T) {
	plain := &submitOnlyRunner{}
	f, err := NewFleet(FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir(), Build: func(AgentSpec) (Runner, error) { return plain, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, plain, "glm-5.3"); err != nil {
		t.Fatal(err)
	}
	images := saveImages(t, f, 1)
	if _, err := f.HumanSayImages("@dev look", images); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(plain.texts()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the runner was not woken")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := plain.texts()[0]; !strings.Contains(got, "> human: @dev look [image]") {
		t.Fatalf("text-only runner got %q, want the markers", got)
	}
}

// submitOnlyRunner implements Runner without SubmitImages.
type submitOnlyRunner struct {
	mu     sync.Mutex
	got    []string
	closed bool
}

func (r *submitOnlyRunner) Submit(text string) error {
	r.mu.Lock()
	r.got = append(r.got, text)
	r.mu.Unlock()
	return nil
}
func (r *submitOnlyRunner) Busy() bool    { return false }
func (r *submitOnlyRunner) Cancel() error { return nil }
func (r *submitOnlyRunner) Close() error  { r.closed = true; return nil }
func (r *submitOnlyRunner) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

var _ ImageRunner = (*fakeRunner)(nil)
var _ Runner = (*submitOnlyRunner)(nil)
