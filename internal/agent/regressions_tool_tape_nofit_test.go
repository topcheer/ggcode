// tool_tape_nofit regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/toolreplay"
)

// ---- from zz_tool_tape_nofit_test.go ----

// legacyNoFitRe matches the no_fit member as Save writes it (indented JSON).
var legacyNoFitRe = regexp.MustCompile(`,\s*"no_fit":\s*true`)

// noFitObservationPNG is a 1600x400 PNG shaped like a desktop observation
// shot: wider than the 800 px model fit, marked NoFit because the result text
// carries coordinates in its pixel space.
func noFitObservationPNG(t *testing.T) tool.ResultImage {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{R: 10, G: uint8(x % 256), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return tool.ResultImage{MIME: "image/png", Base64: base64.StdEncoding.EncodeToString(buf.Bytes()), Width: 1600, Height: 400, NoFit: true}
}

func noFitTapeEntry(t *testing.T, args json.RawMessage) toolreplay.Entry {
	t.Helper()
	shot := noFitObservationPNG(t)
	return toolreplay.Entry{
		ToolName:  "observe",
		Input:     args,
		InputHash: toolreplay.HashInput(args),
		Result: toolreplay.Result{
			Content: "1.00x: screen = image pixel + origin",
			Images:  []toolreplay.ResultImage{{MIME: shot.MIME, Base64: shot.Base64, Width: shot.Width, Height: shot.Height, NoFit: shot.NoFit}},
		},
	}
}

// The tape record carries NoFit both ways: recordToolCall -> Save -> LoadTape
// -> toolResultFromEntry hands the flag and the bytes back. Dropping NoFit from
// either conversion in tool_tape.go (or the tape struct) turns this red.
func TestToolTapeNoFitImageSurvivesSaveLoadRoundtrip(t *testing.T) {
	args := json.RawMessage(`{"mode":"snapshot"}`)
	path := filepath.Join(t.TempDir(), "session.tape.json")
	shot := noFitObservationPNG(t)
	stub := &tapeStubTool{name: "observe", resp: tool.Result{Content: "1.00x: screen = image pixel + origin", Images: []tool.ResultImage{shot}}}
	rec := &Agent{toolTape: &toolTapeState{tape: toolreplay.NewTape(), mode: toolTapeRecord, path: path}}
	if _, err := rec.safeExecute(stub, context.Background(), args); err != nil {
		t.Fatalf("record: %v", err)
	}
	loaded, err := toolreplay.LoadTape(path)
	if err != nil {
		t.Fatalf("LoadTape: %v", err)
	}
	entry, ok := loaded.Lookup("observe", args, true)
	if !ok {
		t.Fatal("Lookup: recorded entry not found")
	}
	res, err := toolResultFromEntry(entry)
	if err != nil {
		t.Fatalf("toolResultFromEntry: %v", err)
	}
	if len(res.Images) != 1 || !res.Images[0].NoFit {
		t.Fatalf("replayed result images = %+v, want one NoFit image", res.Images)
	}
	want := noFitObservationPNG(t)
	if res.Images[0].MIME != want.MIME || res.Images[0].Base64 != want.Base64 || res.Images[0].Width != 1600 || res.Images[0].Height != 400 {
		t.Fatal("replayed observation shot differs from the recorded one")
	}
}

// End to end through the agent loop: a REPLAYED observation shot (tape in
// replay mode, the real tool never runs) crosses the tool-result choke point
// byte-identical, so the replayed "IMAGE coordinates" text still matches the
// picture the model sees. Dropping NoFit anywhere on the tape path makes the
// provider receive an 800x200 JPEG instead.
func TestReplayedNoFitObservationCrossesTheChokePointUntouched(t *testing.T) {
	want := noFitObservationPNG(t)
	args := json.RawMessage(`{}`)
	tape := toolreplay.NewTape()
	tape.Record(noFitTapeEntry(t, args))

	registry := tool.NewRegistry()
	live := &liveProbeTool{}
	if err := registry.Register(live); err != nil {
		t.Fatal(err)
	}
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("c1", "observe", args)}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}},
	}}
	a := NewAgent(mp, registry, "", 2)
	a.SetSupportsVision(true)
	a.toolTape = &toolTapeState{tape: tape, mode: toolTapeReplay, path: filepath.Join(t.TempDir(), "unused.tape.json")}
	if err := a.RunStream(context.Background(), "look", func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	if live.calls != 0 {
		t.Fatalf("replay mode executed the live tool %d times, want 0", live.calls)
	}
	for _, imgs := range lastCallToolResultImages(t, mp) {
		if len(imgs) != 1 || imgs[0].MIME != want.MIME || imgs[0].Base64 != want.Base64 {
			t.Fatalf("replayed NoFit image was changed at the choke point: %+v (want one %s block of %d bytes of base64)", imgs, want.MIME, len(want.Base64))
		}
	}
}

// lastCallToolResultImages returns the image list of every tool-result block
// in the provider's LAST call (which carries the whole history), so a test
// verifies every image of every block instead of returning on the first one.
func lastCallToolResultImages(t *testing.T, mp *mockProvider) [][]provider.ContentImage {
	t.Helper()
	if len(mp.capturedMsgs) == 0 {
		t.Fatal("provider was never called")
	}
	var out [][]provider.ContentImage
	for _, m := range mp.capturedMsgs[len(mp.capturedMsgs)-1] {
		for _, b := range m.Content {
			if b.Type == "tool_result" && len(b.Images) > 0 {
				out = append(out, b.Images)
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("no tool-result image reached the provider")
	}
	return out
}

// Two images in one result: the NoFit observation shot stays byte-identical
// and the plain image next to it is still fitted - in either order, so the
// scan cannot stop at the first block.
func TestToolResultMixedImagesAreFittedIndependently(t *testing.T) {
	shot := noFitObservationPNG(t)
	plain := plainResultPNG(t, 1600, 400)
	for _, tc := range []struct {
		name   string
		images []tool.ResultImage
	}{
		{"nofit-first", []tool.ResultImage{shot, plain}},
		{"nofit-second", []tool.ResultImage{plain, shot}},
	} {
		registry := tool.NewRegistry()
		if err := registry.Register(mockTool{name: "observe", result: tool.Result{Content: "two shots", Images: tc.images}}); err != nil {
			t.Fatalf("%s: register: %v", tc.name, err)
		}
		mp := &mockProvider{chatResponses: []*provider.ChatResponse{
			{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("c1", "observe", []byte(`{}`))}}},
			{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}},
		}}
		a := NewAgent(mp, registry, "", 2)
		a.SetSupportsVision(true)
		if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
			t.Fatalf("%s: run: %v", tc.name, err)
		}
		blocks := lastCallToolResultImages(t, mp)
		if len(blocks) != 1 || len(blocks[0]) != 2 {
			t.Fatalf("%s: tool-result image blocks = %d (first has %d images), want one block with two images", tc.name, len(blocks), len(blocks[0]))
		}
		for i, got := range blocks[0] {
			want := tc.images[i]
			if want.NoFit {
				if got.MIME != want.MIME || got.Base64 != want.Base64 {
					t.Errorf("%s: image %d (NoFit) was changed: %s", tc.name, i, got.MIME)
				}
				continue
			}
			w, h, format := decodedImage(t, got)
			if got.MIME != "image/jpeg" || format != "jpeg" || w != 800 || h != 200 {
				t.Errorf("%s: image %d (plain) = %s/%s %dx%d, want the fitted image/jpeg 800x200", tc.name, i, got.MIME, format, w, h)
			}
		}
	}
}

func plainResultPNG(t *testing.T, w, h int) tool.ResultImage {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: uint8(y % 256), G: 200, B: 20, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return tool.ResultImage{MIME: "image/png", Base64: base64.StdEncoding.EncodeToString(buf.Bytes()), Width: w, Height: h}
}

// decodedImage decodes the image header and returns width, height and the
// decoded format name ("jpeg", "png", ...), so a pin asserts the bytes' real
// format and not only the MIME string the choke point attached to them.
func decodedImage(t *testing.T, img provider.ContentImage) (int, int, string) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(img.Base64)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height, format
}

// liveProbeTool stands in for the real observation tool in replay mode: it
// must never run, so every call is counted.
type liveProbeTool struct {
	calls int
}

func (t *liveProbeTool) Name() string                { return "observe" }
func (t *liveProbeTool) Description() string         { return "live observation" }
func (t *liveProbeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t *liveProbeTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	t.calls++
	return tool.Result{Content: "LIVE SIDE EFFECT"}, nil
}

// A tape written by an older build has no no_fit field: it loads (the key is
// optional) and such images are fitted like any other tool result.
func TestToolTapeLegacyEntryWithoutNoFitLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.tape.json")
	tape := toolreplay.NewTape()
	tape.Record(noFitTapeEntry(t, json.RawMessage(`{}`)))
	if err := tape.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A tape written by an older build is this file without the no_fit
	// member and with version 1 (older writers never saw a NoFit entry).
	legacy := legacyNoFitRe.ReplaceAllString(string(raw), "")
	legacy = strings.Replace(legacy, `"version": 2`, `"version": 1`, 1)
	if legacy == string(raw) {
		t.Fatalf("no_fit member not found in the saved tape:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := toolreplay.LoadTape(path)
	if err != nil {
		t.Fatalf("LoadTape of a legacy tape: %v", err)
	}
	entry, ok := loaded.Lookup("observe", json.RawMessage(`{}`), true)
	if !ok {
		t.Fatal("Lookup: legacy entry not found")
	}
	if entry.Result.Images[0].NoFit {
		t.Fatal("a legacy entry must not be NoFit")
	}
}
