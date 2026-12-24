package tool

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	ggimage "github.com/topcheer/ggcode/internal/image"
)

// fitTestPNG encodes a w x h opaque PNG.
func fitTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// jpegDimsOf decodes the header of a base64 image body.
func jpegDimsOf(t *testing.T, b64 string) (string, int, int) {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return format, cfg.Width, cfg.Height
}

// The user-visible path: a wide PNG read through read_file reaches the model
// as JPEG with its long edge capped at image.ModelImageMaxEdge, while the
// file on disk keeps its original bytes.
func TestReadFileImageIsFittedForModel(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "wide.png")
	src := fitTestPNG(t, 1600, 400)
	if err := os.WriteFile(p, src, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFile{WorkingDir: dir}.Execute(context.Background(), json.RawMessage(`{"path":"wide.png"}`))
	if err != nil || res.IsError {
		t.Fatalf("read_file: err=%v res=%+v", err, res)
	}
	if len(res.Images) != 1 {
		t.Fatalf("expected 1 image, got %d", len(res.Images))
	}
	got := res.Images[0]
	if got.MIME != "image/jpeg" || got.Width != 800 || got.Height != 200 {
		t.Fatalf("model-bound image = %s %dx%d, want image/jpeg 800x200", got.MIME, got.Width, got.Height)
	}
	if format, w, h := jpegDimsOf(t, got.Base64); format != "jpeg" || w != 800 || h != 200 {
		t.Fatalf("encoded body = %s %dx%d, want jpeg 800x200", format, w, h)
	}
	if onDisk, _ := os.ReadFile(p); !bytes.Equal(onDisk, src) {
		t.Fatal("the file on disk must keep its original bytes")
	}
}

func TestReadFileGIFPassesThroughUnchanged(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "anim.gif")
	var buf bytes.Buffer
	if err := gif.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 40, 30)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFile{WorkingDir: dir}.Execute(context.Background(), json.RawMessage(`{"path":"anim.gif"}`))
	if err != nil || res.IsError {
		t.Fatalf("read_file: err=%v res=%+v", err, res)
	}
	if res.Images[0].MIME != "image/gif" || res.Images[0].Base64 != base64.StdEncoding.EncodeToString(buf.Bytes()) {
		t.Fatal("GIF must reach the model unchanged (animation would be lost)")
	}
}

// llm_call images are read from disk and attached the same way.
func TestLLMCallRealImageIsFittedForModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "wide.png"), fitTestPNG(t, 1000, 500), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeLLMProvider{name: "fake", replies: []string{"a cat"}}
	res, _ := LLMCallTool{Provider: f, WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"prompt":"describe","image_paths":["wide.png"]}`))
	if res.IsError {
		t.Fatalf("err: %s", res.Content)
	}
	blocks := lastUserMsg(f).Content
	if len(blocks) != 2 || blocks[1].Type != "image" || blocks[1].ImageMIME != "image/jpeg" {
		t.Fatalf("expected text+jpeg image blocks, got %+v", blocks)
	}
	if format, w, h := jpegDimsOf(t, blocks[1].ImageData); format != "jpeg" || w != 800 || h != 400 {
		t.Fatalf("encoded body = %s %dx%d, want jpeg 800x400", format, w, h)
	}
}

// mobile observe screenshots (imageResult) reach the model fitted.
func TestMobileObserveImageResultIsFittedForModel(t *testing.T) {
	res := imageResult(fitTestPNG(t, 1600, 400), "png", 0, "desc")
	if res.Images[0].MIME != "image/jpeg" {
		t.Fatalf("MIME = %q, want image/jpeg", res.Images[0].MIME)
	}
	if format, w, h := jpegDimsOf(t, res.Images[0].Base64); format != "jpeg" || w != 800 || h != 200 {
		t.Fatalf("encoded body = %s %dx%d, want jpeg 800x200", format, w, h)
	}
}

// Observation shots carry coordinates in their pixel space, so they are
// marked NoFit for the tool-result choke point - the annotated copy too.
func TestObservationShotIsMarkedNoFit(t *testing.T) {
	src := fitTestJPEG(t, 1440, 900, 90)
	shot := shotFromImage(ggimage.Image{Data: src, MIME: ggimage.MIMEJPEG, Width: 1440, Height: 900}, "")
	if !shot.NoFit {
		t.Fatal("shotFromImage must mark observation shots NoFit")
	}
	annotated, err := annotateDesktopImage(shot, nil, desktopCaptureRect{X: 0, Y: 0, W: 1440, H: 900}, 1.0, "jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if !annotated.NoFit || annotated.Width != 1440 || annotated.Height != 900 {
		t.Fatalf("annotated copy = NoFit=%v %dx%d, want NoFit=true 1440x900", annotated.NoFit, annotated.Width, annotated.Height)
	}
}

func fitTestJPEG(t *testing.T, w, h, quality int) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 64, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
