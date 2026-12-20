//go:build darwin && cgo

package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

// bgLiveRun executes one desktop_control call.
func bgLiveRun(t *testing.T, params map[string]any) Result {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	res, err := DesktopControlTool{}.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("execute %v: %v", params["action"], err)
	}
	return res
}

// bgLiveGate keeps the live tests off the developer's desktop: they launch
// applications, so they run only when asked for (GGCODE_DESKTOP_LIVE=1, a
// test VM) and with Accessibility granted.
func bgLiveGate(t *testing.T) {
	t.Helper()
	if os.Getenv("GGCODE_DESKTOP_LIVE") == "" {
		t.Skip("live desktop control: set GGCODE_DESKTOP_LIVE=1 (on a test desktop, never the user's)")
	}
	if !mac.Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
}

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

// bgLiveSnapshot observes an app in background mode and returns its elements.
func bgLiveSnapshot(t *testing.T, app string) []desktopElement {
	t.Helper()
	res := bgLiveRun(t, map[string]any{"action": "snapshot_ui", "mode": "background", "app": app})
	if res.IsError {
		t.Fatalf("background snapshot of %s: %s", app, res.Content)
	}
	var els []desktopElement
	if err := json.Unmarshal([]byte(res.Content), &els); err != nil {
		t.Fatalf("snapshot parse: %v (%s)", err, res.Content)
	}
	return els
}

// bgLiveFind returns the first element whose role and label match.
func bgLiveFind(els []desktopElement, role string, labels ...string) (desktopElement, bool) {
	for _, e := range els {
		if role != "" && e.Role != role {
			continue
		}
		for _, l := range labels {
			ll := strings.ToLower(l)
			lab := strings.ToLower(strings.TrimSpace(e.Label))
			if lab == ll || strings.Contains(lab, ll) {
				return e, true
			}
		}
	}
	return desktopElement{}, false
}

// bgLiveTextArea finds the document's text area.
func bgLiveTextArea(els []desktopElement) (desktopElement, bool) {
	if e, ok := bgLiveFind(els, "AXTextArea"); ok {
		return e, true
	}
	for _, e := range els {
		if e.Role == "AXTextArea" || e.Role == "AXTextField" {
			return e, true
		}
	}
	return desktopElement{}, false
}

func bgLivePress(t *testing.T, app string, labels ...string) {
	t.Helper()
	els := bgLiveSnapshot(t, app)
	e, ok := bgLiveFind(els, "AXButton", labels...)
	if !ok {
		var have []string
		for _, x := range els {
			if x.Role == "AXButton" {
				have = append(have, fmt.Sprintf("%q", x.Label))
			}
		}
		t.Fatalf("button %v not among %v", labels, have)
	}
	res := bgLiveRun(t, map[string]any{"action": "click", "mode": "background", "app": app, "ref": e.Ref, "observe": "none", "settle_ms": 50})
	if res.IsError {
		t.Fatalf("background press %s: %s", e.Label, res.Content)
	}
	time.Sleep(250 * time.Millisecond)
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
		// bridge: the tool lists values for text fields only).
		if v, idx := bgLiveValueContaining(t, "Calculator", "15"); idx >= 0 {
			t.Logf("display value %q found at element %d (role/label not named Display)", v, idx)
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
	if after := bgLiveFrontmost(t); before != "" && after != "" && after != before {
		t.Errorf("frontmost app changed from %q to %q during background control", before, after)
	}
	t.Logf("Calculator: display=%q frontmost=%q", displayValue(els, "15"), before)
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
		v, verr := snap.Value(i)
		if i < 12 || verr != nil {
			t.Logf("  bridge element %d %s %q value=%q err=%v", i, snap.Result.Elements[i].Role, snap.Result.Elements[i].Label, v, verr)
		}
		if verr == nil && strings.Contains(strings.TrimSpace(v), want) {
			return v, i
		}
	}
	return "", -1
}

func displayValue(els []desktopElement, fallback string) string {
	for _, e := range els {
		if strings.Contains(e.Value, fallback) {
			return e.Value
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
	pid := bgLiveLaunch(t, "TextEdit", doc)
	els := bgLiveSnapshot(t, "TextEdit")
	area, ok := bgLiveTextArea(els)
	if !ok {
		t.Skipf("TextEdit exposes no text area (pid %d, %d elements)", pid, len(els))
	}
	typed := "typed in the background"
	// Path 1: insert into the area by ref (AXSelectedText on the element).
	res := bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "TextEdit", "ref": area.Ref, "text": typed, "observe": "none"})
	if res.IsError {
		t.Fatalf("background type: %s", res.Content)
	}
	els = bgLiveSnapshot(t, "TextEdit")
	area, ok = bgLiveTextArea(els)
	if !ok {
		t.Fatalf("text area gone after typing (%d elements)", len(els))
	}
	t.Logf("TextEdit after type by ref: %s %q value=%q", area.Role, area.Label, area.Value)
	if !strings.Contains(area.Value, typed) {
		// Path 2: focus the area (the app's own focus), then type into the
		// focused element. Log every element value for the diagnosis.
		for i, e := range els {
			if e.Value != "" {
				t.Logf("  element %d %s %q value=%q", i, e.Role, e.Label, e.Value)
			}
		}
		if v, idx := bgLiveValueContaining(t, "TextEdit", typed); idx >= 0 {
			t.Logf("typed text found in element %d: %q (the listed area did not show it)", idx, v)
		}
		res = bgLiveRun(t, map[string]any{"action": "click", "mode": "background", "app": "TextEdit", "ref": area.Ref, "observe": "none", "settle_ms": 50})
		t.Logf("focus click: %s", res.Content)
		res = bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "TextEdit", "text": " again", "observe": "none"})
		t.Logf("type into focused element: %s", res.Content)
		els = bgLiveSnapshot(t, "TextEdit")
		area, _ = bgLiveTextArea(els)
		t.Logf("TextEdit after focus + focused type: value=%q", area.Value)
		if v, idx := bgLiveValueContaining(t, "TextEdit", "again"); idx >= 0 {
			t.Logf("focused-typed text found in element %d: %q", idx, v)
		}
	}
	if !strings.Contains(area.Value, typed) {
		t.Fatalf("document does not contain the typed text: value=%q", area.Value)
	}
	if after := bgLiveFrontmost(t); before != "" && after != "" && after != before {
		t.Errorf("frontmost app changed from %q to %q during background typing", before, after)
	}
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
	if !strings.Contains(res.Content, "window captured") || len(res.Images) != 1 {
		t.Fatalf("background observe: images=%d content=%q", len(res.Images), res.Content)
	}
	t.Logf("observed:\n%s", res.Content)
}
