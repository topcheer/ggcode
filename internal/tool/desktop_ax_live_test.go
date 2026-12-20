//go:build darwin && cgo

package tool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

func bgLivePermissionOK() bool { return mac.Permissions().Accessibility }

// bgLiveFrontmost is the user's frontmost application (must not change).
func bgLiveFrontmost(t *testing.T) string {
	t.Helper()
	info, err := mac.FocusedApp()
	if err != nil {
		t.Logf("frontmost app unavailable: %v", err)
		return ""
	}
	return info.Name
}

// bgLiveLaunch opens an application without activating it and waits for it.
func bgLiveLaunch(t *testing.T, app string, args ...string) int {
	t.Helper()
	cmdArgs := append([]string{"-g", "-a", app}, args...)
	if out, err := exec.Command("open", cmdArgs...).CombinedOutput(); err != nil {
		t.Fatalf("open %s: %v %s", app, err, out)
	}
	for i := 0; i < 40; i++ {
		if pid := mac.FindPID(app); pid > 0 {
			time.Sleep(1500 * time.Millisecond) // let the window come up
			return pid
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Skipf("%s did not start", app)
	return 0
}

// bgLiveValueContaining reads every element value of an app through the
// bridge and returns the first containing want (-1 when none).
func bgLiveValueContaining(t *testing.T, app, want string) (string, int) {
	t.Helper()
	pid := mac.FindPID(app)
	if pid <= 0 {
		return "", -1
	}
	snap, err := mac.AXTreeSnapshot(pid, mac.AXOptions{MaxDepth: 14, MaxNodes: 4000, ChildCap: 60, Budget: 2 * time.Second})
	if err != nil {
		t.Logf("bridge walk of %s: %v", app, err)
		return "", -1
	}
	defer snap.Close()
	for i := range snap.Result.Elements {
		if v, verr := snap.Value(i); verr == nil && strings.Contains(strings.TrimSpace(v), want) {
			return v, i
		}
	}
	return "", -1
}

// TestDesktopBackgroundLiveCalculator drives Calculator's buttons entirely
// through accessibility while another app stays frontmost, and reads the
// result back from the display.
func TestDesktopBackgroundLiveCalculator(t *testing.T) {
	bgLiveGate(t)
	before := bgLiveFrontmost(t)
	bgLiveLaunch(t, "Calculator")
	if after := bgLiveFrontmost(t); before != "" && after != "" && before != after && after == "Calculator" {
		t.Fatalf("launching Calculator in the background made it frontmost (was %q)", before)
	}
	bgLivePress(t, "Calculator", "Clear", "AC", "C")
	bgLivePress(t, "Calculator", "1", "One")
	bgLivePress(t, "Calculator", "2", "Two")
	bgLivePress(t, "Calculator", "+", "Add", "Plus")
	bgLivePress(t, "Calculator", "3", "Three")
	bgLivePress(t, "Calculator", "=", "Equals")
	els := bgLiveSnapshot(t, "Calculator")
	display, ok := bgLiveFind(els, "", "Display", "Main Display", "Calculator Display")
	if ok && strings.TrimSpace(display.Value) != "15" {
		ok = false
	}
	if !ok {
		// Fall back to any element whose value reads 15 (read through the
		// bridge; the display is an unnamed static text whose label carries
		// its value).
		if v, idx := bgLiveValueContaining(t, "Calculator", "15"); idx >= 0 {
			t.Logf("display value %q found at element %d", v, idx)
			ok = true
		}
	}
	if !ok {
		var seen []string
		for _, e := range els {
			seen = append(seen, e.Role+":"+e.Label)
		}
		t.Fatalf("display does not show 15; elements: %v", seen)
	}
	bgLiveFrontmostUnchanged(t, before, bgLiveFrontmost(t), "Calculator control")
	t.Logf("Calculator: display=%q frontmost=%q", displayValue(els, "15"), before)
}

func displayValue(els []desktopElement, fallback string) string {
	for _, e := range els {
		if strings.Contains(e.Value, fallback) || strings.Contains(e.Label, fallback) {
			return e.Value + e.Label
		}
	}
	return fallback + " (read through the bridge)"
}

// TestDesktopBackgroundLiveTextEdit types into a TextEdit document through
// accessibility and reads the text back, with the user's app left alone.
func TestDesktopBackgroundLiveTextEdit(t *testing.T) {
	bgLiveGate(t)
	before := bgLiveFrontmost(t)
	doc := filepath.Join(t.TempDir(), "bg-control.txt")
	if err := os.WriteFile(doc, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	bgLiveLaunch(t, "TextEdit", doc)
	els := bgLiveSnapshot(t, "TextEdit")
	area, ok := bgLiveTextArea(els)
	if !ok {
		t.Skipf("TextEdit exposes no text area (%d elements)", len(els))
	}
	typed := " in the background"
	// Deterministic content first (TextEdit restores unsaved documents too):
	// a replace, then the insert must append to exactly that.
	res := bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "TextEdit", "ref": area.Ref, "text": "typed", "clear_first": true, "observe": "none"})
	if res.IsError {
		t.Fatalf("background type (clear_first): %s", res.Content)
	}
	res = bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "TextEdit", "ref": area.Ref, "text": typed, "observe": "none"})
	if res.IsError {
		t.Fatalf("background type: %s", res.Content)
	}
	els = bgLiveSnapshot(t, "TextEdit")
	area, ok = bgLiveTextArea(els)
	if !ok {
		t.Fatalf("text area gone after typing (%d elements)", len(els))
	}
	t.Logf("TextEdit after type by ref: %s %q value=%q", area.Role, area.Label, area.Value)
	if strings.TrimSpace(area.Value) != "typed"+typed {
		if v, idx := bgLiveValueContaining(t, "TextEdit", typed); idx >= 0 {
			t.Fatalf("the document holds the text (element %d: %q) but the listed area does not: value=%q", idx, v, area.Value)
		}
		t.Fatalf("insert did not append to the replaced content: value=%q", area.Value)
	}
	// clear_first replaces the whole content.
	res = bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "TextEdit", "ref": area.Ref, "text": "replaced", "clear_first": true, "observe": "none"})
	if res.IsError {
		t.Fatalf("clear_first type: %s", res.Content)
	}
	els = bgLiveSnapshot(t, "TextEdit")
	if area, _ = bgLiveTextArea(els); strings.TrimSpace(area.Value) != "replaced" {
		t.Fatalf("clear_first did not replace the content: value=%q", area.Value)
	}
	bgLiveFrontmostUnchanged(t, before, bgLiveFrontmost(t), "TextEdit typing")
	t.Logf("TextEdit: value=%q frontmost=%q", area.Value, before)
}

// TestDesktopBackgroundLiveObserveWithPicture checks the window capture of a
// background app: the observation carries one picture of that app's window
// (never the display) and the element list in the picture's coordinates.
func TestDesktopBackgroundLiveObserveWithPicture(t *testing.T) {
	bgLiveGate(t)
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	bgLiveLaunch(t, "Calculator")
	res := bgLiveRun(t, map[string]any{"action": "observe", "mode": "background", "app": "Calculator", "settle_ms": 50, "ocr": "off"})
	if res.IsError {
		t.Fatalf("background observe: %s", res.Content)
	}
	if !strings.Contains(res.Content, "window captured") || !strings.Contains(res.Content, "Capture: background window - origin (") || len(res.Images) != 1 {
		t.Fatalf("background observe: images=%d content=%q", len(res.Images), res.Content)
	}
	t.Logf("observed (%dx%d):\n%s", res.Images[0].Width, res.Images[0].Height, res.Content)
}
