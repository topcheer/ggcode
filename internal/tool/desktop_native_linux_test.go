//go:build linux && cgo

package tool

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen/x11"
)

// Live tests for the in-process X11 path. They need a reachable X display;
// headless or Wayland-only sessions skip.

func requireX11(t *testing.T) {
	t.Helper()
	if !x11.Permissions().ScreenCapture {
		t.Skip("no X display reachable")
	}
}

func TestNativeFrameProbeX11(t *testing.T) {
	requireX11(t)
	if !nativeFrameProbeAvailable() {
		t.Fatal("nativeFrameProbeAvailable = false with a display")
	}
	thumb, w, h, ok := nativeFrameThumb(context.Background(), 64)
	if !ok || len(thumb) == 0 || w <= 0 || h <= 0 {
		t.Fatalf("nativeFrameThumb ok=%v len=%d %dx%d", ok, len(thumb), w, h)
	}
	start := time.Now()
	for i := 0; i < 5; i++ {
		if _, ok := nativeFrameSignature(context.Background()); !ok {
			t.Fatal("nativeFrameSignature ok=false")
		}
	}
	t.Logf("5 frame signatures in %v", time.Since(start))
}

func TestNativeScreenshotCaptureX11(t *testing.T) {
	requireX11(t)
	res, ok := nativeScreenshotCapture(screenshotParams{}, image.ScreenshotOptions{})
	if !ok || res.Image.Width <= 0 || res.Image.Height <= 0 {
		t.Fatalf("nativeScreenshotCapture ok=%v image=%+v", ok, res.Image)
	}
}

// TestNativeScreenshotSecondMonitorX11 runs only with GG_X11_MULTIHEAD set:
// `display: 2` captures the second Xinerama monitor in-process at its own
// size instead of falling back to a capture CLI.
func TestNativeScreenshotSecondMonitorX11(t *testing.T) {
	if os.Getenv("GG_X11_MULTIHEAD") == "" {
		t.Skip("set GG_X11_MULTIHEAD on a multi-monitor X server")
	}
	requireX11(t)
	disps, err := x11.Displays()
	if err != nil || len(disps) < 2 {
		t.Fatalf("need 2+ monitors: %d (%v)", len(disps), err)
	}
	second := disps[1]
	res, ok := nativeScreenshotCapture(screenshotParams{Display: 2}, image.ScreenshotOptions{MaxWidth: 0})
	if !ok {
		t.Fatal("display: 2 fell back to the CLI path")
	}
	if res.Image.Width != int(second.WidthPt) || res.Image.Height != int(second.HeightPt) {
		t.Fatalf("display: 2 image %dx%d, want monitor 2 %vx%v", res.Image.Width, res.Image.Height, second.WidthPt, second.HeightPt)
	}
	// An index past the list leaves the CLI path in charge (ok=false).
	if _, ok := nativeScreenshotCapture(screenshotParams{Display: len(disps) + 1}, image.ScreenshotOptions{}); ok {
		t.Fatalf("display %d resolved although only %d monitors exist", len(disps)+1, len(disps))
	}
}

func TestDesktopControlNativeX11(t *testing.T) {
	requireX11(t)
	ox, oy, _ := x11.CursorPosition()
	t.Cleanup(func() {
		_, _ = executeDesktopControl(context.Background(), desktopParams{Action: "move", X: int(ox), Y: int(oy)})
	})

	if _, err := executeDesktopControl(context.Background(), desktopParams{Action: "move", X: 120, Y: 90}); err != nil {
		t.Fatalf("move: %v", err)
	}
	if x, y, _ := x11.CursorPosition(); x != 120 || y != 90 {
		t.Fatalf("cursor at (%v,%v) after move, want (120,90)", x, y)
	}
	if _, err := executeDesktopControl(context.Background(), desktopParams{Action: "hold_key", Text: "shift", Duration: 60}); err != nil {
		t.Fatalf("hold_key shift: %v", err)
	}
	// A chord through the keysym table: shift+a.
	if _, err := executeDesktopControl(context.Background(), desktopParams{Action: "key_press", Text: "shift+a"}); err != nil {
		t.Fatalf("key_press shift+a: %v", err)
	}
}

func TestDesktopToolNativePipelineX11(t *testing.T) {
	requireX11(t)
	tool := DesktopControlTool{}
	input, _ := json.Marshal(map[string]any{"action": "move", "x": 130, "y": 100, "settle_ms": 300, "mode": "drive"})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("move through the tool: %v", err)
	}
	if res.IsError {
		t.Fatalf("move through the tool returned an error result: %s", res.Content)
	}
	if x, y, _ := x11.CursorPosition(); x != 130 || y != 100 {
		t.Fatalf("cursor at (%v,%v), want (130,100)", x, y)
	}
	// The settle after an action runs on the native probe. A white "before"
	// frame differs from the (black) Xvfb root, so the change is detected.
	before := make([]byte, desktopStableGridW*desktopStableGridH)
	for i := range before {
		before[i] = 0xFF
	}
	out := settleDesktop(context.Background(), desktopParams{Action: "click", SettleMs: 300}, before)
	if !out.Tracked || !out.Changed {
		t.Fatalf("change-driven settle: tracked=%v changed=%v", out.Tracked, out.Changed)
	}
}
