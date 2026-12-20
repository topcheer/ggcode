//go:build windows

package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen/win"
)

// Live tests for the in-process Windows path. They need an interactive
// desktop (console or RDP session); WinRM runs in a service station and the
// tests skip there.

func requireWinDesktop(t *testing.T) {
	t.Helper()
	if !win.Interactive() {
		t.Skip("not an interactive session: no desktop to capture or type into")
	}
}

func TestNativeFrameProbeWindows(t *testing.T) {
	requireWinDesktop(t)
	if !nativeFrameProbeAvailable() {
		t.Fatal("nativeFrameProbeAvailable = false in an interactive session")
	}
	thumb, w, h, ok := nativeFrameThumb(context.Background(), 64)
	if !ok || len(thumb) == 0 || w <= 0 || h <= 0 {
		t.Fatalf("nativeFrameThumb ok=%v len=%d %dx%d", ok, len(thumb), w, h)
	}
	sig, ok := nativeFrameSignature(context.Background())
	if !ok || len(sig) != desktopStableGridW*desktopStableGridH {
		t.Fatalf("nativeFrameSignature ok=%v len=%d", ok, len(sig))
	}
	// Two grabs of a quiet desktop agree; a probe that reads a blank or
	// inaccessible desktop would still produce a grid, so check it is not all zero.
	sum := 0
	for _, v := range sig {
		sum += int(v)
	}
	if sum == 0 {
		t.Fatal("frame signature is all zero: the grab read a blank desktop")
	}
}

func TestNativeScreenshotCaptureWindows(t *testing.T) {
	requireWinDesktop(t)
	res, ok := nativeScreenshotCapture(screenshotParams{}, image.ScreenshotOptions{})
	if !ok || res.Image.Width <= 0 || res.Image.Height <= 0 {
		t.Fatalf("nativeScreenshotCapture ok=%v image=%+v", ok, res.Image)
	}
}

func TestDesktopControlNativeWindows(t *testing.T) {
	requireWinDesktop(t)
	ox, oy, _ := win.CursorPosition()
	t.Cleanup(func() {
		_, _ = executeDesktopControl(context.Background(), desktopParams{Action: "move", X: int(ox), Y: int(oy)})
	})

	res, err := executeDesktopControl(context.Background(), desktopParams{Action: "move", X: 120, Y: 90})
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	x, y, _ := win.CursorPosition()
	if x != 120 || y != 90 {
		t.Fatalf("cursor at (%v,%v) after move, want (120,90); result %+v", x, y, res)
	}

	// A modifier tap through the planner path: shift down, shift up.
	if _, err := executeDesktopControl(context.Background(), desktopParams{Action: "hold_key", Text: "shift", Duration: 60}); err != nil {
		t.Fatalf("hold_key shift: %v", err)
	}

	// Unknown keys keep the legacy error surface.
	_, err = executeDesktopControl(context.Background(), desktopParams{Action: "key_press", Text: "ctrl+nostripkey"})
	if err == nil || !strings.Contains(err.Error(), "nostripkey") {
		t.Fatalf("unknown key error = %v, want it to name the key", err)
	}
}

func TestNativeObserveCaptureWindows(t *testing.T) {
	requireWinDesktop(t)
	d, ok := nativeMainDisplay()
	if !ok {
		t.Fatal("nativeMainDisplay not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shot, scale, _, _, ok := nativeObserveCapture(ctx, desktopCaptureRect{
		X: int(d.X), Y: int(d.Y), W: int(d.WidthPt), H: int(d.HeightPt), Kind: "display",
	}, image.ScreenshotOptions{MaxWidth: 320, OutputPath: t.TempDir() + "\\observe.png"}, true)
	if !ok {
		t.Fatal("nativeObserveCapture ok=false")
	}
	if shot.Width <= 0 || shot.Height <= 0 || scale <= 0 {
		t.Fatalf("shot %+v scale %v", shot, scale)
	}
}

func TestSettleDesktopBeforeFramePathWindows(t *testing.T) {
	requireWinDesktop(t)
	p := desktopParams{Action: "click", SettleMs: 300}
	before := make([]byte, desktopStableGridW*desktopStableGridH)
	start := time.Now()
	out := settleDesktop(context.Background(), p, before)
	if !out.Tracked || !out.Changed {
		t.Errorf("change-driven settle: tracked=%v changed=%v, want a tracked change with the mismatching frame", out.Tracked, out.Changed)
	}
	if waited := out.Waited; waited > 1500*time.Millisecond {
		t.Errorf("settleDesktop with before: waited %v, want the change-driven early return", waited)
	}
	t.Logf("change-driven settle: waited %v (wall %v)", out.Waited, time.Since(start))
}

func TestDesktopToolNativePipelineWindows(t *testing.T) {
	requireWinDesktop(t)
	tool := DesktopControlTool{}
	// A real move through the tool: gates, native planner, native settle probe.
	input, _ := json.Marshal(map[string]any{"action": "move", "x": 130, "y": 100, "settle_ms": 300, "mode": "drive"})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("move through the tool: %v", err)
	}
	if res.IsError {
		t.Fatalf("move through the tool returned an error result: %s", res.Content)
	}
	if x, y, _ := win.CursorPosition(); x != 130 || y != 100 {
		t.Fatalf("cursor at (%v,%v), want (130,100)", x, y)
	}
	// Observe: native capture plus the UIA element walk, in-process image.
	input, _ = json.Marshal(map[string]any{"action": "observe", "max_depth": 2, "mode": "drive"})
	res, err = tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("observe through the tool: %v", err)
	}
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("observe returned nothing: %+v", res)
	}
	if len(res.Images) == 0 {
		t.Fatal("observe returned no image")
	}
}
