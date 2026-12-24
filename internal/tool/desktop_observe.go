// Observation pipeline of desktop_control (#observe): after a state-changing
// action the result carries a screenshot of the capture target with every @d
// element boxed and labelled on it, the frontmost app/window title, dialogs
// if any, and a compact list of interactive elements with centres in IMAGE
// coordinates, so the next step needs no extra screenshot / snapshot_ui
// round trip.
package tool

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	goimage "image"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/ocr"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/screen"
)

// desktopObserveElementCap bounds the compact element list (tokens per step);
// observe "full" returns the whole tree regardless.
const desktopObserveElementCap = 40

// desktopFullElementCap bounds observe "full" (whole tree, still finite).
const desktopFullElementCap = 400

type desktopElement struct {
	Ref         string  `json:"ref,omitempty"`
	Role        string  `json:"role"`
	Label       string  `json:"label"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	W           float64 `json:"w"`
	H           float64 `json:"h"`
	Depth       int     `json:"depth,omitempty"`
	Enabled     bool    `json:"enabled"`
	Path        string  `json:"path,omitempty"`
	Interactive bool    `json:"interactive,omitempty"`
	// Actions are the accessibility actions the element supports ("AXPress",
	// "AXConfirm", ...): what a background action can do with it.
	Actions []string `json:"actions,omitempty"`
	// AX is the element's index in the retained accessibility snapshot the
	// observation kept (macOS native walk), -1 when there is none. It is
	// what a background action resolves a ref to; never shown to the model.
	AX int `json:"-"`
	// Value is a text field's content (never a secure field's).
	Value  string `json:"value,omitempty"`
	Secure bool   `json:"secure,omitempty"`
}

func (e desktopElement) centerX() int { return int(e.X + e.W/2) }
func (e desktopElement) centerY() int { return int(e.Y + e.H/2) }
func (e desktopElement) hasFrame() bool {
	return e.W > 0 && e.H > 0
}

type desktopFrontmostInfo struct {
	App        string
	Window     string
	Elements   []desktopElement
	Bounds     desktopWindow // walked window's rect; Valid=false when the platform does not report it
	Truncated  bool
	Truncation string // bound that stopped the walk (native bridge only)
}

// desktopWindow is the rect of the walked window. A web document scrolled out
// of view still reports layout rects below the client area, so elements outside
// this rect are not on screen: clicking their centre lands on the desktop (or
// whatever is behind the window) instead of the element.
type desktopWindow struct {
	X, Y, W, H float64
	Valid      bool
}

func (w desktopWindow) contains(x, y int) bool {
	return w.Valid && float64(x) >= w.X && float64(x) < w.X+w.W && float64(y) >= w.Y && float64(y) < w.Y+w.H
}

type desktopWalkResult struct {
	info desktopFrontmostInfo
	err  error
}

// desktopRefs holds the @d refs of the last snapshot_ui / observation. A ref
// that still names the same element (role, label, frame) keeps its number in
// the next observation: a planner batch ("click @d26 / type X / click @d27")
// re-observes between its lines, and renumbering made the second ref unknown or,
// worse, point at a DIFFERENT element that had just taken over the number.
// Numbers are never reused for a new element, so a stale ref fails safe.
type desktopRefRegistry struct {
	mu      sync.Mutex
	byRef   map[string]desktopElement
	keys    map[string]string // element identity -> ref, carried from the previous observation
	next    int
	lastGen int
}

var desktopRefs = &desktopRefRegistry{byRef: map[string]desktopElement{}, keys: map[string]string{}}

// desktopRefIdentity names an element across observations: same role, label and
// frame means the same element. A label change (a counter going 3 -> 4, a button
// becoming "Submitted") is a different identity and gets a fresh ref.
func desktopRefIdentity(e desktopElement) string {
	return fmt.Sprintf("%s|%s|%d,%d,%d,%d", e.Role, e.Label, int(e.X), int(e.Y), int(e.W), int(e.H))
}

// resetDesktopRefs drops the carried-over numbering (tests only).
func resetDesktopRefs() {
	desktopRefs.mu.Lock()
	defer desktopRefs.mu.Unlock()
	desktopRefs.byRef = map[string]desktopElement{}
	desktopRefs.keys = map[string]string{}
	desktopRefs.next = 0
}

// storeDesktopRefs numbers every framed element @d1.., replaces the registry
// and returns the elements with their refs filled in.
func storeDesktopRefs(els []desktopElement) []desktopElement {
	desktopRefs.mu.Lock()
	defer desktopRefs.mu.Unlock()
	prev := desktopRefs.keys
	if prev == nil {
		prev = map[string]string{}
	}
	byRef := make(map[string]desktopElement, len(els))
	keys := make(map[string]string, len(els))
	for i := range els {
		if !els[i].hasFrame() {
			els[i].Ref = ""
			continue
		}
		key := desktopRefIdentity(els[i])
		ref, ok := prev[key]
		if ok {
			if _, taken := byRef[ref]; taken {
				ok = false // same element twice in one list: the second needs its own number
			}
		}
		if !ok {
			desktopRefs.next++
			ref = fmt.Sprintf("@d%d", desktopRefs.next)
		}
		els[i].Ref = ref
		byRef[ref] = els[i]
		keys[key] = ref
	}
	desktopRefs.byRef = byRef
	desktopRefs.keys = keys
	desktopRefs.lastGen++
	return els
}

// desktopRefElement returns the element a ref points at (screen frame).
func desktopRefElement(ref string) (desktopElement, bool) {
	desktopRefs.mu.Lock()
	defer desktopRefs.mu.Unlock()
	e, ok := desktopRefs.byRef[strings.TrimSpace(ref)]
	if !ok || !e.hasFrame() {
		return desktopElement{}, false
	}
	return e, true
}

func desktopActionAcceptsRef(action string) bool {
	switch action {
	case "click", "double_click", "triple_click", "right_click", "middle_click", "modifier_click",
		"type", "scroll", "move", "drag", "mouse_down", "mouse_up":
		return true
	}
	return false
}

// desktopTypePrelude runs before typing: focus the ref'd element (click its
// center) and, when clear_first is set, select all so typing replaces the
// field's content. It dispatches through the platform's own click / key
// handlers, so every platform behaves the same.
func desktopTypePrelude(ctx context.Context, p desktopParams) error {
	if p.Ref != "" {
		if _, err := executeDesktopControl(ctx, desktopParams{Action: "click", X: p.X, Y: p.Y, Button: "left"}); err != nil {
			return fmt.Errorf("clicking %s at (%d,%d) before typing: %w", p.Ref, p.X, p.Y, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	if p.ClearFirst {
		if _, err := executeDesktopControl(ctx, desktopParams{Action: "key_combo", Text: desktopSelectAllCombo()}); err != nil {
			return fmt.Errorf("select-all before typing: %w", err)
		}
	}
	return nil
}

// desktopCaptureRect is the screen region an observation captures. X/Y/W/H
// are logical points in screen coordinates (top-left origin of the main
// display); Region is the same area in the units image.CaptureScreen expects
// on this platform; MaxWidth is the image width that maps 1:1 onto logical
// points.
type desktopCaptureRect struct {
	X, Y, W, H int
	Region     image.ScreenshotRegion
	MaxWidth   int
	Scale      float64
	Kind       string // "display" | "window"
	Label      string
}

// desktopActionObserves reports whether a result carries an observation:
// state-changing actions always, menu_items only when it opens the menu.
func desktopActionObserves(p desktopParams) bool {
	if p.Action == "observe" {
		return true
	}
	if desktopActionChangesState(p.Action) {
		return true
	}
	return p.Action == "menu_items" && p.Open
}

// desktopActionChangesState reports whether an action can alter what is on
// screen and therefore deserves an observation.
func desktopActionChangesState(action string) bool {
	switch action {
	case "click", "double_click", "triple_click", "right_click", "middle_click", "modifier_click",
		"drag", "scroll", "type", "key_press", "key_combo", "hold_key", "mouse_up",
		"focus_window", "close_window", "minimize_window", "maximize_window", "set_window_bounds",
		"launch_app", "quit_app", "open", "menu_select", "find_and_click", "wait_and_click",
		"wait_for", "batch":
		return true
	}
	return false
}

// observeDesktopAfter appends the observation to a successful state-changing
// action's result. Failures of the observation itself are reported inline and
// never mask the action's own outcome. before, when given, is the frame
// probe taken just before the action ran; the default settle uses it to
// return as soon as the UI has reacted instead of always waiting the full
// settle_ms.
func observeDesktopAfter(ctx context.Context, p desktopParams, res Result, before ...[]byte) Result {
	if res.IsError || p.Observe == "none" || !desktopActionObserves(p) {
		return res
	}

	var beforeFrame []byte
	if len(before) > 0 {
		beforeFrame = before[0]
	}
	settle := settleDesktop(ctx, p, beforeFrame)

	var sb strings.Builder
	sb.WriteString(desktopObserveHeader(p, settle))

	// Background mode frames the target app's window from the walk below: no
	// capture-target query (an osascript round-trip that can stall on a busy
	// or headless session) and no display size lookup.
	background := p.Mode == "background"
	var target desktopCaptureRect
	var targetErr error
	if background {
		target = desktopCaptureRect{X: 0, Y: 0, W: 1 << 30, H: 1 << 30, Kind: "display", Label: "screen"}
	} else {
		target, targetErr = desktopCaptureTarget(ctx, p.Capture)
	}
	if !background {
		if targetErr != nil || target.W <= 0 || target.H <= 0 {
			w, h, _, sizeErr := desktopPrimaryLogicalSize(ctx)
			target = desktopCaptureRect{X: 0, Y: 0, W: w, H: h, Kind: "display", Label: "primary display"}
			if targetErr == nil {
				targetErr = errors.New("empty capture target")
			}
			if sizeErr != nil && w <= 0 {
				targetErr = fmt.Errorf("capture target: %v (display size: %v)", targetErr, sizeErr)
			}
		}
	}
	if target.MaxWidth <= 0 {
		target.MaxWidth = target.W
	}

	// The accessibility walk and the screenshot are independent read-only
	// processes; run them concurrently so the observation costs roughly the
	// slower of the two instead of their sum.
	if background {
		// Background mode observes the target app (the frontmost one unless
		// app names another) through accessibility and captures only its
		// window, through the compositor: nothing is raised or focused. The
		// window is known only after the walk, so the capture follows it.
		p.Observe = "auto"
	}
	var walkCh chan desktopWalkResult
	if p.Observe != "screenshot" || background {
		walkCh = make(chan desktopWalkResult, 1)
		safego.Go("desktop-observe-walk", func() {
			info, err := desktopAppElements(ctx, p.MaxDepth, p.appPID)
			walkCh <- desktopWalkResult{info: info, err: err}
		})
	}

	var shot ResultImage
	var rawPath string
	var rawScale float64
	imgScale := 1.0
	var shotErr error
	if background {
		shotErr = errDesktopBackground
	} else {
		shot, imgScale, rawPath, rawScale, shotErr = captureDesktopObserve(ctx, target, p)
		if shotErr != nil {
			fmt.Fprintf(&sb, "\nScreenshot failed: %v", shotErr)
		} else {
			res.Images = append(res.Images, shot)
			if rawPath != "" {
				defer os.Remove(rawPath)
			}
		}
	}

	if targetErr != nil {
		fmt.Fprintf(&sb, "\nCapture target unavailable (%v); using the primary display", targetErr)
	}
	if shotErr == nil {
		sb.WriteString(describeDesktopCapture(target, shot, imgScale))
	}

	if walkCh == nil {
		res.Content += sb.String()
		return res
	}
	walk := <-walkCh
	if walk.err != nil {
		if background {
			// The mode is described even without an element list (no accessibility
			// bus on a headless CI runner, a process without windows).
			sb.WriteString(desktopBackgroundObserveNote(desktopAXAppName(), p.appPID, false, false, ""))
		}
		fmt.Fprintf(&sb, "\nElement list unavailable: %v", walk.err)
		res.Content += sb.String()
		return res
	}
	info := walk.info
	if background {
		// The walked app's window: captured without raising it when Screen
		// Recording is granted, else listed only. With a picture the element
		// list is rendered in its coordinates, as in drive mode.
		// The frontmost walk reports the app's process too, so its window is
		// captured like a named app's.
		bgPID := desktopWalkedPID(p.appPID)
		// The picture's long edge: the default output width, capped by
		// observe_max_width like a drive capture.
		bgEdge := screenshotOutWidth(image.ScreenshotOptions{})
		if p.MaxWidth > 0 && p.MaxWidth < bgEdge {
			bgEdge = p.MaxWidth
		}
		bgShot, wr, ok, note := desktopBackgroundWindowCapture(bgPID, info, bgEdge)
		if ok {
			shot, shotErr = bgShot, nil
			res.Images = append(res.Images, shot)
			// With the window's frame the list is rendered in picture
			// coordinates, as in drive mode; without it (the walk and the
			// capture could not tell) the picture is for reading only and the
			// list stays in screen coordinates.
			target = desktopCaptureRect{Kind: "window", Label: "background window", MaxWidth: shot.Width}
			framed := wr.W > 0 && wr.H > 0
			if framed {
				target.X, target.Y, target.W, target.H = wr.X, wr.Y, wr.W, wr.H
				// Points per picture pixel (the view divides by it).
				imgScale = float64(wr.W) / float64(shot.Width)
			}
			sb.WriteString(desktopBackgroundObserveNote(info.App, bgPID, true, framed, ""))
			sb.WriteString(describeDesktopCapture(target, shot, imgScale))
		} else {
			if wr.W > 0 && !info.Bounds.Valid {
				info.Bounds = desktopWindow{X: float64(wr.X), Y: float64(wr.Y), W: float64(wr.W), H: float64(wr.H), Valid: true}
			}
			sb.WriteString(desktopBackgroundObserveNote(info.App, bgPID, false, false, note))
		}
	}
	if info.App != "" {
		fmt.Fprintf(&sb, "\nFrontmost: %s", info.App)
		if info.Window != "" {
			fmt.Fprintf(&sb, " %q", info.Window)
		}
	}
	if dialogs := desktopDialogElements(info.Elements); len(dialogs) > 0 {
		sb.WriteString("\nDIALOG DETECTED - handle it before the window behind it:")
		for _, d := range dialogs {
			fmt.Fprintf(&sb, "\n  %s %s", shortDesktopRole(d.Role), desktopLabelQuote(d.Label))
		}
	}
	if info.Truncated {
		if info.Truncation != "" {
			fmt.Fprintf(&sb, "\n  [element walk truncated by the %s bound]", info.Truncation)
		} else {
			sb.WriteString("\n  [element walk truncated by time/node budget]")
		}
	}

	walkEls := filterDesktopContainerRoles(info.Elements)
	var offscreen []desktopElement
	if info.Bounds.Valid {
		walkEls, offscreen = splitDesktopOffscreen(walkEls, info.Bounds)
	}
	els := elementsIntersecting(walkEls, target)
	if shotErr == nil && target.W > 0 {
		els = mergeOCRElements(ctx, p, els, shot, rawPath, rawScale, target)
	}
	els = storeDesktopRefs(els)

	// Boxes and @d labels are drawn on the image so the list and the picture
	// can be read together (not without a frame: the boxes would not line up).
	if shotErr == nil && target.W > 0 && desktopAnnotate(p) && len(els) > 0 {
		if annotated, err := annotateDesktopImage(shot, els, target, imgScale, p.Format); err == nil {
			shot = annotated
			res.Images[len(res.Images)-1] = shot
		}
	}

	view := desktopView{ox: float64(target.X), oy: float64(target.Y), scale: imgScale}
	cap := desktopObserveElementCap
	if p.Observe == "full" {
		cap = desktopFullElementCap
	}
	lines, hidden := renderDesktopElements(els, cap, view)
	if len(lines) > 0 {
		if background && (shotErr != nil || target.W <= 0) {
			sb.WriteString("\nElements (SCREEN coordinates, logical points from the top-left of the primary display; refs valid until the next snapshot_ui/observation):")
		} else {
			sb.WriteString("\nElements (IMAGE coordinates - they match the picture; refs valid until the next snapshot_ui/observation):")
		}
		for _, l := range lines {
			sb.WriteString("\n  " + l)
		}
	}
	if hidden > 0 {
		if p.Observe == "full" {
			fmt.Fprintf(&sb, "\n  (+%d more elements beyond the %d-line full-tree cap)", hidden, desktopFullElementCap)
		} else {
			fmt.Fprintf(&sb, "\n  (+%d more elements; observe \"full\" for the whole tree)", hidden)
		}
	}
	if len(offscreen) > 0 {
		fmt.Fprintf(&sb, "\nOff-screen (outside the window - scroll to reach; no refs):")
		for i, e := range offscreen {
			if i >= desktopOffscreenListCap {
				fmt.Fprintf(&sb, "\n  (+%d more off-screen elements)", len(offscreen)-i)
				break
			}
			fmt.Fprintf(&sb, "\n  %s %s", shortDesktopRole(e.Role), desktopLabelQuote(e.Label))
		}
	}
	res.Content += sb.String()
	return res
}

// splitDesktopOffscreen separates elements whose centre is outside the walked
// window (scrolled out of view) from the on-screen ones. Off-screen elements
// get no ref: their rects are layout positions, so clicking their centre lands
// on whatever is beside/behind the window instead of the element.
func splitDesktopOffscreen(els []desktopElement, win desktopWindow) (visible, offscreen []desktopElement) {
	if !win.Valid {
		return els, nil
	}
	for _, e := range els {
		if e.hasFrame() && !win.contains(e.centerX(), e.centerY()) {
			offscreen = append(offscreen, e)
			continue
		}
		visible = append(visible, e)
	}
	return visible, offscreen
}

// errDesktopBackground stands in for a failed capture in background mode so
// the rest of the observation pipeline (OCR, annotation) is skipped without
// special-casing every step.
var errDesktopBackground = errors.New("background mode: screen capture skipped")

// desktopOffscreenListCap bounds the off-screen name list in the observation.
const desktopOffscreenListCap = 12

// settleOutcome reports how long the settle waited and, when change tracking
// was active (a pre-action frame on a platform with the native probe, or
// the resident ring), whether the screen actually reacted.
type settleOutcome struct {
	Waited  time.Duration
	Tracked bool
	Changed bool
}

// settleInput is what runDesktopSingle / runDesktopBatch hand the settle:
// the resident capture ring and the moment the action was posted. The settle
// then waits for a frame captured after the action instead of polling the
// screen with probe grabs.
type settleInput struct {
	ring     *screen.Capturer
	release  func()
	postedAt time.Time
}

// settleDesktop waits for the UI to react: in "stable" mode until the
// screen goes quiet (two consecutive frames match, or the ring stops seeing
// changes; bounded by settle_ms); in the default mode a fixed settle_ms,
// shortened to the moment the screen has reacted when the pre-action frame is
// known (ring, or native probe).
func settleDesktop(ctx context.Context, p desktopParams, before []byte) settleOutcome {
	start := time.Now()
	if p.SettleMode == "stable" {
		maxWait := time.Duration(p.SettleMs) * time.Millisecond
		if maxWait < desktopStableMinWait {
			maxWait = desktopStableMinWait
		}
		settleStable(ctx, p, maxWait)
		return settleOutcome{Waited: time.Since(start)}
	}
	wait := time.Duration(p.SettleMs) * time.Millisecond
	if wait <= 0 {
		return settleOutcome{Waited: time.Since(start)}
	}
	if p.settle != nil && p.settle.ring != nil {
		changed := waitRingReacted(ctx, p.settle.ring, p.settle.postedAt, wait)
		return settleOutcome{Waited: time.Since(start), Tracked: true, Changed: changed}
	}
	if len(before) > 0 && nativeFrameProbeAvailable() {
		changed := waitDesktopReacted(ctx, before, wait)
		return settleOutcome{Waited: time.Since(start), Tracked: true, Changed: changed}
	}
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
	return settleOutcome{Waited: time.Since(start)}
}

// waitRingReacted waits for the ring's first changed frame captured after the
// action and then for the UI to go quiet again (no further change for
// desktopReactSettleGrace), all bounded by maxWait. true means the screen
// reacted.
func waitRingReacted(ctx context.Context, ring *screen.Capturer, postedAt time.Time, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	f := ring.Ring.WaitChangeAfter(ctx, postedAt, nil, maxWait)
	if f == nil {
		return false // nothing changed within settle_ms
	}
	for {
		until := time.Now().Add(desktopReactSettleGrace)
		if until.After(deadline) {
			until = deadline
		}
		if !time.Now().Before(until) {
			return true
		}
		next := ring.Ring.WaitChangeAfter(ctx, f.T, nil, time.Until(until))
		if next == nil {
			return true
		}
		f = next
	}
}

// desktopReactSettleGrace bounds how long the settle keeps watching after the
// first change: enough for a menu fade or a repaint to finish, short enough
// to keep the total wait near settle_ms.
const desktopReactSettleGrace = 200 * time.Millisecond

// waitDesktopReacted waits for the first change against the pre-action frame
// and then for two consecutive frames to match again. With no change it
// returns false at the deadline, keeping the legacy fixed-wait ceiling; true
// means the screen reacted.
func waitDesktopReacted(ctx context.Context, before []byte, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	for {
		if !time.Now().Before(deadline) {
			return false // nothing changed within settle_ms
		}
		if !sleepCtx(ctx, minDuration(desktopStableNativePoll, time.Until(deadline))) {
			return false
		}
		cur, ok := nativeFrameSignature(ctx)
		if !ok {
			continue
		}
		if framesClose(before, cur) {
			continue
		}
		// The UI reacted. Give it a short grace to finish animating.
		prev := cur
		grace := time.Now().Add(desktopReactSettleGrace)
		for time.Now().Before(grace) {
			if !sleepCtx(ctx, desktopStableNativePoll) {
				return true
			}
			next, nok := nativeFrameSignature(ctx)
			if !nok {
				return true
			}
			if framesClose(prev, next) {
				return true
			}
			prev = next
		}
		return true
	}
}

// desktopObserveHeader renders the "Observed Nms after <action>" line and,
// when change tracking saw no reaction for an action that should have caused
// one, the no-change hint.
func desktopObserveHeader(p desktopParams, settle settleOutcome) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n\nObserved %dms after %s", settle.Waited.Milliseconds(), p.Action)
	if p.Ref != "" {
		fmt.Fprintf(&sb, " on %s (center %d,%d)", p.Ref, p.X, p.Y)
	}
	if settle.Tracked && !settle.Changed && desktopSuspiciousNoChange(p) {
		sb.WriteString(" [no visible screen change - verify the target position before assuming it worked]")
	}
	return sb.String()
}

// desktopSuspiciousNoChange reports the actions where a silent miss is likely:
// a click that should have hit something, or a Return/Enter press.
func desktopSuspiciousNoChange(p desktopParams) bool {
	switch p.Action {
	case "click", "double_click", "triple_click", "right_click", "middle_click":
		return true
	case "key_press", "key_combo":
		parts := strings.Split(p.Text, "+")
		if len(parts) == 0 {
			return false
		}
		last := strings.ToLower(strings.TrimSpace(parts[len(parts)-1]))
		return last == "return" || last == "enter"
	}
	return false
}

// sleepCtx pauses for d or until ctx is done; false means ctx ended.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if b < a {
		return b
	}
	return a
}

// describeDesktopCapture states how image pixels map onto screen coordinates.
func describeDesktopCapture(target desktopCaptureRect, shot ResultImage, imgScale float64) string {
	var sb strings.Builder
	if target.Kind == "window" && target.W <= 0 {
		// A window picture without a known frame: nothing maps onto it.
		fmt.Fprintf(&sb, "\nCapture: %s - frame not reported; image %dx%d (the window as it renders); element coordinates below are SCREEN coordinates, not picture pixels", target.Label, shot.Width, shot.Height)
		return sb.String()
	}
	fmt.Fprintf(&sb, "\nCapture: %s - origin (%d,%d) %dx%d logical", target.Label, target.X, target.Y, target.W, target.H)
	if target.Scale > 0 && target.Scale != 1 {
		fmt.Fprintf(&sb, " (display scale %.1f)", target.Scale)
	}
	fmt.Fprintf(&sb, "; image %dx%d", shot.Width, shot.Height)
	if imgScale > 0 && (imgScale > 1.001 || imgScale < 0.999) {
		fmt.Fprintf(&sb, " %.2fx: screen = image pixel x %.2f + origin (%d,%d)", imgScale, 1/imgScale, target.X, target.Y)
	} else {
		fmt.Fprintf(&sb, " 1.00x: screen = image pixel + origin (%d,%d)", target.X, target.Y)
	}
	if target.Kind == "window" {
		sb.WriteString(" (window capture: coordinates outside the window are not shown)")
	}
	return sb.String()
}

// captureDesktopObserve screenshots the capture target and downscales it to
// observe_max_width (or the target's logical width) so the image maps 1:1
// onto click coordinates by default. It returns the image, the
// logical-per-image-pixel scale, and the raw (unscaled) capture kept for
// OCR - Vision reads small UI text far more reliably on the 2x original
// than on the downscaled picture - with rawScale = logical per raw pixel.
func captureDesktopObserve(ctx context.Context, target desktopCaptureRect, p desktopParams) (shot ResultImage, imgScale float64, rawPath string, rawScale float64, err error) {
	opts := desktopObserveCaptureOptions(target, p)
	// In-process ScreenCaptureKit grab (~30-60 ms) instead of spawning
	// screencapture (~110-160 ms); same options and scale conventions.
	if nshot, nscale, nraw, nrawScale, ok := nativeObserveCapture(ctx, target, opts, true); ok {
		return nshot, nscale, nraw, nrawScale, nil
	}
	result, cerr := image.CaptureScreen(opts)
	if cerr != nil {
		if opts.RawOutputPath != "" {
			os.Remove(opts.RawOutputPath)
		}
		return shot, 0, "", 0, cerr
	}
	img := result.Image
	scale := 1.0
	if img.Width > 0 && target.W > 0 {
		scale = float64(target.W) / float64(img.Width)
	}
	rawW := 0
	if opts.RawOutputPath != "" {
		rawW = imageWidthOf(opts.RawOutputPath)
	}
	if rawW > 0 && target.W > 0 {
		return shotFromImage(img, result.SavedPath), scale, opts.RawOutputPath, float64(target.W) / float64(rawW), nil
	}
	if opts.RawOutputPath != "" {
		os.Remove(opts.RawOutputPath)
	}
	return shotFromImage(img, result.SavedPath), scale, "", 0, nil
}

// desktopObserveCaptureOptions builds the screenshot options for an
// observation: PNG when the image will be annotated afterwards, the requested
// format otherwise; downscaled to the target's logical width so pixels map
// 1:1 onto click coordinates; plus the raw path OCR reads.
func desktopObserveCaptureOptions(target desktopCaptureRect, p desktopParams) image.ScreenshotOptions {
	opts := image.ScreenshotOptions{Format: "png", Quality: desktopJPEGQuality}

	// Without annotation the capture can be encoded in the final format
	// directly (one encode instead of two).
	if !desktopAnnotate(p) {
		opts.Format = p.Format
	}
	maxW := target.MaxWidth
	if maxW <= 0 {
		maxW = target.W
	}
	if p.MaxWidth > 0 && (maxW <= 0 || p.MaxWidth < maxW) {
		maxW = p.MaxWidth
	}
	opts.MaxWidth = maxW
	if target.Region.Width > 0 && target.Region.Height > 0 {
		r := target.Region
		opts.Region = &image.ScreenshotRegion{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
	} else {
		opts.Display = desktopObserveDisplayIndex()
	}
	if desktopOCRWanted(p, nil) && ocr.Available() {
		// Keep the full-resolution capture for OCR; removed by the caller.
		if f, cerr := os.CreateTemp("", "ggcode-ocr-raw-*.png"); cerr == nil {
			opts.RawOutputPath = f.Name()
			f.Close()
		}
	}
	return opts
}

func shotFromImage(img image.Image, path string) ResultImage {
	// NoFit: the observation's element coordinates are in this image's pixel
	// space (MaxWidth is the width that maps 1:1 onto logical points), so the
	// model must see it at exactly this size.
	return ResultImage{
		MIME: img.MIME, Base64: image.EncodeBase64(img),
		Width: img.Width, Height: img.Height, SourcePath: path,
		NoFit: true,
	}
}

// imageWidthOf decodes only the header of an image file (0 on error).
func imageWidthOf(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	cfg, _, err := goimage.DecodeConfig(f)
	if err != nil {
		return 0
	}
	return cfg.Width
}

// desktopView maps element screen coordinates onto the observation image.
type desktopView struct {
	ox, oy float64
	scale  float64 // logical points per image pixel
}

func (v desktopView) init(e desktopElement) (ix, iy, iw, ih float64) {
	if v.scale <= 0 {
		v.scale = 1
	}
	return (e.X - v.ox) / v.scale, (e.Y - v.oy) / v.scale, e.W / v.scale, e.H / v.scale
}

// elementsIntersecting keeps the elements that touch the capture target
// (window captures show only that window's elements).
func elementsIntersecting(els []desktopElement, target desktopCaptureRect) []desktopElement {
	if target.W <= 0 {
		return els
	}
	out := make([]desktopElement, 0, len(els))
	for _, e := range els {
		if !e.hasFrame() {
			continue
		}
		if e.X < float64(target.X+target.W) && e.X+e.W > float64(target.X) &&
			e.Y < float64(target.Y+target.H) && e.Y+e.H > float64(target.Y) {
			out = append(out, e)
		}
	}
	return out
}

// desktopDialogRoles: modal surfaces that block the window behind them.
var desktopDialogRoles = map[string]bool{
	"sheet": true, "dialog": true, "alert": true, "dialogbox": true, "fileupload": true,
	"alertdialog": true, "errormessage": true, "confirmdialog": true,
}

func desktopDialogElements(els []desktopElement) []desktopElement {
	var out []desktopElement
	for _, e := range els {
		if desktopDialogRoles[shortDesktopRole(e.Role)] && e.hasFrame() {
			out = append(out, e)
		}
	}
	return out
}

// desktopOCRSparseThreshold: below this many interactive elements the
// accessibility tree is treated as sparse and OCR fills the gap.
const desktopOCRSparseThreshold = 5

func desktopOCRWanted(p desktopParams, els []desktopElement) bool {
	switch p.OCR {
	case "on":
		return true
	case "off":
		return false
	}
	interactive := 0
	for _, e := range els {
		if e.Interactive && e.hasFrame() {
			interactive++
		}
	}
	return interactive < desktopOCRSparseThreshold
}

// mergeOCRElements adds recognized text lines as (non-interactive, labelled)
// elements with screen coordinates, skipping lines that already have an
// accessibility element under them. OCR runs on the raw capture when the
// caller kept one (rawScale = logical points per raw pixel), else on the
// returned image (scale 1).
func mergeOCRElements(ctx context.Context, p desktopParams, els []desktopElement, shot ResultImage, rawPath string, rawScale float64, target desktopCaptureRect) []desktopElement {
	if !desktopOCRWanted(p, els) || !ocr.Available() {
		return els
	}
	path, scale := rawPath, rawScale
	if path == "" {
		path = shot.SourcePath
		scale = 1
	}
	if path == "" {

		// Spill the returned image so the backend can read it.
		if tmp, err := spillImage(shot); err == nil {
			defer os.Remove(tmp)
			path = tmp
			scale = float64(target.W) / float64(maxInt(shot.Width, 1))
		}
	}
	if path == "" {
		return els
	}
	lines, err := ocr.RecognizeFile(ctx, path)
	if err != nil {
		return els
	}
	if scale <= 0 {
		scale = 1
	}
	out := append([]desktopElement{}, els...)
	for _, l := range lines {
		if l.W <= 0 || l.H <= 0 {
			continue
		}
		e := desktopElement{
			Role:  "ocr_text",
			Label: l.Text,
			X:     float64(target.X) + l.X*scale,
			Y:     float64(target.Y) + l.Y*scale,
			W:     l.W * scale,
			H:     l.H * scale,
		}
		if desktopElementCovered(e, out) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func spillImage(shot ResultImage) (string, error) {
	ext := ".png"
	if shot.MIME == imageMIMEJPEG {
		ext = ".jpg"
	}
	tmp, err := os.CreateTemp("", "ggcode-ocr-*"+ext)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(shot.Base64)
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	tmp.Close()
	return tmp.Name(), nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// desktopElementCovered reports whether an element's centre already lies on
// a labelled accessibility element (the AX label is the better one).
func desktopElementCovered(e desktopElement, els []desktopElement) bool {
	cx, cy := e.X+e.W/2, e.Y+e.H/2
	for _, o := range els {
		if o.Label == "" || !o.hasFrame() {
			continue
		}
		if cx >= o.X && cx <= o.X+o.W && cy >= o.Y && cy <= o.Y+o.H {
			return true
		}
	}
	return false
}

// desktopContainerRoles are structural nodes (windows, groups, scroll
// areas...). They are never click targets, so the compact observation leaves
// them out and keeps the @d numbering dense; observe "full" still shows them.
// Keys are shortDesktopRole forms (AX prefix dropped, lowercased).
var desktopContainerRoles = map[string]bool{
	"window": true, "group": true, "scrollarea": true, "application": true,
	"menubar": true, "toolbar": true, "splitgroup": true, "layoutarea": true,
	"browser": true, "outline": true, "list": true, "table": true, "tabgroup": true,
	"drawer": true, "sheet": true, "radiogroup": true, "scrollbar": true, "valueindicator": true,
	"busyindicator": true, "progressindicator": true, "ruler": true, "splitter": true,
	"menu": true, "pane": true, "titlebar": true, "statusbar": true, "separator": true,
}

func filterDesktopContainerRoles(els []desktopElement) []desktopElement {
	out := make([]desktopElement, 0, len(els))
	for _, e := range els {
		if desktopContainerRoles[shortDesktopRole(e.Role)] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// renderDesktopElements formats interactive elements first (then labelled
// static text), capping the list and reporting how many were left out.
// Coordinates are rendered in the observation image's frame (view).
// desktopValuePreviewRunes bounds a field value shown in the element list.
const desktopValuePreviewRunes = 60

// desktopValuePreview shortens a field value for the element list.
func desktopValuePreview(v string) string {
	r := []rune(v)
	if len(r) <= desktopValuePreviewRunes {
		return v
	}
	return string(r[:desktopValuePreviewRunes]) + "..."
}

func renderDesktopElements(els []desktopElement, cap int, view desktopView) ([]string, int) {
	var interactive, other []desktopElement
	for _, e := range els {
		if e.Ref == "" {
			continue
		}
		if e.Interactive {
			interactive = append(interactive, e)
		} else if e.Label != "" {
			other = append(other, e)
		}
	}

	// Document order inside each group; interactive elements come first.
	shown := append(append([]desktopElement{}, interactive...), other...)
	hidden := len(shown) - cap
	if hidden < 0 {
		hidden = 0
	}
	if len(shown) > cap {
		shown = shown[:cap]
	}
	lines := make([]string, 0, len(shown))
	for _, e := range shown {
		role := shortDesktopRole(e.Role)
		ix, iy, iw, ih := view.init(e)
		line := fmt.Sprintf("%s %-11s %s center (%d,%d) %dx%d",
			e.Ref, role, desktopLabelQuote(e.Label), int(ix+iw/2), int(iy+ih/2), int(iw), int(ih))
		if acts := desktopShortActions(e.Actions); acts != "" {
			line += " ax:" + acts
		}
		if e.Value != "" && !e.Secure {
			line += " value=" + strconv.Quote(desktopValuePreview(e.Value))
		}
		lines = append(lines, line)
	}
	return lines, hidden
}

func shortDesktopRole(role string) string {
	r := strings.TrimPrefix(strings.ToLower(role), "ax")
	r = strings.ReplaceAll(r, " ", "_")
	if r == "" {
		r = "element"
	}
	return r
}

func desktopLabelQuote(label string) string {
	label = strings.Join(strings.Fields(label), " ")
	const maxLabel = 60
	if len(label) > maxLabel {
		label = label[:maxLabel-1] + "…"
	}
	if label == "" {
		return ""
	}
	return fmt.Sprintf("%q", label)
}

// desktopMatch is one element of a find_element result.
type desktopMatch struct {
	Role  string `json:"role"`
	Label string `json:"label"`
	Frame *struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
		W float64 `json:"w"`
		H float64 `json:"h"`
	} `json:"frame"`
	Center []int `json:"center"`
}

func parseDesktopElementMatches(content string) ([]desktopMatch, error) {
	var matches []desktopMatch
	err := json.Unmarshal([]byte(content), &matches)
	return matches, err
}

func countFramed(matches []desktopMatch) int {
	n := 0
	for _, m := range matches {
		if m.Frame != nil && m.Frame.W > 0 && m.Frame.H > 0 {
			n++
		}
	}
	return n
}

// pickDesktopMatch selects the index-th framed match (1-based) or, for
// index 0, the smallest-area one (a button inside a large panel wins).
func pickDesktopMatch(matches []desktopMatch, index int) (desktopMatch, bool) {
	if index >= 1 {
		n := 0
		for _, m := range matches {
			if m.Frame == nil || m.Frame.W <= 0 || m.Frame.H <= 0 {
				continue
			}
			n++
			if n == index {
				return m, true
			}
		}
		return desktopMatch{}, false
	}
	best := -1
	var bestArea float64
	for i, m := range matches {
		if m.Frame != nil && m.Frame.W > 0 && m.Frame.H > 0 {
			area := m.Frame.W * m.Frame.H
			if best == -1 || area < bestArea {
				best, bestArea = i, area
			}
		}
	}
	if best < 0 {
		return desktopMatch{}, false
	}
	return matches[best], true
}

// renderDesktopSnapshotJSON keeps the historical snapshot_ui shape
// (role, label, frame, enabled, depth, path) and adds ref + center.
func renderDesktopSnapshotJSON(els []desktopElement, truncated bool) (string, error) {
	type frame struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
		W float64 `json:"w"`
		H float64 `json:"h"`
	}
	type out struct {
		Role    string `json:"role"`
		Label   string `json:"label"`
		Frame   *frame `json:"frame"`
		Enabled bool   `json:"enabled"`
		Depth   int    `json:"depth"`
		Path    string `json:"path"`
		Ref     string `json:"ref,omitempty"`
		Center  []int  `json:"center,omitempty"`
		Notes   string `json:"notes,omitempty"`
		// Actions the element supports (what a background click can do) and a
		// text field's content (never a secure field's).
		Actions []string `json:"actions,omitempty"`
		Value   string   `json:"value,omitempty"`
	}
	outEls := make([]out, 0, len(els)+1)
	for _, e := range els {
		o := out{Role: e.Role, Label: e.Label, Enabled: e.Enabled, Depth: e.Depth, Path: e.Path, Ref: e.Ref, Actions: e.Actions}
		if !e.Secure {
			o.Value = desktopValuePreview(e.Value)
		}
		if e.hasFrame() {
			o.Frame = &frame{e.X, e.Y, e.W, e.H}
			o.Center = []int{e.centerX(), e.centerY()}
		}
		outEls = append(outEls, o)
	}
	if truncated {
		outEls = append(outEls, out{Role: "AXGroup", Label: "[truncated: element walk hit its time/node budget; large containers were skipped — use the screenshot for them]"})
	}
	b, err := json.MarshalIndent(outEls, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}
