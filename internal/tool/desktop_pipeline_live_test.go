//go:build darwin

package tool

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func writeLiveImage(path, b64 string) error {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// Live smoke of the whole observation pipeline on the real desktop (needs
// GGCODE_DESKTOP_E2E=1 and Accessibility + Screen Recording permissions).
// It is written against whatever app happens to be frontmost so it does not
// depend on a particular window layout; images go to /tmp/ggcode-desktop-e2e-*.
func TestDesktopPipelineLive(t *testing.T) {
	if os.Getenv("GGCODE_DESKTOP_E2E") != "1" {
		t.Skip("set GGCODE_DESKTOP_E2E=1 for the live desktop test")
	}
	ctx := context.Background()
	tool := DesktopControlTool{}
	run := func(name string, params map[string]any) Result {
		raw, _ := json.Marshal(params)
		res, err := tool.Execute(ctx, raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("[%s] isError=%v\n%s", name, res.IsError, res.Content)
		for i, img := range res.Images {
			if img.Base64 == "" {
				continue
			}
			path := "/tmp/ggcode-desktop-e2e-" + name + "." + strings.TrimPrefix(img.MIME, "image/")
			if err := writeLiveImage(path, img.Base64); err != nil {
				t.Fatalf("%s: save image: %v", name, err)
			}
			t.Logf("[%s] image %d: %s %dx%d -> %s", name, i, img.MIME, img.Width, img.Height, path)
		}
		return res
	}

	// 1. Observe: annotated image + element list in image coordinates.
	res := run("observe", map[string]any{"action": "observe", "settle_ms": 100, "capture": "display"})
	if res.IsError || len(res.Images) != 1 || !strings.Contains(res.Content, "Capture: primary display") {
		t.Fatalf("observe: %+v", res)
	}
	if !strings.Contains(res.Content, "Elements (IMAGE coordinates") && !strings.Contains(res.Content, "Element list unavailable") {
		t.Fatalf("observe must carry an element list or say why not: %s", res.Content)
	}

	// 2. Window capture + stable settle.
	res = run("window", map[string]any{"action": "observe", "capture": "window", "settle_mode": "stable", "settle_ms": 3000})
	if res.IsError {
		t.Fatalf("window capture: %s", res.Content)
	}

	// 3. Downscaled image with OCR forced on; 4. plain png without annotation.
	res = run("scaled", map[string]any{"action": "observe", "observe_max_width": 960, "settle_ms": 100, "ocr": "on"})
	if res.IsError || len(res.Images) != 1 || res.Images[0].Width > 960 {
		t.Fatalf("downscaled observation: %+v", res.Images)
	}
	if !strings.Contains(res.Content, "screen = image pixel x 0.50") {
		t.Fatalf("downscaled header must state the scale: %s", res.Content)
	}
	run("plain", map[string]any{"action": "observe", "annotate": false, "observe_format": "png", "settle_ms": 50})

	// 5. Menu enumeration (Finder's File menu) without opening it.
	res = run("menu", map[string]any{"action": "menu_items", "text": "File", "app": "Finder"})
	if res.IsError || !strings.Contains(res.Content, "New Finder Window") {
		t.Fatalf("menu_items did not list Finder's File menu")
	}

	// 6. Open a menu of the FRONTMOST app (whatever it is) and read its items
	// from the observation; then close it with Escape.
	var menus []string
	if res := run("menunames", map[string]any{"action": "menu_items", "text": "NoSuchMenu"}); strings.Contains(res.Content, "Menu bar: ") {
		menus = strings.Split(strings.TrimSpace(strings.Split(res.Content, "Menu bar: ")[1]), " | ")
	}
	target := "Apple"
	for _, m := range menus {
		if m != "Apple" && m != "" {
			target = m
			break
		}
	}
	res = run("menuopen", map[string]any{"action": "menu_items", "text": target, "open": true, "settle_ms": 500})
	if res.IsError || !strings.Contains(res.Content, "menuitem") {
		t.Fatalf("opened menu should be observed with menuitem refs: %s", res.Content)
	}
	run("menuclose", map[string]any{"action": "key_press", "text": "escape", "settle_ms": 300, "observe": "screenshot"})

	// 7. wait_for: a label that is on screen must appear; the same label with
	// state=disappear must time out and name the element that is still there.
	info, err := desktopFrontmostElements(ctx, 6)
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	label := ""
	for _, e := range info.Elements {
		if e.hasFrame() && e.Label != "" && len(e.Label) < 40 && !strings.Contains(e.Label, "\n") {
			label = e.Label
			break
		}
	}
	if label == "" {
		t.Skip("no labelled framed element on screen to wait for")
	}
	res = run("wait", map[string]any{"action": "wait_for", "text": label, "timeout_ms": 15000, "observe": "none"})
	if res.IsError || !strings.Contains(res.Content, "until text") {
		t.Fatalf("wait_for %q should succeed: %s", label, res.Content)
	}
	res = run("waitgone", map[string]any{"action": "wait_for", "text": label, "state": "disappear", "timeout_ms": 1000, "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "Still present") {
		t.Fatalf("wait_for disappear of a present element must time out: %s", res.Content)
	}

	// 8. Risky gates.
	res = run("risky", map[string]any{"action": "key_combo", "text": "Command + Q"})
	if !res.IsError || !strings.Contains(res.Content, "confirm_risky") {
		t.Fatalf("risky gate did not trigger: %+v", res)
	}
	res = run("risky2", map[string]any{"action": "close_window"})
	if !res.IsError || !strings.Contains(res.Content, "confirm_risky") {
		t.Fatalf("close_window gate did not trigger: %+v", res)
	}

	// 9. wait_for without text/window is an error.
	if res, err := tool.Execute(ctx, json.RawMessage(`{"action":"wait_for","timeout_ms":500}`)); err == nil || res.IsError {
		t.Fatalf("wait_for without text/window must return an error, got %v / %q", err, res.Content)
	}

	// 10. Batch: two moves, one observation at the end; a bad ref stops it.
	res = run("batch", map[string]any{"action": "batch", "settle_ms": 100, "actions": []map[string]any{
		{"action": "move", "x": 400, "y": 400},
		{"action": "move", "x": 420, "y": 420},
	}})
	if res.IsError || !strings.Contains(res.Content, "1. move (400,400)") || !strings.Contains(res.Content, "2. move (420,420)") || len(res.Images) != 1 {
		t.Fatalf("batch transcript unexpected: %s", res.Content)
	}
	res = run("batchfail", map[string]any{"action": "batch", "actions": []map[string]any{
		{"action": "move", "x": 1, "y": 1},
		{"action": "click", "ref": "@d999"},
	}})
	if !res.IsError || !strings.Contains(res.Content, "unknown element ref") || len(res.Images) != 0 {
		t.Fatalf("batch should stop on the bad ref without observing: %+v", res)
	}
}
