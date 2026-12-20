package tui2

import (
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/imageproto"
	"github.com/topcheer/go-opentui/opentui"
)

// newScreenshotImage draws a UI-like picture (gradient background, light and
// dark panels filled with glyph-like text) of w x h pixels. It compresses
// like a real screenshot: the full file is large, a thumbnail of it is a
// few tens of kilobytes (a Retina 2880x1800 one shrinks ~15x).
func newScreenshotImage(w, h int, seed int64) *image.NRGBA {
	rnd := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*img.Stride + x*4
			img.Pix[i] = uint8(40 + 20*x/w)
			img.Pix[i+1] = uint8(44 + 30*y/h)
			img.Pix[i+2] = uint8(52 + 10*(x+y)/(w+h))
			img.Pix[i+3] = 0xff
		}
	}
	for p := 0; p < 60; p++ {
		x0, y0 := rnd.Intn(w/3), rnd.Intn(h/3)
		pw, ph := w/4+rnd.Intn(w/4), h/10+rnd.Intn(h/6)
		var bg, fg color.NRGBA
		if rnd.Intn(2) == 0 {
			bg, fg = color.NRGBA{R: 0xf4, G: 0xf4, B: 0xf5, A: 0xff}, color.NRGBA{R: 0x22, G: 0x22, B: 0x22, A: 0xff}
		} else {
			bg, fg = color.NRGBA{R: 0x1e, G: 0x1f, B: 0x22, A: 0xff}, color.NRGBA{R: 0xd0, G: 0xd0, B: 0xd0, A: 0xff}
		}
		for y := y0; y < y0+ph && y < h; y++ {
			for x := x0; x < x0+pw && x < w; x++ {
				img.SetNRGBA(x, y, bg)
			}
		}
		for ly := y0 + 6; ly+9 < y0+ph && ly+9 < h; ly += 12 {
			for gx := x0 + 6; gx+5 < x0+pw && gx+5 < w; gx += 7 {
				for gy := 0; gy < 9; gy++ {
					for gxx := 0; gxx < 5; gxx++ {
						if rnd.Intn(100) < 45 {
							img.SetNRGBA(gx+gxx, ly+gy, fg)
						}
					}
				}
			}
		}
	}
	return img
}

// writeScreenshotPNG writes newScreenshotImage to a PNG file.
func writeScreenshotPNG(t *testing.T, w, h int, seed int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), fmt.Sprintf("shot-%d.png", seed))
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, newScreenshotImage(w, h, seed)); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestNativeTranscriptScrollFlushesRealThumbnails proves the transcript no
// longer re-sends full-size files while scrolling: with Retina-sized
// screenshots in the transcript, one scrolled frame writes a small fraction
// of the files' size, and every native payload is a downscaled thumbnail.
func TestNativeTranscriptScrollFlushesRealThumbnails(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("KITTY_WINDOW_ID", "1")
	t.Setenv("TMUX", "")

	const n = 4
	paths := make([]string, n)
	fullBytes := 0
	var md strings.Builder
	for i := range paths {
		paths[i] = writeScreenshotPNG(t, 2880, 1800, int64(i+1))
		st, err := os.Stat(paths[i])
		if err != nil {
			t.Fatal(err)
		}
		fullBytes += int(st.Size())
		fmt.Fprintf(&md, "![shot %d](%s)\n\n", i+1, paths[i])
	}
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(120, 50)
	t.Cleanup(sim.Fini)
	tty := &nativeFakeTTY{}
	fs := &nativeFakeScreen{Screen: sim, tty: tty}
	app := opentui.New(opentui.Options{Screen: fs, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: md.String()})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "native-thumb-perf", Backend: backend, ImageProtocol: imageproto.Kitty})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "show the screenshots")

	// Every visible thumbnail must be generated (decode -> downscale -> PNG);
	// rows above the viewport are not built, so they are not decoded either.
	waitForUI(t, app, "native thumbnails ready", func() bool {
		visible := map[int]bool{}
		for _, i := range sh.list.VisibleIndices() {
			visible[i] = true
		}
		sh.imageMu.Lock()
		defer sh.imageMu.Unlock()
		ready, want := 0, 0
		for i, e := range sh.entries {
			if e.Kind != EntryImage || !visible[i] {
				continue
			}
			want++
			if c := sh.imageCache[e.Image.cacheKey()]; c != nil && len(c.thumbPNG) > 0 {
				ready++
			}
		}
		return want >= 2 && ready == want
	})

	sh.imageMu.Lock()
	var thumbBytes, thumbW, visibleFullBytes, thumbs, retained int
	for _, e := range sh.entries {
		if e.Kind != EntryImage {
			continue
		}
		c := sh.imageCache[e.Image.cacheKey()]
		if c == nil || len(c.thumbPNG) == 0 {
			continue
		}
		thumbs++
		if c.img != nil {
			retained++
		}
		if st, err := os.Stat(e.Image.Path); err == nil {
			visibleFullBytes += int(st.Size())
		}
		for _, data := range c.thumbPNG {
			thumbBytes += len(data)
			if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > thumbW {
				thumbW = cfg.Width
			}
		}
	}
	sh.imageMu.Unlock()
	if thumbW <= 0 || thumbW > thumbMaxPx {
		t.Fatalf("thumbnail width = %d, want 1..%d px", thumbW, thumbMaxPx)
	}
	if thumbs < 2 || thumbBytes*5 > visibleFullBytes {
		t.Fatalf("%d thumbnails total %d bytes are not a real downscale of %d bytes of files", thumbs, thumbBytes, visibleFullBytes)
	}
	// Native protocols only need the encoded thumbnails: the ~20 MB
	// bitmaps of Retina screenshots must not stay in memory.
	if retained != 0 {
		t.Fatalf("%d full-size bitmaps are still cached after their thumbnails were made", retained)
	}
	t.Logf("files: %d bytes total (%d bytes for the %d visible ones); thumbnails: %d bytes total (max width %d px, %.1fx smaller)",
		fullBytes, visibleFullBytes, thumbs, thumbBytes, thumbW, float64(visibleFullBytes)/float64(thumbBytes))

	// One scrolled frame re-places every visible thumbnail. Before the fix
	// it re-sent each full file (base64 of the file's bytes); now only the
	// thumbnails travel. The scroll runs on the UI thread; the running app
	// renders and flushes it.
	tty.Reset()
	uiEval(t, app, func() bool {
		sh.list.ScrollBy(-1)
		return true
	})
	waitForUI(t, app, "scrolled frame flushing the native thumbnails", func() bool {
		return strings.Count(tty.String(), "\x1b_Ga=T,f=100,t=d,c=") >= 2
	})
	frame := tty.String()
	perThumb := len(frame) / max(thumbs, 1)
	t.Logf("one scrolled frame: %d bytes to the terminal (~%d bytes per thumbnail)", len(frame), perThumb)
	if got := strings.Count(frame, "\x1b_Ga=T,f=100,t=d,c="); got < 2 {
		t.Fatalf("placed %d native thumbnails in the scrolled frame, want at least 2 visible", got)
	}
	// base64 of the full files would be at least 4/3 of their size.
	if minFull := visibleFullBytes * 4 / 3; len(frame)*5 > minFull {
		t.Fatalf("scrolled frame wrote %d bytes; re-sending full files would be %d bytes (want < 20%%)", len(frame), minFull)
	}
}

// TestEncodeThumbPNGKeepsAspectAndOpaqueBytes covers the thumbnail encoder:
// the result fits the pixel box, keeps the aspect ratio and decodes back.
func TestEncodeThumbPNGKeepsAspectAndOpaqueBytes(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1600, 1000))
	for y := 0; y < 1000; y += 7 {
		for x := 0; x < 1600; x += 5 {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 0x80, A: 0xff})
		}
	}
	data := encodeThumbPNG(src, thumbCellPxW*imageThumbMaxCols, thumbCellPxH*imageThumbRows)
	if data == nil {
		t.Fatal("encodeThumbPNG returned nil")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("thumbnail is not a PNG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() > thumbCellPxW*imageThumbMaxCols || b.Dy() > thumbCellPxH*imageThumbRows {
		t.Fatalf("thumbnail %dx%d exceeds the %dx%d px box", b.Dx(), b.Dy(), thumbCellPxW*imageThumbMaxCols, thumbCellPxH*imageThumbRows)
	}
	// 16:10 source in the 320x192 px box of a 20x6 thumbnail: the height
	// binds (307x192), and the 1.6 aspect must hold within rounding.
	if asp := float64(b.Dx()) / float64(b.Dy()); asp < 1.55 || asp > 1.65 {
		t.Fatalf("thumbnail aspect %.3f lost the 1.6 source aspect (%dx%d)", asp, b.Dx(), b.Dy())
	}
}

// TestHalfBlockCellsCacheReusesSampledBitmap covers the half-block fast
// path: the sampled cells of a thumbnail are cached on the entry.
func TestHalfBlockCellsCacheReusesSampledBitmap(t *testing.T) {
	path := writeScreenshotPNG(t, 64, 40, 7)
	sim := newSim(t, 40, 20)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "halfblock-cells", Backend: &fakeBackend{}, ImageProtocol: imageproto.HalfBlock})
	ref := ImageRef{Path: path, Label: "shot.png", Source: "test"}
	img, err := decodeImageRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	key := ref.cacheKey()
	sh.imageCachePut(key, img, nil)
	cols, rows := sh.thumbCellSizeKey(key, ref, imageThumbRows)
	scaled := sh.scaledImageKey(key, cols, rows*2)
	cells := sh.halfBlockCellsKey(key, fmt.Sprintf("%dx%d", cols, rows*2), scaled)
	if len(cells) != cols*rows {
		t.Fatalf("cells = %d, want %d", len(cells), cols*rows)
	}
	c := sh.cacheEntryTouch(key)
	if again := sh.halfCellsGet(c, fmt.Sprintf("%dx%d", cols, rows*2)); len(again) != len(cells) {
		t.Fatalf("half-block cells were not cached: %d vs %d", len(again), len(cells))
	}
}

// TestImageDimensionsCachedPerKey covers the header cache: a second lookup
// does not touch the file again (the file is removed after the first read).
func TestImageDimensionsCachedPerKey(t *testing.T) {
	path := writeScreenshotPNG(t, 64, 48, 9)
	sim := newSim(t, 40, 20)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "image-dims", Backend: &fakeBackend{}, ImageProtocol: imageproto.HalfBlock})
	ref := ImageRef{Path: path, Label: "shot.png", Source: "test"}
	key := ref.cacheKey()
	w, h, ok := sh.imageDimensions(key, ref)
	if !ok || w != 64 || h != 48 {
		t.Fatalf("imageDimensions = %d,%d,%v; want 64,48,true", w, h, ok)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if w2, h2, ok2 := sh.imageDimensions(key, ref); !ok2 || w2 != 64 || h2 != 48 {
		t.Fatalf("second imageDimensions = %d,%d,%v; want the cached 64,48,true", w2, h2, ok2)
	}
}

// BenchmarkNativeFramePayloadCost models what opentui's flushImages does for
// every visible image on every frame whose bounds moved (each scrolled
// line): sha1 of the payload plus the Kitty base64 encoding. Full-size
// screenshots made that a multi-millisecond, multi-megabyte job per frame.
func BenchmarkNativeFramePayloadCost(b *testing.B) {
	src := newScreenshotImage(2400, 1500, 3)
	var full bytes.Buffer
	if err := png.Encode(&full, src); err != nil {
		b.Fatal(err)
	}
	thumb := encodeThumbPNG(src, thumbCellPxW*imageThumbMaxCols, thumbCellPxH*imageThumbRows)
	b.Logf("full payload %d bytes, thumbnail payload %d bytes (%.1fx smaller)", full.Len(), len(thumb), float64(full.Len())/float64(len(thumb)))
	cases := []struct {
		name    string
		payload []byte
	}{
		{"full-size screenshot x4", full.Bytes()},
		{"real thumbnail x4", thumb},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			data := tc.payload
			b.SetBytes(int64(len(data)) * 4)
			b.ResetTimer()
			var sink int
			for i := 0; i < b.N; i++ {
				for n := 0; n < 4; n++ {
					sum := sha1.Sum(data)
					sink += int(sum[0])
					sink += len(imageproto.EncodeKitty(data, 20, 6, uint32(i+n)))
				}
			}
			_ = sink
		})
	}
}
