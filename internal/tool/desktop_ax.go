package tool

// Background (non-disturbing) desktop actions: the element a ref names is
// acted on through the platform's accessibility API instead of the input
// system. Nothing here moves the cursor, posts a keystroke or changes which
// window is frontmost; the user keeps their desktop while the agent works in
// another app. The platform plug-in (desktop_ax_darwin.go) provides the
// walk, the pid lookup and the window capture; every other platform reports
// background actions as unavailable.

import (
	"context"
	"fmt"
	stdimage "image"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen"
)

// axActions is what a retained accessibility walk lets the tool do to its
// elements (macOS: *mac.AXSnapshot). Index i is the i-th reported element.
type axActions interface {
	Press(i int) error
	SetValue(i int, value string) error
	InsertText(i int, text string) error
	SetFocused(i int, focused bool) error
	Confirm(i int) error
	ScrollToVisible(i int) error
	FocusedIndex() int
	FocusedInsertText(text string) error
	FocusedSetValue(value string) error
	// Value reads a text field's content (the observation lists it).
	Value(i int) (string, error)
	PID() int
	Close()
}

// desktopAXHooks are the platform entry points; nil means the platform has
// no background control (tests install fakes).
type desktopAXHooks struct {
	// Walk walks a process (pid 0 = frontmost) and returns its elements with
	// the retained handles. ok=false falls back to the plain element walk.
	Walk func(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool)
	// FindPID resolves an application name / bundle id / pid string.
	FindPID func(query string) int
	// GrabWindow captures one window of a process without raising it. r is the
	// frame the walk reported (empty when none); the second result is the frame
	// the capture used - the window's own bounds when the walk reported none,
	// else r (empty when the platform cannot tell).
	GrabWindow func(pid int, title string, r screen.Rect, maxEdge int) (stdimage.Image, screen.Rect, error)
}

var desktopAX = struct {
	sync.Mutex
	hooks desktopAXHooks
	snap  axActions
	pid   int
	app   string
}{pid: 0}

// registerDesktopAXHooks installs the platform entry points (a platform
// file's init) or a test's fakes.
func registerDesktopAXHooks(h desktopAXHooks) {
	desktopAX.Lock()
	desktopAX.hooks = h
	desktopAX.Unlock()
}

// desktopAXLastError is the last platform walk failure's reason, for the
// message a caller gets when a walk is unavailable.
var desktopAXLastError atomic.Value // string

func desktopAXSetLastError(reason string) { desktopAXLastError.Store(reason) }

func desktopAXLastWalkError() string {
	if v, ok := desktopAXLastError.Load().(string); ok {
		return v
	}
	return ""
}

// swapDesktopAXHooks installs hooks and returns the previous ones (tests
// restore them).
func swapDesktopAXHooks(h desktopAXHooks) desktopAXHooks {
	desktopAX.Lock()
	old := desktopAX.hooks
	desktopAX.hooks = h
	desktopAX.Unlock()
	return old
}

// setDesktopAXSnapshot keeps the handles of the walk that produced the
// current refs. A walk without handles (fallback walker, another platform)
// passes nil so a stale snapshot never outlives its observation.
func setDesktopAXSnapshot(snap axActions, app string) {
	desktopAX.Lock()
	old := desktopAX.snap
	desktopAX.snap = snap
	desktopAX.app = app
	desktopAX.pid = 0
	if snap != nil {
		desktopAX.pid = snap.PID()
	}
	desktopAX.Unlock()
	if old != nil && old != snap {
		old.Close()
	}
}

// desktopAXSnapshot returns the current handles and the pid they belong to.
func desktopAXSnapshot() (axActions, int) {
	desktopAX.Lock()
	defer desktopAX.Unlock()
	return desktopAX.snap, desktopAX.pid
}

// desktopAXAppName is the application of the retained snapshot ("" when
// none).
func desktopAXAppName() string {
	desktopAX.Lock()
	defer desktopAX.Unlock()
	return desktopAX.app
}

// desktopAXAvailable reports whether background actions can run here.
func desktopAXAvailable() bool {
	desktopAX.Lock()
	defer desktopAX.Unlock()
	return desktopAX.hooks.Walk != nil
}

// desktopTargetPID resolves the app parameter (0 = frontmost).
func desktopTargetPID(app string) (int, error) {
	app = strings.TrimSpace(app)
	if app == "" {
		return 0, nil
	}
	desktopAX.Lock()
	find := desktopAX.hooks.FindPID
	desktopAX.Unlock()
	if find == nil {
		return 0, fmt.Errorf("targeting an app by name is not supported on this platform yet")
	}
	pid := find(app)
	if pid <= 0 {
		return 0, fmt.Errorf("no running application matches %q", app)
	}
	return pid, nil
}

// desktopBackgroundRefuses names the actions background mode never performs
// because they would show on the user's desktop: real pointer events, raw
// button holds and window moves. Keystrokes are refused too unless they are
// a lone return, which maps to the element's AXConfirm. Letting go of a
// button (release_all, mouse_up) stays available: it moves nothing and is
// the way out of a hold started in drive mode.
func desktopBackgroundRefuses(p desktopParams) (string, bool) {
	switch p.Action {
	case "move", "drag", "mouse_down", "modifier_click", "hold_key",
		"focus_window", "close_window", "minimize_window", "maximize_window", "set_window_bounds":
		return fmt.Sprintf("action %q moves the cursor or the user's windows; background mode never does (switch to mode=drive for it)", p.Action), true
	case "double_click", "triple_click", "right_click", "middle_click":
		return fmt.Sprintf("background mode presses elements (click @dN, or x/y of the element); %q needs a real pointer event (mode=drive)", p.Action), true
	case "key_press", "key_combo":
		if p.Action == "key_press" && screen.NormalizeKey(strings.TrimSpace(p.Text)) == "return" {
			return "", false
		}
		return "keystrokes go to the frontmost app, not to a background one: use type with a ref (the field's value is set directly) or key_press return (AXConfirm); other keys need mode=drive", true
	}
	return "", false
}

// desktopBackgroundMessage renders a background-mode refusal.
func desktopBackgroundMessage(reason string) string {
	return "[background mode: " + reason + "] (action not performed)"
}

// desktopBackgroundAction performs an element action through the
// accessibility snapshot. It returns the result and whether it handled the
// action; anything else (observe, list_windows, menu_select, open) continues
// through the normal dispatch. An element is named by a ref from the latest
// observation, by a coordinate (hit-tested on a fresh walk) or by a text
// (find_and_click): all three end in the same accessibility press, so a
// coordinate-driven agent loop needs no real input for a plain click.
func desktopBackgroundAction(ctx context.Context, p desktopParams) (Result, bool) {
	switch p.Action {
	case "click", "type", "scroll", "key_press", "find_and_click", "wait_and_click":
	default:
		return Result{}, false
	}
	if reason, refuse := desktopBackgroundRefuses(p); refuse {
		return Result{IsError: true, Content: desktopBackgroundMessage(reason)}, true
	}
	if !desktopAXAvailable() {
		return Result{IsError: true, Content: "background actions need an accessibility bridge, which this platform does not have yet; use mode=drive here"}, true
	}
	if p.Action == "find_and_click" || p.Action == "wait_and_click" || (p.Action == "click" && p.Ref == "" && (p.X != 0 || p.Y != 0)) {
		return desktopBackgroundPressTarget(ctx, p)
	}
	snap, _ := desktopAXSnapshot()
	if snap == nil {
		return Result{IsError: true, Content: "no element handles: observe the target first (action observe, or snapshot_ui) in the same mode, then act on the refs it returned"}, true
	}
	// The ref names an element of the current snapshot: its AX index.
	idx := -1
	if p.Ref != "" {
		e, ok := desktopRefElement(p.Ref)
		if !ok {
			return Result{IsError: true, Content: fmt.Sprintf("unknown element ref %q: refs come from snapshot_ui or the previous observation - take a fresh one and retry", p.Ref)}, true
		}
		idx = e.AX
		if idx < 0 {
			return Result{IsError: true, Content: fmt.Sprintf("ref %q has no element handle (its observation used the fallback walker): observe again and retry", p.Ref)}, true
		}
	}
	var err error
	var what string
	switch p.Action {
	case "click":
		if idx < 0 {
			return Result{IsError: true, Content: "background clicks act on an element: pass ref=@dN from the observation, or the x/y of the element"}, true
		}
		err = snap.Press(idx)
		what = "pressed " + p.Ref + " through accessibility"
		if err != nil {
			// A text field has no press: give it the app's own focus instead
			// (the app stays in the background) so a following type lands in it.
			if e, ok := desktopRefElement(p.Ref); ok && desktopIsTextRole(e.Role) {
				if ferr := snap.SetFocused(idx, true); ferr == nil {
					err = nil
					what = "focused " + p.Ref + " through accessibility (the element has no press action)"
				}
			}
		}
	case "type":
		if idx < 0 {
			if p.ClearFirst {
				err = snap.FocusedSetValue(p.Text)
			} else {
				err = snap.FocusedInsertText(p.Text)
			}
			what = "typed into the app's focused element through accessibility"
		} else {
			if p.ClearFirst {
				err = snap.SetValue(idx, p.Text)
			} else {
				err = snap.InsertText(idx, p.Text)
			}
			what = "typed into " + p.Ref + " through accessibility"
		}
	case "scroll":
		if idx < 0 {
			return Result{IsError: true, Content: "background scrolling brings an element into view: pass ref=@dN of the element to reveal"}, true
		}
		err = snap.ScrollToVisible(idx)
		what = "scrolled " + p.Ref + " into view through accessibility"
	case "key_press":
		// Only a lone return reaches here (desktopBackgroundRefuses).
		if idx < 0 {
			idx = snap.FocusedIndex()
		}
		if idx < 0 {
			return Result{IsError: true, Content: "key_press return needs a focused element: pass ref=@dN of the field or focus it first"}, true
		}
		err = snap.Confirm(idx)
		what = "confirmed " + desktopRefOr(p.Ref, "the focused element") + " through accessibility (return)"
	}
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("background %s failed: %v", p.Action, err)}, true
	}
	// Typed text never echoes back (passwords); the line names the target
	// and the length only.
	if p.Action == "type" {
		what = fmt.Sprintf("%s (%d chars, not echoed)", what, len([]rune(p.Text)))
	}
	return Result{Content: what}, true
}

// desktopIsTextRole reports whether an element takes text.
func desktopIsTextRole(role string) bool {
	switch role {
	case "AXTextField", "AXTextArea", "AXComboBox", "AXSecureTextField", "AXSearchField", "Text", "Edit", "Document", "entry", "password text", "terminal":
		return true
	}
	return false
}

// desktopAppElements walks the frontmost app or, with pid > 0, a background
// one, keeping the element handles for background actions.
func desktopAppElements(ctx context.Context, maxDepth, pid int) (desktopFrontmostInfo, error) {
	desktopAX.Lock()
	walk := desktopAX.hooks.Walk
	desktopAX.Unlock()
	if pid <= 0 {
		// The frontmost app: the native walk (pid 0) keeps the handles and
		// reports the app's process, so its window can be captured like a
		// named app's. Without the bridge the platform walker runs (the JXA
		// fallback clears the handles, and no process is known to capture).
		if walk != nil {
			if info, snap, ok := walk(0, maxDepth); ok {
				setDesktopAXSnapshot(snap, info.App)
				return info, nil
			}
		}
		return desktopFrontmostElements(ctx, maxDepth)
	}
	if walk == nil {
		return desktopFrontmostInfo{}, fmt.Errorf("observing a background app by pid is not supported on this platform yet")
	}
	info, snap, ok := walk(pid, maxDepth)
	if !ok {
		setDesktopAXSnapshot(nil, "")
		reason := desktopAXLastWalkError()
		if reason == "" {
			reason = "is it running, and is Accessibility granted?"
		}
		return desktopFrontmostInfo{}, fmt.Errorf("the accessibility bridge could not walk pid %d (%s)", pid, reason)
	}
	setDesktopAXSnapshot(snap, info.App)
	return info, nil
}

// desktopBackgroundWindowCapture captures the walked app's window without
// raising it, returning the window's screen rect as well (it frames the
// element list even when there is no picture; empty when neither the walk
// nor the capture could tell it). ok=false leaves the observation as an
// element list; note says why.
func desktopBackgroundWindowCapture(pid int, info desktopFrontmostInfo, maxEdge int) (shot ResultImage, wr screen.Rect, ok bool, note string) {
	desktopAX.Lock()
	grab := desktopAX.hooks.GrabWindow
	desktopAX.Unlock()
	for _, e := range info.Elements {
		if e.Role == "AXWindow" && e.W > 50 && e.H > 50 {
			wr = screen.Rect{X: int(e.X), Y: int(e.Y), W: int(e.W), H: int(e.H)}
			break
		}
	}
	if (wr.W <= 0 || wr.H <= 0) && info.Bounds.Valid {
		// Walks that report the window's bounds outside the element list
		// (Windows UIA) still frame the picture.
		wr = screen.Rect{X: int(info.Bounds.X), Y: int(info.Bounds.Y), W: int(info.Bounds.W), H: int(info.Bounds.H)}
	}
	if grab == nil {
		return ResultImage{}, wr, false, "window capture is not available on this platform"
	}
	if pid <= 0 {
		// The walk named no process (a frontmost walk without handles): say
		// what would make the capture possible instead of blaming the platform.
		return ResultImage{}, wr, false, "the walk did not report which process owns the window (pass app=<name> to capture a window)"
	}
	img, used, err := grab(pid, info.Window, wr, maxEdge)
	if err != nil {
		debug.Log("screen", "background window capture unavailable: %v", err)
		return ResultImage{}, wr, false, err.Error()
	}
	if img == nil {
		return ResultImage{}, wr, false, "window capture returned no pixels"
	}
	// The capture knows what it captured: its frame wins when it reports one.
	if used.W > 0 && used.H > 0 {
		wr = used
	}
	opts := image.ScreenshotOptions{}
	finalized, ferr := image.FinalizeBitmap(img, opts)
	if ferr != nil {
		debug.Log("screen", "background window finalize failed: %v", ferr)
		return ResultImage{}, wr, false, ferr.Error()
	}
	return shotFromImage(finalized, opts.OutputPath), wr, true, ""
}

// desktopWalkedPID is the process of the app that was just walked: the
// resolved `app`, else the one the native frontmost walk reported (0 when the
// walker could not tell, e.g. the JXA fallback).
func desktopWalkedPID(appPID int) int {
	if appPID > 0 {
		return appPID
	}
	_, pid := desktopAXSnapshot()
	return pid
}

// desktopBackgroundDryRunNote describes what a background action would do.
func desktopBackgroundDryRunNote(p desktopParams) string {
	switch p.Action {
	case "click":
		if p.Ref == "" && (p.X != 0 || p.Y != 0) {
			return fmt.Sprintf("would press the element at (%d,%d) through accessibility (no pointer event, nothing raised)", p.X, p.Y)
		}
		return fmt.Sprintf("would press %s through accessibility (no pointer event, nothing raised)", desktopRefOr(p.Ref, "the focused element"))
	case "find_and_click", "wait_and_click":
		return fmt.Sprintf("would find %q and press it through accessibility (no pointer event, nothing raised)", strings.TrimSpace(p.Text))
	case "type":
		target := desktopRefOr(p.Ref, "the app's focused element")
		if p.ClearFirst {
			return fmt.Sprintf("would replace the value of %s through accessibility", target)
		}
		return fmt.Sprintf("would insert %d chars into %s through accessibility (no keystrokes)", len([]rune(p.Text)), target)
	case "scroll":
		return fmt.Sprintf("would scroll %s into view through accessibility", desktopRefOr(p.Ref, "the element"))
	case "key_press":
		return fmt.Sprintf("would confirm %s through accessibility (return)", desktopRefOr(p.Ref, "the focused element"))
	}
	return ""
}

func desktopRefOr(ref, fallback string) string {
	if ref == "" {
		return fallback
	}
	return ref
}

// desktopBackgroundObserveNote is the header line of a background observation.
// framed says whether the window's screen frame is known (walk or capture):
// only then can element coordinates be given in picture pixels.
func desktopBackgroundObserveNote(app string, pid int, captured, framed bool, captureNote string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n[background mode: app %q (pid %d) acted on through accessibility - no pointer events, nothing raised; ", app, pid)
	switch {
	case captured && framed:
		sb.WriteString("window captured without raising it (the window as it renders, even when covered); element coordinates are PICTURE pixels: screen point = window origin + pixel * scale as describeDesktopCapture reports]")
	case captured:
		sb.WriteString("window captured without raising it, but neither the walk nor the capture reported its frame: element coordinates are SCREEN coordinates and the picture is for reading only]")
	default:
		sb.WriteString("no window capture: element list only (SCREEN coordinates in logical points)")
		if captureNote != "" {
			sb.WriteString(" (" + captureNote + ")")
		}
		sb.WriteString("]")
	}
	return sb.String()
}
