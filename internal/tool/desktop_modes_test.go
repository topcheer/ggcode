package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func runDesktopMode(t *testing.T, params map[string]any) Result {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	res, err := DesktopControlTool{}.Execute(context.Background(), raw)
	if err != nil {
		if strings.Contains(err.Error(), "executable file not found") {
			// A CI runner without the platform tool (xdotool on Linux): the
			// action got past the mode gate, which is what these tests check.
			t.Skipf("platform tool missing: %v", err)
		}
		t.Fatalf("Execute: %v", err)
	}
	return res
}

func TestDesktopGuideModeDescribesInsteadOfActing(t *testing.T) {
	res := runDesktopMode(t, map[string]any{"action": "click", "x": 100, "y": 200, "mode": "guide"})
	if res.IsError {
		t.Fatalf("guide click: %s", res.Content)
	}
	if !strings.HasPrefix(res.Content, "guide mode: click not executed") {
		t.Errorf("guide click content: %q", res.Content)
	}
	if !strings.Contains(res.Content, "planned") || !strings.Contains(res.Content, "gate:") {
		t.Errorf("guide click must describe the plan and the gate verdict: %q", res.Content)
	}
	if len(res.Images) != 0 {
		t.Errorf("guide click captured %d image(s)", len(res.Images))
	}
	// Every input-posting action is blocked the same way.
	for _, action := range []string{"type", "key_combo", "drag", "scroll", "launch_app", "close_window", "mouse_down", "release_all", "menu_select"} {
		res := runDesktopMode(t, map[string]any{"action": action, "text": "a", "mode": "guide"})
		if res.IsError || !strings.HasPrefix(res.Content, "guide mode: "+action+" not executed") {
			t.Errorf("guide %s: %q", action, res.Content)
		}
	}
	// Opening a menu is acting; listing one is not.
	res = runDesktopMode(t, map[string]any{"action": "menu_items", "open": true, "mode": "guide"})
	if !strings.HasPrefix(res.Content, "guide mode: menu_items not executed") {
		t.Errorf("guide menu_items open=true: %q", res.Content)
	}
}

func TestDesktopGuideModeKeepsReadOnlyActions(t *testing.T) {
	res := runDesktopMode(t, map[string]any{"action": "mouse_position", "mode": "guide"})
	if res.IsError {
		t.Fatalf("guide mouse_position: %s", res.Content)
	}
	if strings.HasPrefix(res.Content, "guide mode:") {
		t.Errorf("guide blocked a read-only action: %q", res.Content)
	}
	// A batch in guide mode runs its read-only items and describes the rest
	// (observe none: the unit test must not capture the real desktop).
	res = runDesktopMode(t, map[string]any{
		"action": "batch", "mode": "guide", "observe": "none",
		"actions": []map[string]any{{"action": "click", "x": 1, "y": 2}, {"action": "mouse_position"}},
	})
	if res.IsError {
		t.Fatalf("guide batch: %s", res.Content)
	}
	if !strings.Contains(res.Content, "1. click (1,2): guide mode: click not executed") {
		t.Errorf("guide batch item 1 not described: %q", res.Content)
	}
	if !strings.Contains(res.Content, "2. mouse_position:") || strings.Contains(res.Content, "2. mouse_position: guide mode") {
		t.Errorf("guide batch read-only item not run: %q", res.Content)
	}
}

func TestDesktopBackgroundModeObservesWithoutCapture(t *testing.T) {
	// The display is never captured in background mode: at most the walked
	// app's window is, the frontmost app's included when Screen Recording is
	// granted on this machine, and the note says so when a picture came.
	check := func(observe string) {
		t.Helper()
		p := desktopParams{Action: "click", Observe: observe, Mode: "background", SettleMs: 1}
		res := observeDesktopAfter(context.Background(), p, Result{Content: "OK"})
		if !strings.Contains(res.Content, "[background mode:") {
			t.Errorf("background note missing: %q", res.Content)
		}
		if len(res.Images) > 1 {
			t.Fatalf("background observation attached %d images; at most the app's window", len(res.Images))
		}
		if len(res.Images) == 1 && !strings.Contains(res.Content, "window captured without raising it") {
			t.Fatalf("background image is not a window capture: %q", res.Content)
		}
		if len(res.Images) == 0 && !strings.Contains(res.Content, "no window capture") {
			t.Errorf("background observation without a picture does not say so: %q", res.Content)
		}
	}
	check("auto")
	// Even observe=screenshot (image only) yields the element list (and at
	// most the target window), since the display is never captured in
	// background mode.
	check("screenshot")
	// Background never arms the ring or the pixel probes for the settle:
	// a stable settle is a fixed short wait there.
	start := time.Now()
	settleStable(context.Background(), desktopParams{Mode: "background"}, 5*time.Second)
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("background stable settle waited %v (must not poll probes for 5s)", waited)
	}
}

func TestDesktopModeValidationAndDefault(t *testing.T) {
	res := runDesktopMode(t, map[string]any{"action": "mouse_position", "mode": "bg"})
	if !res.IsError || !strings.Contains(res.Content, `mode "bg" is not one of background, drive, guide`) {
		t.Errorf("unknown mode: %+v", res)
	}
	p := desktopParams{Action: "mouse_position"}
	clampDesktopDefaults(&p)
	if p.Mode != "background" {
		t.Errorf("default mode: %q want background (real input is the explicit mode=drive fallback)", p.Mode)
	}
	// An unknown mode is rejected before any clamping, never silently
	// turned into drive (a typo must not turn a look-only run into acting).
	res = runDesktopMode(t, map[string]any{"action": "mouse_position", "mode": "GUIDE"})
	if !res.IsError {
		t.Errorf("mode GUIDE: accepted as %q", res.Content)
	}
}
