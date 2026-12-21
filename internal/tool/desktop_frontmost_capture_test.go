package tool

import (
	"encoding/json"
	stdimage "image"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// The frontmost app (no app= given) is observed like a named one: the native
// walk reports its process, so its window is captured without raising it.
// Before, that path handed the capture no process and the note blamed the
// platform ("window capture is not available on this platform"), which sent
// agents to drive mode and the focus stealing it exists to avoid.
func TestDesktopBackgroundFrontmostObserveCaptures(t *testing.T) {
	bgFixture(t, true)
	res := runDesktopMode(t, map[string]any{"action": "observe", "mode": "background", "observe": "screenshot", "ocr": "off"})
	if res.IsError {
		t.Fatalf("frontmost observe: %s", res.Content)
	}
	if len(res.Images) != 1 {
		t.Fatalf("frontmost observation images: %d want 1 (the frontmost window)", len(res.Images))
	}
	if !strings.Contains(res.Content, "[background mode: app \"Notes\" (pid 4242)") || !strings.Contains(res.Content, "window captured") {
		t.Errorf("frontmost header: %q", res.Content)
	}
	// Picture coordinates like a named app's capture (button at 110,60 80x20
	// in a 400 pt window with a 200 px picture -> 5,5 40x10).
	if !strings.Contains(res.Content, "center (25,10) 40x10") {
		t.Errorf("element list not in window-picture coordinates: %q", res.Content)
	}
	// The frontmost walk kept the handles: a ref from a frontmost snapshot_ui
	// is actionable without a pointer event.
	snap := runDesktopMode(t, map[string]any{"action": "snapshot_ui", "mode": "background", "ocr": "off"})
	if snap.IsError {
		t.Fatalf("frontmost snapshot_ui: %s", snap.Content)
	}
	var els []desktopElement
	if err := json.Unmarshal([]byte(snap.Content), &els); err != nil || len(els) < 2 {
		t.Fatalf("frontmost snapshot parse: %v %d (%s)", err, len(els), snap.Content)
	}
	button := ""
	for _, m := range els {
		if m.Role == "AXButton" {
			button = m.Ref
		}
	}
	if button == "" {
		t.Fatalf("button ref not found: %s", snap.Content)
	}
	click := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "ref": button, "observe": "none"})
	if click.IsError {
		t.Errorf("click on a frontmost ref: %s", click.Content)
	}
}

// Without Screen Recording the frontmost observation is a list in screen
// coordinates and says why, with the walked process in the header.
func TestDesktopBackgroundFrontmostWithoutScreenRecording(t *testing.T) {
	bgFixture(t, false)
	res := runDesktopMode(t, map[string]any{"action": "observe", "mode": "background", "observe": "screenshot", "ocr": "off"})
	if res.IsError {
		t.Fatalf("frontmost observe without capture: %s", res.Content)
	}
	if len(res.Images) != 0 || !strings.Contains(res.Content, "(pid 4242)") || !strings.Contains(res.Content, "no window capture") || !strings.Contains(res.Content, "Screen Recording not granted") {
		t.Errorf("frontmost observation without capture: images=%d %q", len(res.Images), res.Content)
	}
	if !strings.Contains(res.Content, "center (150,70)") {
		t.Errorf("element list not in screen coordinates without a picture: %q", res.Content)
	}
}

// A frontmost walk that reports no process (a walker without handles, such as
// the JXA fallback): the note names the way out instead of the platform.
func TestDesktopBackgroundFrontmostWithoutProcess(t *testing.T) {
	old := swapDesktopAXHooks(desktopAXHooks{
		Walk: func(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool) {
			if pid != 0 {
				return desktopFrontmostInfo{}, nil, false
			}
			return desktopFrontmostInfo{App: "Notes", Window: "Notes", Elements: []desktopElement{{Role: "AXWindow", X: 100, Y: 50, W: 400, H: 200}}}, nil, true
		},
		GrabWindow: func(pid int, _ string, r screen.Rect, _ int) (stdimage.Image, screen.Rect, error) {
			return stdimage.NewNRGBA(stdimage.Rect(0, 0, 200, 100)), r, nil
		},
	})
	t.Cleanup(func() {
		swapDesktopAXHooks(old)
		setDesktopAXSnapshot(nil, "")
	})
	resetDesktopRefs()
	res := runDesktopMode(t, map[string]any{"action": "observe", "mode": "background", "observe": "screenshot", "ocr": "off"})
	if res.IsError {
		t.Fatalf("frontmost observe without a process: %s", res.Content)
	}
	if len(res.Images) != 0 || !strings.Contains(res.Content, "pass app=<name> to capture a window") || strings.Contains(res.Content, "not available on this platform") {
		t.Errorf("note must name the way out, not the platform: images=%d %q", len(res.Images), res.Content)
	}
}
