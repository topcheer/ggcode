package tui2

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// writeTestJPEG writes a tiny JPEG: the file a `sips -Z 1400 x.png --out
// x.jpg` step produces from a screenshot. Same picture as the PNG, different
// bytes.
func writeTestJPEG(t *testing.T, path string, c color.RGBA) string {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, c)
		}
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeTestPNGIn writes the test PNG into dir (writeTestPNGColor always uses
// a fresh TempDir, which would give the converted copy a different stem).
func writeTestPNGIn(t *testing.T, dir, name string, r, g, b uint8) string {
	t.Helper()
	src := writeTestPNGColor(t, name, r, g, b)
	dst := filepath.Join(dir, name)
	if err := os.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func imageRowCounts(entries []*Entry) (images, aliases int) {
	for _, e := range entries {
		switch e.Kind {
		case EntryImage:
			images++
		case EntryImageAlias:
			aliases++
		}
	}
	return images, aliases
}

// A capture step writes the screenshot and a converted copy of it in one
// tool call (shot.sh vm-5.png; sips -Z 1400 vm-5.png --out vm-5.jpg). The two
// files are the same picture with different bytes, so the content-hash dedup
// rendered the thumbnail twice; the copy must become a jump bar.
func TestSetMessagesSameStemInOneToolCallDedupes(t *testing.T) {
	dir := t.TempDir()
	png := writeTestPNGIn(t, dir, "vm-5.png", 0xff, 0, 0)
	jpg := writeTestJPEG(t, filepath.Join(dir, "vm-5.jpg"), color.RGBA{R: 0xff, A: 0xff})

	sim := newSim(t, 110, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-stem", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{
			{Role: "tool", ToolName: "run_command", ToolResult: "shot " + png + " | tail -1; sips -Z 1400 " + png + " --out " + jpg},
		})
		return true
	})
	entries := uiEval(t, app, func() []*Entry { return append([]*Entry(nil), sh.entries...) })
	wantKinds := []EntryKind{EntryTool, EntryImage, EntryImageAlias}
	if len(entries) != len(wantKinds) {
		kinds := make([]EntryKind, 0, len(entries))
		for _, e := range entries {
			kinds = append(kinds, e.Kind)
		}
		t.Fatalf("entry kinds = %v, want %v (the converted copy must not render twice)", kinds, wantKinds)
	}
	anchor, alias := entries[1], entries[2]
	if anchor.Image.Label != "vm-5.png" {
		t.Fatalf("anchor label = %q, want the original capture", anchor.Image.Label)
	}
	if alias.Image.Label != "vm-5.jpg" || alias.ImageAnchorID != anchor.ID || alias.ImageAnchorLabel != "vm-5.png" {
		t.Fatalf("alias = %q -> %q/%q, want vm-5.jpg -> %q/vm-5.png", alias.Image.Label, alias.ImageAnchorID, alias.ImageAnchorLabel, anchor.ID)
	}
	waitText(t, app, sim, "SAME IMAGE")
}

// The stem rule only folds files detected for the SAME parent entry. A later
// tool call that captures the same file name again produces a new picture
// (different bytes) that must render, not hide behind a jump bar to the old
// one. Data refs pin the content per call so the two captures differ even
// though they share the path.
func TestSameStemAcrossToolCallsIsNotAnAlias(t *testing.T) {
	sim := newSim(t, 110, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-stem-scope", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		dir := t.TempDir()
		pngPath := filepath.Join(dir, "vm-5.png")
		jpgPath := filepath.Join(dir, "vm-5.jpg")
		first := &Entry{ID: sh.newEntryID(), Kind: EntryTool, Done: true}
		second := &Entry{ID: sh.newEntryID(), Kind: EntryTool, Done: true}
		other := &Entry{ID: sh.newEntryID(), Kind: EntryTool, Done: true}
		sh.entries = append(sh.entries, first, second, other)

		red, redCopy := []byte("png-red-bytes"), []byte("jpeg-red-bytes")
		sh.attachDetectedImages(first, []ImageRef{
			{Path: pngPath, Label: "vm-5.png", Data: red, MIME: "image/png"},
			{Path: jpgPath, Label: "vm-5.jpg", Data: redCopy, MIME: "image/jpeg"},
		}, false)
		// Same path and stem, new capture (blue): a new picture.
		sh.attachDetectedImages(second, []ImageRef{
			{Path: pngPath, Label: "vm-5.png", Data: []byte("png-blue-bytes"), MIME: "image/png"},
		}, false)
		// Its converted copy in that same call folds into the blue anchor.
		sh.attachDetectedImages(second, []ImageRef{
			{Path: jpgPath, Label: "vm-5.jpg", Data: []byte("jpeg-blue-bytes"), MIME: "image/jpeg"},
		}, false)
		// A different stem with content seen before still aliases on content.
		sh.attachDetectedImages(other, []ImageRef{
			{Path: filepath.Join(dir, "elsewhere.png"), Label: "elsewhere.png", Data: red, MIME: "image/png"},
		}, false)
		return true
	})
	entries := uiEval(t, app, func() []*Entry { return append([]*Entry(nil), sh.entries...) })
	kinds := make([]EntryKind, 0, len(entries))
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
	}
	// first: IMAGE(red png), ALIAS(red jpg); second: IMAGE(blue png), ALIAS(blue jpg); other: ALIAS(red bytes).
	want := []EntryKind{EntryTool, EntryImage, EntryImageAlias, EntryTool, EntryImage, EntryImageAlias, EntryTool, EntryImageAlias}
	if len(kinds) != len(want) {
		t.Fatalf("entry kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("entry %d kind = %v, want %v (kinds %v)", i, kinds[i], want[i], kinds)
		}
	}
	blue := entries[4]
	if blue.ImageAnchorID != "" || blue.Image.Label != "vm-5.png" {
		t.Fatalf("re-capture must be a real image, got %+v", blue.Image)
	}
	blueAlias := entries[5]
	if blueAlias.ImageAnchorID != blue.ID {
		t.Fatalf("blue copy must point at the blue capture %q, got %q", blue.ID, blueAlias.ImageAnchorID)
	}
}

// Streaming path: the tool call's arguments mention the capture and the
// conversion; when the call finishes both files exist and are detected in
// one pass.
func TestStreamingSameStemInOneToolCallDedupes(t *testing.T) {
	dir := t.TempDir()
	png := writeTestPNGIn(t, dir, "vm-6.png", 0, 0xff, 0)
	jpg := writeTestJPEG(t, filepath.Join(dir, "vm-6.jpg"), color.RGBA{G: 0xff, A: 0xff})

	sim := newSim(t, 110, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	streamed := make(chan struct{})
	release := make(chan struct{})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"shot ` + png + `; sips -Z 1400 ` + png + ` --out ` + jpg + `"}`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "run_command"},
			Result: "ok",
		})
		close(streamed)
		<-release
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "image-stem-stream", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "list images")
	select {
	case <-streamed:
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not stream the tool call")
	}
	waitForUI(t, app, "converted copy becomes a jump bar", func() bool {
		images, aliases := imageRowCounts(sh.entries)
		return images == 1 && aliases == 1
	})
	close(release)
}
