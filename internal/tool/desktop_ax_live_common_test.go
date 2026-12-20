package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// bgLiveGate keeps the live tests off the developer's desktop: they launch
// applications, so they run only when asked for (GGCODE_DESKTOP_LIVE=1, a
// test VM) and with the platform's accessibility permission granted.
func bgLiveGate(t *testing.T) {
	t.Helper()
	if os.Getenv("GGCODE_DESKTOP_LIVE") == "" {
		t.Skip("live desktop control: set GGCODE_DESKTOP_LIVE=1 (on a test desktop, never the user's)")
	}
	if !bgLivePermissionOK() {
		t.Skip("accessibility permission not granted")
	}
}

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

// bgLiveTry executes one desktop_control call without failing the test.
func bgLiveTry(params map[string]any) (Result, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return Result{}, err
	}
	return DesktopControlTool{}.Execute(context.Background(), raw)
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

// bgLiveTextArea finds the document's text field: a named text role first,
// then any element whose accessibility actions include a value (Windows
// documents, GTK4 "text" entries), then any text role.
func bgLiveTextArea(els []desktopElement) (desktopElement, bool) {
	if e, ok := bgLiveFind(els, "AXTextArea"); ok {
		return e, true
	}
	for _, e := range els {
		if slices.Contains(e.Actions, "AXValue") {
			return e, true
		}
	}
	for _, e := range els {
		if e.Role == "AXTextArea" || e.Role == "AXTextField" || e.Role == "AXEdit" || e.Role == "AXDocument" || desktopIsTextRole(e.Role) {
			return e, true
		}
	}
	return desktopElement{}, false
}

// bgLivePress presses a button of an app through accessibility.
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

// bgLiveFrontmostUnchanged fails when the user's frontmost application changed
// between two observations of it.
func bgLiveFrontmostUnchanged(t *testing.T, before, after, what string) {
	t.Helper()
	if before != "" && after != "" && before != after {
		t.Errorf("frontmost app changed from %q to %q during %s", before, after, what)
	}
}
