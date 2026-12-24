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
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/toolreplay"
)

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
	for _, msgs := range mp.capturedMsgs {
		for _, m := range msgs {
			for _, b := range m.Content {
				if b.Type == "tool_result" && len(b.Images) > 0 {
					if b.Images[0].MIME != want.MIME || b.Images[0].Base64 != want.Base64 {
						t.Fatalf("replayed NoFit image was changed at the choke point: %s (%d bytes of base64, want %d)", b.Images[0].MIME, len(b.Images[0].Base64), len(want.Base64))
					}
					return
				}
			}
		}
	}
	t.Fatal("no replayed tool-result image reached the provider")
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
	// member (the field is omitempty).
	legacy := legacyNoFitRe.ReplaceAllString(string(raw), "")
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
