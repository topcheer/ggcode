package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestDesktopObserveClassification(t *testing.T) {
	for _, a := range []string{"click", "type", "key_combo", "launch_app", "menu_select", "wait_and_click", "mouse_up"} {
		if !desktopActionChangesState(a) {
			t.Errorf("%s should observe", a)
		}
	}
	for _, a := range []string{"list_windows", "list_apps", "active_app", "display_info", "mouse_position", "snapshot_ui", "find_element", "move", "mouse_down"} {
		if desktopActionChangesState(a) {
			t.Errorf("%s should not observe", a)
		}
	}
	for _, a := range []string{"click", "type", "scroll", "drag", "mouse_down"} {
		if !desktopActionAcceptsRef(a) {
			t.Errorf("%s should accept ref", a)
		}
	}
	for _, a := range []string{"key_combo", "launch_app", "snapshot_ui", "wait_and_click"} {
		if desktopActionAcceptsRef(a) {
			t.Errorf("%s should not accept ref", a)
		}
	}
}

func TestDesktopRefsStoreResolveRenumber(t *testing.T) {
	els := []desktopElement{
		{Role: "AXWindow", Label: "Main"}, // no frame -> no ref
		{Role: "AXButton", Label: "Save", X: 100, Y: 50, W: 40, H: 20, Interactive: true},
		{Role: "AXTextField", Label: "", X: 0, Y: 0, W: 300, H: 24, Interactive: true},
	}
	out := storeDesktopRefs(els)
	if out[0].Ref != "" {
		t.Fatalf("frameless element must not get a ref, got %q", out[0].Ref)
	}
	if out[1].Ref != "@d1" || out[2].Ref != "@d2" {
		t.Fatalf("refs = %q, %q; want @d1, @d2", out[1].Ref, out[2].Ref)
	}
	x, y, ok := resolveDesktopRef("@d1")
	if !ok || x != 120 || y != 60 {
		t.Fatalf("resolve @d1 = (%d,%d,%v), want center (120,60)", x, y, ok)
	}
	// A new snapshot renumbers and drops the old refs.
	storeDesktopRefs([]desktopElement{{Role: "AXButton", Label: "Other", X: 0, Y: 0, W: 10, H: 10}})
	if _, _, ok := resolveDesktopRef("@d2"); ok {
		t.Fatal("@d2 should be gone after a new snapshot")
	}
	if _, _, ok := resolveDesktopRef("@d1"); !ok {
		t.Fatal("@d1 should resolve to the new snapshot's single element")
	}
	if _, _, ok := resolveDesktopRef("@e1"); ok {
		t.Fatal("browser-style refs must not resolve in the desktop registry")
	}
}

func TestRenderDesktopElementsInteractiveFirstAndCap(t *testing.T) {
	var els []desktopElement
	for i := 0; i < 30; i++ {
		els = append(els, desktopElement{Role: "AXStaticText", Label: "note", X: 1, Y: 1, W: 10, H: 10})
	}
	els = append(els, desktopElement{Role: "AXButton", Label: "Save", X: 10, Y: 10, W: 40, H: 20, Interactive: true})
	els = append(els, desktopElement{Role: "AXGroup", Label: "", X: 0, Y: 0, W: 500, H: 500})
	els = storeDesktopRefs(els)
	lines, hidden := renderDesktopElements(els, 10, desktopView{scale: 1})
	if len(lines) != 10 {
		t.Fatalf("got %d lines, want cap 10", len(lines))
	}
	if !strings.HasPrefix(lines[0], "@d31 button") {
		t.Fatalf("interactive element must come first, got %q", lines[0])
	}
	if !strings.Contains(lines[0], `"Save" center (30,20) 40x40`) && !strings.Contains(lines[0], `"Save" center (30,20) 40x20`) {
		t.Fatalf("unexpected line %q", lines[0])
	}
	// 30 static texts + 1 button = 31 ref'd; frameless group has no ref; 10 shown.
	if hidden != 21 {
		t.Fatalf("hidden = %d, want 21", hidden)
	}
	for _, l := range lines {
		if strings.Contains(l, "AXGroup") {
			t.Fatalf("unlabelled non-interactive element should be hidden: %q", l)
		}
	}
}

func TestPickDesktopMatch(t *testing.T) {
	framed := func(x, y, w, h float64) *struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
		W float64 `json:"w"`
		H float64 `json:"h"`
	} {
		return &struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
			W float64 `json:"w"`
			H float64 `json:"h"`
		}{x, y, w, h}
	}
	matches := []desktopMatch{
		{Role: "AXGroup", Frame: framed(0, 0, 800, 600)},
		{Role: "AXButton", Frame: framed(10, 10, 100, 20)},
		{Role: "AXButton", Frame: framed(200, 10, 50, 20)},
		{Role: "AXStaticText"},
	}
	if m, ok := pickDesktopMatch(matches, 0); !ok || m.Frame.W != 50 {
		t.Fatalf("index 0 must pick the smallest framed match, got %+v", m)
	}
	if m, ok := pickDesktopMatch(matches, 1); !ok || m.Frame.W != 800 {
		t.Fatalf("index 1 must pick the first framed match, got %+v", m)
	}
	if m, ok := pickDesktopMatch(matches, 3); !ok || m.Role != "AXButton" || m.Frame.W != 50 {
		t.Fatalf("index 3 must pick the third framed match, got %+v", m)
	}
	if _, ok := pickDesktopMatch(matches, 4); ok {
		t.Fatal("index 4 is out of range")
	}
	if n := countFramed(matches); n != 3 {
		t.Fatalf("countFramed = %d, want 3", n)
	}
}

func TestRenderDesktopSnapshotJSON(t *testing.T) {
	els := []desktopElement{
		{Role: "AXWindow", Label: "Main", Enabled: true, Depth: 1, Path: "/AXWindow"},
		{Role: "AXButton", Label: "Save", X: 100, Y: 50, W: 40, H: 20, Enabled: true, Depth: 2, Path: "/AXWindow/AXButton"},
		{Role: "AXStaticText", Label: "hi", Enabled: true, Depth: 1},
	}
	els = storeDesktopRefs(els)
	out, err := renderDesktopSnapshotJSON(els, true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed []map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	// Historical shape kept: frame is null for frameless, enabled/depth/path present.
	if parsed[0]["frame"] != nil || parsed[0]["enabled"] != true || parsed[0]["path"] != "/AXWindow" {
		t.Fatalf("frameless element shape = %v", parsed[0])
	}
	if parsed[1]["ref"] != "@d1" {
		t.Fatalf("ref = %v", parsed[1]["ref"])
	}
	if _, has := parsed[2]["ref"]; has {
		t.Fatalf("frameless static text must not carry a ref: %v", parsed[2])
	}
	if c := parsed[1]["center"].([]any); c[0] != float64(120) || c[1] != float64(60) {
		t.Fatalf("center = %v, want [120 60]", c)
	}
	if _, has := parsed[0]["ref"]; has {
		t.Fatal("frameless window must not carry a ref")
	}
	if last := parsed[len(parsed)-1]; !strings.Contains(last["label"].(string), "truncated") {
		t.Fatalf("truncation marker missing: %v", last)
	}
	if x, y, ok := resolveDesktopRef("@d1"); !ok || x != 120 || y != 60 {
		t.Fatalf("snapshot refs must be clickable: (%d,%d,%v)", x, y, ok)
	}
}

func TestDesktopObserveParamsClamp(t *testing.T) {
	var p desktopParams
	if err := json.Unmarshal([]byte(`{"action":"click","observe":"bogus","settle_ms":99999,"index":-3}`), &p); err != nil {
		t.Fatal(err)
	}
	clampDesktopDefaults(&p)
	if p.Observe != "auto" || p.SettleMs != 5000 || p.Index != 0 {
		t.Fatalf("clamp = observe %q settle %d index %d", p.Observe, p.SettleMs, p.Index)
	}
}

func TestDesktopObserveSkipsReadOnlyAndErrors(t *testing.T) {
	p := desktopParams{Action: "list_windows", Observe: "auto"}
	res := observeDesktopAfter(context.Background(), p, Result{Content: "w"})
	if res.Content != "w" || len(res.Images) != 0 {
		t.Fatalf("read-only action must not observe: %+v", res)
	}
	p.Action = "click"
	res = observeDesktopAfter(context.Background(), p, Result{Content: "x", IsError: true})
	if res.Content != "x" || len(res.Images) != 0 {
		t.Fatalf("failed action must not observe: %+v", res)
	}
	p.Observe = "none"
	res = observeDesktopAfter(context.Background(), p, Result{Content: "y"})
	if res.Content != "y" || len(res.Images) != 0 {
		t.Fatalf("observe none must not observe: %+v", res)
	}
}

func TestFilterDesktopContainerRoles(t *testing.T) {
	els := []desktopElement{
		{Role: "AXWindow", Label: "Mail", X: 0, Y: 0, W: 1920, H: 979},
		{Role: "AXSplitGroup", X: 0, Y: 0, W: 1920, H: 972},
		{Role: "AXScrollArea", X: 0, Y: 0, W: 226, H: 920},
		{Role: "AXValueIndicator", X: 217, Y: 183, W: 11, H: 196},
		{Role: "AXButton", Label: "Compose", X: 10, Y: 10, W: 80, H: 24, Interactive: true},
	}
	got := filterDesktopContainerRoles(els)
	if len(got) != 1 || got[0].Role != "AXButton" {
		t.Fatalf("containers must be filtered out, got %+v", got)
	}
}
