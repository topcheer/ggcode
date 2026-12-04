//go:build darwin

package tool

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

var desktopRefLineRe = regexp.MustCompile(`(@d\d+)\s+\S+`)

// TestDesktopObserveLive runs the real observation path against the live
// desktop - screenshot at logical scale + the frontmost app's accessibility
// walk - WITHOUT injecting any input. Gated: GGCODE_DESKTOP_E2E=1.
func TestDesktopObserveLive(t *testing.T) {
	if os.Getenv("GGCODE_DESKTOP_E2E") != "1" {
		t.Skip("set GGCODE_DESKTOP_E2E=1 to run against the live desktop")
	}
	p := desktopParams{Action: "click", Observe: "auto", SettleMs: 50, X: 10, Y: 10}
	start := time.Now()
	res := observeDesktopAfter(context.Background(), p, Result{Content: "OK"})
	t.Logf("observe took %s", time.Since(start))
	t.Logf("%s", res.Content)

	if len(res.Images) != 1 {
		t.Fatalf("want 1 screenshot, got %d", len(res.Images))
	}
	w, h, scale, err := desktopPrimaryLogicalSize(context.Background())
	if err != nil {
		t.Fatalf("logical size: %v", err)
	}
	if res.Images[0].Width != w || res.Images[0].Height != h {
		t.Fatalf("screenshot %dx%d is not 1:1 with logical %dx%d (scale %.1f)", res.Images[0].Width, res.Images[0].Height, w, h, scale)
	}
	if !strings.Contains(res.Content, "Frontmost:") {
		t.Fatalf("missing frontmost app in observation:\n%s", res.Content)
	}
	if !desktopRefLineRe.MatchString(res.Content) {
		t.Fatalf("no @d refs in observation:\n%s", res.Content)
	}
	// Refs from the observation must resolve to points inside the display.
	ref := desktopRefLineRe.FindStringSubmatch(res.Content)[1]
	x, y, ok := resolveDesktopRef(ref)
	if !ok || x < 0 || y < 0 || x > w || y > h {
		t.Fatalf("%s resolves to (%d,%d,%v), want a point inside %dx%d", ref, x, y, ok, w, h)
	}

	// snapshot_ui assigns refs the same way.
	snap, err := snapshotUI(context.Background(), 6)
	if err != nil {
		t.Fatalf("snapshot_ui: %v", err)
	}
	if !strings.Contains(snap.Content, `"ref": "@d1"`) {
		t.Fatalf("snapshot_ui output lacks refs:\n%.400s", snap.Content)
	}
	if _, _, ok := resolveDesktopRef("@d1"); !ok {
		t.Fatal("snapshot refs must resolve")
	}

	// Unknown refs fail before any input is injected.
	bad, err := DesktopControlTool{}.Execute(context.Background(), []byte(`{"action":"click","ref":"@d999"}`))
	if err != nil || !bad.IsError || !strings.Contains(bad.Content, "unknown element ref") {
		t.Fatalf("unknown ref must be a soft error, got err=%v res=%+v", err, bad)
	}
	bad, _ = DesktopControlTool{}.Execute(context.Background(), []byte(`{"action":"key_combo","text":"cmd+a","ref":"@d1"}`))
	if !bad.IsError || !strings.Contains(bad.Content, "ref is not supported") {
		t.Fatalf("ref on a non-target action must be rejected: %+v", bad)
	}

	// Real ref -> coordinate plumbing through Execute (mouse move only, no
	// click): the cursor ends up on the element's center.
	if os.Getenv("GGCODE_DESKTOP_E2E_INPUT") == "1" {
		res2, err := DesktopControlTool{}.Execute(context.Background(), []byte(`{"action":"move","ref":"@d1","observe":"none"}`))
		if err != nil || res2.IsError {
			t.Fatalf("move by ref failed: err=%v res=%+v", err, res2)
		}
		pos, err := mousePosition(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		x, y, _ := resolveDesktopRef("@d1")
		// The desktop is live: whoever is using it may move the cursor in the
		// ~1s the Swift move takes, so report rather than assert.
		t.Logf("move by ref @d1 -> target (%d,%d), cursor now %q", x, y, pos.Content)
		if !strings.Contains(pos.Content, fmt.Sprintf("%d", x)) || !strings.Contains(pos.Content, fmt.Sprintf("%d", y)) {
			t.Logf("NOTE: cursor moved after the ref move (live desktop)")
		}
	}
}
