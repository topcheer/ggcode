//go:build darwin

package tool

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

func primaryTarget(t *testing.T) desktopCaptureRect {
	t.Helper()
	info, err := desktopCaptureTarget(context.Background(), "display")
	if err != nil {
		t.Skipf("capture target unavailable on this machine: %v", err)
	}
	return info
}

func TestNativeGrabRect(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	d, err := mac.MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	scale := d.Scale
	if scale <= 0 {
		scale = 1
	}
	// A 200x120 logical region near the top-left of the main display, native
	// pixel resolution (OutWidth 0).
	img, ok, gerr := nativeGrabRect(context.Background(), nativeGrabRequest{
		X: int(d.X) + 50, Y: int(d.Y) + 50, W: 200, H: 120, HideCursor: true,
	})
	if !ok || gerr != nil {
		t.Fatalf("nativeGrabRect: ok=%v err=%v", ok, gerr)
	}
	b := img.Bounds()
	if b.Dx() != int(math.Round(200*scale)) || b.Dy() != int(math.Round(120*scale)) {
		t.Fatalf("bounds: got %dx%d want %dx%d at scale %.1f", b.Dx(), b.Dy(), int(math.Round(200*scale)), int(math.Round(120*scale)), scale)
	}
	// HideCursor only changes SCK's showsCursor, never the geometry.
	img2, ok, gerr := nativeGrabRect(context.Background(), nativeGrabRequest{
		X: int(d.X) + 50, Y: int(d.Y) + 50, W: 200, H: 120, HideCursor: false,
	})
	if !ok || gerr != nil {
		t.Fatalf("nativeGrabRect(cursor): ok=%v err=%v", ok, gerr)
	}
	if img2.Bounds() != b {
		t.Errorf("cursor flag changed geometry: %v vs %v", img2.Bounds(), b)
	}
	// OutWidth: SCK downscales in the compositor and the crop is clamped to
	// the requested width, so no Go-side resize is needed afterwards.
	small, ok, gerr := nativeGrabRect(context.Background(), nativeGrabRequest{
		X: int(d.X) + 50, Y: int(d.Y) + 50, W: 200, H: 120, OutWidth: 100, HideCursor: true,
	})
	if !ok || gerr != nil {
		t.Fatalf("nativeGrabRect(OutWidth=100): ok=%v err=%v", ok, gerr)
	}
	if got := small.Bounds().Dx(); got < 99 || got > 100 {
		t.Errorf("OutWidth=100 width: got %d want ~100", got)
	}
	if got := small.Bounds().Dy(); got < 59 || got > 61 {
		t.Errorf("OutWidth=100 height: got %d want ~60 (aspect kept)", got)
	}
	// Degenerate / off-screen rects report ok=false (caller falls back).
	if _, ok, _ := nativeGrabRect(context.Background(), nativeGrabRequest{X: int(d.X) + 50, Y: int(d.Y) + 50, W: 0, H: 120}); ok {
		t.Error("zero-width grab: got ok=true want false")
	}
	if _, ok, _ := nativeGrabRect(context.Background(), nativeGrabRequest{X: 100000, Y: 100000, W: 50, H: 50}); ok {
		t.Error("off-screen grab: got ok=true want false")
	}
}

func TestNativeObserveCaptureMatchesCLIShape(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	target := primaryTarget(t)
	target.MaxWidth = 1280
	annotate := false
	p := desktopParams{Observe: "screenshot", Format: "jpeg", Annotate: &annotate}

	start := time.Now()
	shot, scale, rawPath, rawScale, ok := nativeObserveCapture(context.Background(), target, desktopObserveCaptureOptions(target, p), true)
	nativeDur := time.Since(start)
	if !ok {
		t.Fatal("nativeObserveCapture: got ok=false want the native path")
	}
	if rawPath != "" && rawScale <= 0 {
		t.Errorf("rawScale: got %v want > 0", rawScale)
	}
	if shot.Width < 1279 || shot.Width > 1280 {
		t.Errorf("width: got %d want ~1280 (target %d)", shot.Width, target.W)
	}
	if scale <= 0 {
		t.Errorf("imgScale: got %v want > 0", scale)
	}
	if shot.MIME != "image/jpeg" {
		t.Errorf("MIME: got %q want image/jpeg", shot.MIME)
	}

	// CLI baseline: the same options through screencapture.
	opts := desktopObserveCaptureOptions(target, p)
	start = time.Now()
	cliRes, cerr := image.CaptureScreen(opts)
	cliDur := time.Since(start)
	if cerr != nil {
		t.Fatalf("CLI capture: %v", cerr)
	}
	if diff := cliRes.Image.Width - shot.Width; diff > 1 || diff < -1 {
		t.Errorf("width mismatch: native %d vs CLI %d", shot.Width, cliRes.Image.Width)
	}
	cliScale := float64(target.W) / float64(cliRes.Image.Width)
	if diff := scale - cliScale; diff > 0.01 || diff < -0.01 {
		t.Errorf("scale mismatch: native %v vs CLI %v", scale, cliScale)
	}
	if cliDur > 0 && nativeDur > cliDur {
		t.Errorf("native capture slower than the CLI: native %v vs CLI %v", nativeDur, cliDur)
	}
	t.Logf("observe capture %dx%d: native %v, screencapture CLI %v", shot.Width, shot.Height, nativeDur, cliDur)
}

func TestNativeScreenshotCapture(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	d, err := mac.MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	scale := d.Scale
	if scale <= 0 {
		scale = 1
	}
	tool := ScreenshotTool{}
	start := time.Now()
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"capture","format":"jpeg","max_width":800}`))
	dur := time.Since(start)
	if err != nil || res.IsError {
		t.Fatalf("screenshot capture: err=%v res=%+v", err, res)
	}
	if len(res.Images) != 1 || res.Images[0].Width == 0 || res.Images[0].Width > 800 {
		t.Fatalf("screenshot images: got %+v", res.Images)
	}
	if !strings.Contains(res.Content, "Screenshot captured") {
		t.Errorf("content: got %q", res.Content)
	}
	t.Logf("screenshot capture %dx%d in %v", res.Images[0].Width, res.Images[0].Height, dur)

	// Region capture: like screencapture -R the result is at physical pixels
	// (logical rect times the display scale) unless max_width caps it.
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"capture","format":"png","region":{"x":10,"y":10,"width":300,"height":200}}`))
	if err != nil || res.IsError {
		t.Fatalf("region capture: err=%v res=%+v", err, res)
	}
	wantW := int(math.Round(300 * scale))
	wantH := int(math.Round(200 * scale))
	if len(res.Images) != 1 || res.Images[0].Width != wantW || res.Images[0].Height != wantH {
		t.Errorf("region capture size: got %+v want %dx%d", res.Images, wantW, wantH)
	}
}

func TestNativeFrameSignature(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	if !nativeFrameProbeAvailable() {
		t.Fatal("nativeFrameProbeAvailable: got false with permission granted")
	}
	start := time.Now()
	sig, ok := nativeFrameSignature(context.Background())
	first := time.Since(start)
	if !ok || len(sig) != desktopStableGridW*desktopStableGridH {
		t.Fatalf("nativeFrameSignature: ok=%v len=%d", ok, len(sig))
	}
	start = time.Now()
	sig2, ok := nativeFrameSignature(context.Background())
	second := time.Since(start)
	if !ok {
		t.Fatal("nativeFrameSignature (2nd): ok=false")
	}
	// Two grabs milliseconds apart on a mostly static desktop must compare
	// as stable, otherwise the stable settle would never terminate.
	if !framesClose(sig, sig2) {
		t.Error("two consecutive native frames are not close")
	}
	t.Logf("native frame probe: first %v, second %v", first, second)
}

func TestStableProbePrefersNative(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	probe := desktopStableProbeFor()
	if probe.name != "native" || probe.poll != desktopStableNativePoll {
		t.Errorf("probe: got name=%q poll=%v want native/%v", probe.name, probe.poll, desktopStableNativePoll)
	}
	if probe.grab == nil || len(probe.grab(context.Background())) == 0 {
		t.Error("probe.grab returned no signature")
	}
}
