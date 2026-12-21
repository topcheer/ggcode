package tool

import (
	"encoding/json"
	"errors"
	stdimage "image"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// fakeAX is a retained-walk stand-in: it records what a background action did
// to which element.
type fakeAX struct {
	pid        int
	pressErr   map[int]error
	pressed    []int
	focused    []int
	inserted   map[int]string
	values     map[int]string
	confirmed  []int
	scrolled   []int
	focusedIdx int
	focusedIn  string
	focusedVal string
	closed     int
}

func newFakeAX(pid int) *fakeAX {
	return &fakeAX{pid: pid, pressErr: map[int]error{}, inserted: map[int]string{}, values: map[int]string{}, focusedIdx: -1}
}

func (f *fakeAX) Press(i int) error {
	if err := f.pressErr[i]; err != nil {
		return err
	}
	f.pressed = append(f.pressed, i)
	return nil
}
func (f *fakeAX) SetValue(i int, v string) error { f.values[i] = v; return nil }
func (f *fakeAX) Value(i int) (string, error)    { return f.values[i], nil }
func (f *fakeAX) InsertText(i int, t string) error {
	f.inserted[i] = f.inserted[i] + t
	return nil
}
func (f *fakeAX) SetFocused(i int, on bool) error {
	if on {
		f.focused = append(f.focused, i)
		f.focusedIdx = i
	}
	return nil
}
func (f *fakeAX) Confirm(i int) error { f.confirmed = append(f.confirmed, i); return nil }
func (f *fakeAX) ScrollToVisible(i int) error {
	f.scrolled = append(f.scrolled, i)
	return nil
}
func (f *fakeAX) FocusedIndex() int                { return f.focusedIdx }
func (f *fakeAX) FocusedInsertText(t string) error { f.focusedIn += t; return nil }
func (f *fakeAX) FocusedSetValue(v string) error   { f.focusedVal = v; return nil }
func (f *fakeAX) PID() int                         { return f.pid }
func (f *fakeAX) Close()                           { f.closed++ }

// bgFixture installs a fake walk of app "Notes" (pid 4242) with a window, a
// button and a text field, and returns the snapshot plus the element indices.
func bgFixture(t *testing.T, grabOK bool) *fakeAX {
	t.Helper()
	return bgFixtureEls(t, bgGrab{
		ok: grabOK,
		els: []desktopElement{
			{Role: "AXWindow", X: 100, Y: 50, W: 400, H: 200, AX: 0},
			{Role: "AXButton", Label: "Save", X: 110, Y: 60, W: 80, H: 20, Interactive: true, Actions: []string{"AXPress"}, AX: 1},
			{Role: "AXTextField", Label: "Query", X: 110, Y: 90, W: 200, H: 20, Interactive: true, AX: 2},
		},
	})
}

// bgGrab shapes the fake capture: els is what the walk reports, ok whether the
// capture succeeds, frame what it says it captured (zero = it cannot tell).
type bgGrab struct {
	ok    bool
	els   []desktopElement
	frame screen.Rect
}

func bgFixtureEls(t *testing.T, g bgGrab) *fakeAX {
	t.Helper()
	snap := newFakeAX(4242)
	els := g.els
	old := swapDesktopAXHooks(desktopAXHooks{
		Walk: func(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool) {
			if pid != 4242 && pid != 0 { // 0 = the frontmost walk, the same app here
				return desktopFrontmostInfo{}, nil, false
			}
			out := append([]desktopElement{}, els...)
			for i := range out { // like the darwin walk: text roles read their value back
				if desktopIsTextRole(out[i].Role) {
					out[i].Value, _ = snap.Value(i)
				}
			}
			return desktopFrontmostInfo{App: "Notes", Window: "Notes", Elements: out}, snap, true
		},
		FindPID: func(q string) int {
			if q == "Notes" {
				return 4242
			}
			return 0
		},
		GrabWindow: func(pid int, title string, r screen.Rect, maxEdge int) (stdimage.Image, screen.Rect, error) {
			if !g.ok {
				return nil, screen.Rect{}, errors.New("Screen Recording not granted")
			}
			if g.frame.W > 0 {
				return stdimage.NewNRGBA(stdimage.Rect(0, 0, 200, 100)), g.frame, nil
			}
			return stdimage.NewNRGBA(stdimage.Rect(0, 0, 200, 100)), r, nil
		},
	})
	t.Cleanup(func() {
		swapDesktopAXHooks(old)
		setDesktopAXSnapshot(nil, "")
	})
	resetDesktopRefs()
	return snap
}

// bgObserve takes a background snapshot of the fixture and returns the refs
// of the button and the field.
func bgObserve(t *testing.T) (button, field string) {
	t.Helper()
	res := runDesktopMode(t, map[string]any{"action": "snapshot_ui", "mode": "background", "app": "Notes"})
	if res.IsError {
		t.Fatalf("background snapshot_ui: %s", res.Content)
	}
	var els []desktopElement
	if err := json.Unmarshal([]byte(res.Content), &els); err != nil || len(els) < 2 {
		t.Fatalf("background snapshot parse: %v %d (%s)", err, len(els), res.Content)
	}
	for _, m := range els {
		switch m.Role {
		case "AXButton":
			button = m.Ref
		case "AXTextField":
			field = m.Ref
		}
	}
	if button == "" || field == "" {
		t.Fatalf("refs not found: %s", res.Content)
	}
	return button, field
}

func TestDesktopShortActions(t *testing.T) {
	got := desktopShortActions([]string{"AXPress", "AXShowMenu", "name:move previous\ntarget:0x0\nselector:(null)", "AXPress", "AXIncrement", "AXDecrement", "AXCancel", "AXDelete"})
	if got != "press,showmenu,name:move previous,increment,decrement,cancel,+1 more" {
		t.Errorf("short actions: %q", got)
	}
	if desktopShortActions(nil) != "" {
		t.Errorf("no actions must render empty")
	}
}

func TestDesktopSnapshotListsValuesAndActions(t *testing.T) {
	snap := bgFixture(t, false)
	snap.values[2] = "already typed" // the walk reads the field's content back
	res := runDesktopMode(t, map[string]any{"action": "snapshot_ui", "mode": "background", "app": "Notes"})
	if res.IsError {
		t.Fatalf("background snapshot_ui: %s", res.Content)
	}
	if !strings.Contains(res.Content, `"value": "already typed"`) || !strings.Contains(res.Content, `"actions": [`) || !strings.Contains(res.Content, `"AXPress"`) {
		t.Errorf("snapshot lacks the field value or the actions: %s", res.Content)
	}
	// find_element reports the same for its matches.
	res = runDesktopMode(t, map[string]any{"action": "find_element", "mode": "background", "app": "Notes", "text": "Query"})
	if res.IsError || !strings.Contains(res.Content, `"value": "already typed"`) {
		t.Errorf("find_element lacks the field value: %s", res.Content)
	}
}

func TestDesktopBackgroundActsOnElements(t *testing.T) {
	snap := bgFixture(t, false)
	button, field := bgObserve(t)

	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": button, "observe": "none"})
	if res.IsError {
		t.Fatalf("background click: %s", res.Content)
	}
	if len(snap.pressed) != 1 || snap.pressed[0] != 1 {
		t.Errorf("press went to %v want [1]", snap.pressed)
	}
	if !strings.Contains(res.Content, "pressed "+button+" through accessibility") {
		t.Errorf("click result: %q", res.Content)
	}

	res = runDesktopMode(t, map[string]any{"action": "type", "mode": "background", "app": "Notes", "ref": field, "text": "hello world", "observe": "none"})
	if res.IsError {
		t.Fatalf("background type: %s", res.Content)
	}
	if snap.inserted[2] != "hello world" {
		t.Errorf("inserted text: %q", snap.inserted[2])
	}
	if strings.Contains(res.Content, "hello world") || !strings.Contains(res.Content, "11 chars, not echoed") {
		t.Errorf("typed text leaked or count missing: %q", res.Content)
	}
	res = runDesktopMode(t, map[string]any{"action": "type", "mode": "background", "app": "Notes", "ref": field, "text": "replaced", "clear_first": true, "observe": "none"})
	if res.IsError || snap.values[2] != "replaced" {
		t.Errorf("clear_first type: err=%v values=%v (%s)", res.IsError, snap.values, res.Content)
	}
	// Without a ref the text goes to the app's own focused element.
	res = runDesktopMode(t, map[string]any{"action": "type", "mode": "background", "app": "Notes", "text": "loose", "observe": "none"})
	if res.IsError || snap.focusedIn != "loose" {
		t.Errorf("focused type: err=%v focusedIn=%q", res.IsError, snap.focusedIn)
	}
	// Return on a field confirms it; any other keystroke is refused with
	// the reason stated.
	res = runDesktopMode(t, map[string]any{"action": "key_press", "mode": "background", "app": "Notes", "ref": field, "text": "return", "observe": "none"})
	if res.IsError || len(snap.confirmed) != 1 || snap.confirmed[0] != 2 {
		t.Errorf("return confirm: err=%v confirmed=%v (%s)", res.IsError, snap.confirmed, res.Content)
	}
	res = runDesktopMode(t, map[string]any{"action": "key_press", "mode": "background", "app": "Notes", "text": "cmd+c", "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "keystrokes go to the frontmost app") {
		t.Errorf("cmd+c in background: %q", res.Content)
	}
	res = runDesktopMode(t, map[string]any{"action": "scroll", "mode": "background", "app": "Notes", "ref": button, "observe": "none"})
	if res.IsError || len(snap.scrolled) != 1 {
		t.Errorf("scroll into view: err=%v scrolled=%v", res.IsError, snap.scrolled)
	}
}

func TestDesktopBackgroundRefusesDisturbingActions(t *testing.T) {
	snap := bgFixture(t, false)
	button, _ := bgObserve(t)
	for _, action := range []string{"move", "drag", "mouse_down", "focus_window", "close_window", "minimize_window", "double_click", "hold_key"} {
		res := runDesktopMode(t, map[string]any{"action": action, "mode": "background", "app": "Notes", "ref": button, "x": 1, "y": 2, "to_x": 3, "to_y": 4, "text": "Save", "observe": "none"})
		if !res.IsError || !strings.Contains(res.Content, "background mode") && !strings.Contains(res.Content, "keystrokes") && !strings.Contains(res.Content, "synthesizes") {
			t.Errorf("%s in background mode: %q", action, res.Content)
		}
	}
	// Letting go of a button is the way out of a hold started in drive mode:
	// it moves nothing, so background mode keeps it.
	resetDesktopHeld(t) // nothing held: the release posts no event
	rel := runDesktopMode(t, map[string]any{"action": "release_all", "mode": "background", "app": "Notes", "observe": "none"})
	if rel.IsError || strings.Contains(rel.Content, "background mode") {
		t.Errorf("release_all must stay available in background mode: %q", rel.Content)
	}
	if len(snap.pressed) != 0 {
		t.Errorf("a refused action pressed something: %v", snap.pressed)
	}
	// A click with neither a ref nor coordinates has nothing to act on.
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "pass ref=") {
		t.Errorf("click without ref or coordinates: %q", res.Content)
	}
	res = runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": "@d999999", "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "unknown element ref") {
		t.Errorf("unknown ref: %q", res.Content)
	}
}

func TestDesktopBackgroundClickFocusesTextField(t *testing.T) {
	snap := bgFixture(t, false)
	_, field := bgObserve(t)
	// A field has no press: the click gives it the app's focus instead.
	snap.pressErr[2] = errors.New("press: the element supports no such action (AXError -25206)")
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": field, "observe": "none"})
	if res.IsError || len(snap.focused) != 1 || snap.focused[0] != 2 {
		t.Fatalf("field click: err=%v focused=%v (%s)", res.IsError, snap.focused, res.Content)
	}
	if !strings.Contains(res.Content, "focused "+field+" through accessibility") {
		t.Errorf("field click result: %q", res.Content)
	}
}

func TestDesktopBackgroundObservesTargetWindow(t *testing.T) {
	bgFixture(t, true)
	button, _ := bgObserve(t)
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": button, "settle_ms": 1, "ocr": "off"})
	if res.IsError {
		t.Fatalf("background click with observation: %s", res.Content)
	}
	if len(res.Images) != 1 {
		t.Fatalf("background observation images: %d want 1 (the target window)", len(res.Images))
	}
	if !strings.Contains(res.Content, "[background mode: app \"Notes\" (pid 4242)") || !strings.Contains(res.Content, "window captured") {
		t.Errorf("background header: %q", res.Content)
	}
	// The window is 400 pt wide, the picture 200 px: element coordinates are
	// rendered in the picture's space (button at 110,60 80x20 -> 5,5 40x10).
	if !strings.Contains(res.Content, "center (25,10) 40x10") {
		t.Errorf("element list not in window-picture coordinates: %q", res.Content)
	}
	if !strings.Contains(res.Content, "ax:press") {
		t.Errorf("element actions not shown: %q", res.Content)
	}
	// Without Screen Recording the observation is a list and says so.
	bgFixture(t, false)
	button, _ = bgObserve(t)
	res = runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": button, "settle_ms": 1, "ocr": "off"})
	if res.IsError || len(res.Images) != 0 || !strings.Contains(res.Content, "no window capture") || !strings.Contains(res.Content, "Screen Recording not granted") {
		t.Errorf("background observation without capture: err=%v images=%d %q", res.IsError, len(res.Images), res.Content)
	}
	// SCREEN coordinates when there is no picture.
	if !strings.Contains(res.Content, "center (150,70)") {
		t.Errorf("element list not in screen coordinates without a picture: %q", res.Content)
	}
}

// bgNoWindow is the fixture walk without its window: apps such as Finder
// with no open window expose no AXWindow to frame a picture.
func bgNoWindow() []desktopElement {
	return []desktopElement{
		{Role: "AXButton", Label: "Save", X: 110, Y: 60, W: 80, H: 20, Interactive: true, Actions: []string{"AXPress"}, AX: 1},
		{Role: "AXTextField", Label: "Query", X: 110, Y: 90, W: 200, H: 20, Interactive: true, AX: 2},
	}
}

func TestDesktopBackgroundFrameFromCapture(t *testing.T) {
	// The walk reports no window but the capture knows what it grabbed: its
	// frame maps the list into picture coordinates.
	bgFixtureEls(t, bgGrab{ok: true, els: bgNoWindow(), frame: screen.Rect{X: 100, Y: 50, W: 400, H: 200}})
	button, _ := bgObserve(t)
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": button, "settle_ms": 1, "ocr": "off"})
	if res.IsError || len(res.Images) != 1 {
		t.Fatalf("frame from capture: err=%v images=%d %q", res.IsError, len(res.Images), res.Content)
	}
	for _, want := range []string{"Capture: background window - origin (100,50) 400x200 logical", "element coordinates are PICTURE pixels", "center (25,10) 40x10"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("frame from capture lacks %q:\n%s", want, res.Content)
		}
	}
}

func TestDesktopBackgroundFrameUnknown(t *testing.T) {
	// Neither the walk nor the capture can tell the frame: the picture is for
	// reading only and the list stays in screen coordinates, labelled so.
	bgFixtureEls(t, bgGrab{ok: true, els: bgNoWindow()})
	button, _ := bgObserve(t)
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": button, "settle_ms": 1, "ocr": "off"})
	if res.IsError || len(res.Images) != 1 {
		t.Fatalf("frame unknown: err=%v images=%d %q", res.IsError, len(res.Images), res.Content)
	}
	for _, want := range []string{"frame not reported", "neither the walk nor the capture reported its frame", "Elements (SCREEN coordinates", "center (150,70)"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("frame unknown lacks %q:\n%s", want, res.Content)
		}
	}
	for _, unwanted := range []string{"0x0 logical", "PICTURE pixels"} {
		if strings.Contains(res.Content, unwanted) {
			t.Errorf("frame unknown must not claim %q:\n%s", unwanted, res.Content)
		}
	}
}

func TestDesktopBackgroundPressesByCoordinateAndText(t *testing.T) {
	// A coordinate or a text names an element as well as a ref does: the walk
	// is taken afresh, the element found in it, and pressed through
	// accessibility - a coordinate-driven loop needs no real input for it.
	snap := bgFixture(t, false)
	res := runDesktopMode(t, map[string]any{"action": "click", "app": "Notes", "x": 150, "y": 70, "observe": "none"})
	if res.IsError || !strings.Contains(res.Content, "pressed @d") || !strings.Contains(res.Content, "button \"Save\"") {
		t.Errorf("coordinate click: %+v", res)
	}
	if len(snap.pressed) != 1 || snap.pressed[0] != 1 {
		t.Errorf("coordinate click pressed %v, want [1] (the Save button)", snap.pressed)
	}
	// A text field under the point has no press: it is focused instead.
	snap.pressErr[2] = errors.New("no press action")
	res = runDesktopMode(t, map[string]any{"action": "click", "app": "Notes", "x": 150, "y": 100, "observe": "none"})
	if res.IsError || !strings.Contains(res.Content, "focused @d") || !strings.Contains(res.Content, "textfield \"Query\"") {
		t.Errorf("coordinate click on a field: %+v", res)
	}
	if len(snap.focused) != 1 || snap.focused[0] != 2 {
		t.Errorf("coordinate click focused %v, want [2] (the Query field)", snap.focused)
	}
	// find_and_click by text, and its misses.
	res = runDesktopMode(t, map[string]any{"action": "find_and_click", "app": "Notes", "text": "Save", "observe": "none"})
	if res.IsError || !strings.Contains(res.Content, "found \"Save\"") || !strings.Contains(res.Content, "pressed @d") {
		t.Errorf("find_and_click: %+v", res)
	}
	res = runDesktopMode(t, map[string]any{"action": "find_and_click", "app": "Notes", "text": "Nothing here", "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "no UI element of Notes matching") {
		t.Errorf("find_and_click miss: %+v", res)
	}
	res = runDesktopMode(t, map[string]any{"action": "click", "app": "Notes", "x": 5000, "y": 5000, "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "no element of Notes lies at (5000,5000)") {
		t.Errorf("coordinate miss: %+v", res)
	}
	// wait_and_click polls until timeout_ms, then reports the miss.
	res = runDesktopMode(t, map[string]any{"action": "wait_and_click", "app": "Notes", "text": "Nothing here", "timeout_ms": 200, "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "no UI element of Notes matching") {
		t.Errorf("wait_and_click miss: %+v", res)
	}
	// Dry runs describe the same thing without acting.
	before := len(snap.pressed)
	res = runDesktopMode(t, map[string]any{"action": "click", "app": "Notes", "x": 150, "y": 70, "dry_run": true})
	if res.IsError || !strings.Contains(res.Content, "would press the element at (150,70)") {
		t.Errorf("dry_run coordinate click: %+v", res)
	}
	res = runDesktopMode(t, map[string]any{"action": "find_and_click", "app": "Notes", "text": "Save", "dry_run": true})
	if res.IsError || !strings.Contains(res.Content, "would find \"Save\" and press it") {
		t.Errorf("dry_run find_and_click: %+v", res)
	}
	if len(snap.pressed) != before {
		t.Errorf("a dry run pressed something: %v", snap.pressed)
	}
}

func TestDesktopBackgroundDryRunAndGates(t *testing.T) {
	snap := bgFixture(t, false)
	button, field := bgObserve(t)
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": button, "dry_run": true})
	if res.IsError || !strings.Contains(res.Content, "would press "+button+" through accessibility") || !strings.Contains(res.Content, "nothing raised") {
		t.Errorf("background dry run: %q", res.Content)
	}
	res = runDesktopMode(t, map[string]any{"action": "move", "mode": "background", "x": 1, "y": 1, "dry_run": true})
	if !res.IsError || !strings.Contains(res.Content, "background mode: action \"move\"") {
		t.Errorf("background dry run of a refused action: %q", res.Content)
	}
	// The gates run before the accessibility action: a newline in typed text
	// asks for confirmation like in drive mode.
	res = runDesktopMode(t, map[string]any{"action": "type", "mode": "background", "app": "Notes", "ref": field, "text": "a\nb", "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "confirm_risky") {
		t.Errorf("newline type in background: %q", res.Content)
	}
	if len(snap.pressed) != 0 || len(snap.inserted) != 0 {
		t.Errorf("a gated action reached accessibility: pressed=%v inserted=%v", snap.pressed, snap.inserted)
	}
	// An unknown app is rejected before anything runs.
	res = runDesktopMode(t, map[string]any{"action": "snapshot_ui", "mode": "background", "app": "Nope"})
	if !res.IsError || !strings.Contains(res.Content, "no running application matches") {
		t.Errorf("unknown app: %q", res.Content)
	}
}

func TestDesktopBackgroundWithoutHandles(t *testing.T) {
	bgFixture(t, false)
	_, field := bgObserve(t)
	// The next observation falls back to a walker that keeps no handles: the
	// old snapshot is released and the ref can no longer be acted on.
	setDesktopAXSnapshot(nil, "")
	res := runDesktopMode(t, map[string]any{"action": "click", "mode": "background", "app": "Notes", "ref": field, "observe": "none"})
	if !res.IsError || !strings.Contains(res.Content, "no element handles") {
		t.Errorf("click without handles: %q", res.Content)
	}
}

func TestDesktopBackgroundBatchInheritsMode(t *testing.T) {
	snap := bgFixture(t, false)
	button, field := bgObserve(t)
	res := runDesktopMode(t, map[string]any{
		"action": "batch", "mode": "background", "app": "Notes", "observe": "none",
		"actions": []map[string]any{{"action": "type", "ref": field, "text": "abc"}, {"action": "click", "ref": button}},
	})
	if res.IsError {
		t.Fatalf("background batch: %s", res.Content)
	}
	if snap.inserted[2] != "abc" || len(snap.pressed) != 1 {
		t.Errorf("batch items did not act through accessibility: inserted=%v pressed=%v (%s)", snap.inserted, snap.pressed, res.Content)
	}
	// A batch item naming an unknown app fails validation up front.
	res = runDesktopMode(t, map[string]any{
		"action": "batch", "mode": "background", "observe": "none",
		"actions": []map[string]any{{"action": "click", "app": "Ghost", "ref": button}},
	})
	if !res.IsError || !strings.Contains(res.Content, "app:") {
		t.Errorf("batch item with unknown app: %q", res.Content)
	}
}
