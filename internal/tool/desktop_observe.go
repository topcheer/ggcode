package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/safego"
)

// Observation after a state-changing desktop action (#observe): the action's
// result carries a screenshot at the primary display's LOGICAL resolution
// (image pixel == click coordinate) plus a compact list of the frontmost
// app's interactive elements with @d refs, so the next step needs no extra
// screenshot / snapshot_ui round trip.

// desktopObserveElementCap bounds the compact element list (tokens per step);
// observe "full" returns the whole tree regardless.
const desktopObserveElementCap = 40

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
}

func (e desktopElement) centerX() int { return int(e.X + e.W/2) }
func (e desktopElement) centerY() int { return int(e.Y + e.H/2) }
func (e desktopElement) hasFrame() bool {
	return e.W > 0 && e.H > 0
}

type desktopFrontmostInfo struct {
	App       string
	Window    string
	Elements  []desktopElement
	Truncated bool
}

type desktopWalkResult struct {
	info desktopFrontmostInfo
	err  error
}

// desktopRefs holds the @d refs of the last snapshot_ui / observation. Refs
// are renumbered by every new snapshot, exactly like the browser tool's @e.
type desktopRefRegistry struct {
	mu      sync.Mutex
	byRef   map[string]desktopElement
	lastGen int
}

var desktopRefs = &desktopRefRegistry{byRef: map[string]desktopElement{}}

// storeDesktopRefs numbers every framed element @d1.., replaces the registry
// and returns the elements with their refs filled in.
func storeDesktopRefs(els []desktopElement) []desktopElement {
	desktopRefs.mu.Lock()
	defer desktopRefs.mu.Unlock()
	desktopRefs.byRef = make(map[string]desktopElement, len(els))
	desktopRefs.lastGen++
	n := 0
	for i := range els {
		if !els[i].hasFrame() {
			els[i].Ref = ""
			continue
		}
		n++
		els[i].Ref = fmt.Sprintf("@d%d", n)
		desktopRefs.byRef[els[i].Ref] = els[i]
	}
	return els
}

func resolveDesktopRef(ref string) (int, int, bool) {
	desktopRefs.mu.Lock()
	defer desktopRefs.mu.Unlock()
	e, ok := desktopRefs.byRef[strings.TrimSpace(ref)]
	if !ok || !e.hasFrame() {
		return 0, 0, false
	}
	return e.centerX(), e.centerY(), true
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

// desktopActionChangesState reports whether an action can alter what is on
// screen and therefore deserves an observation.
func desktopActionChangesState(action string) bool {
	switch action {
	case "click", "double_click", "triple_click", "right_click", "middle_click", "modifier_click",
		"drag", "scroll", "type", "key_press", "key_combo", "hold_key", "mouse_up",
		"focus_window", "close_window", "minimize_window", "maximize_window", "set_window_bounds",
		"launch_app", "quit_app", "open", "menu_select", "find_and_click", "wait_and_click":
		return true
	}
	return false
}

// observeDesktopAfter appends the observation to a successful state-changing
// action's result. Failures of the observation itself are reported inline and
// never mask the action's own outcome.
func observeDesktopAfter(ctx context.Context, p desktopParams, res Result) Result {
	if res.IsError || p.Observe == "none" || !desktopActionChangesState(p.Action) {
		return res
	}

	if p.SettleMs > 0 {
		select {
		case <-ctx.Done():
			return res
		case <-time.After(time.Duration(p.SettleMs) * time.Millisecond):
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "\n\nObserved %dms after %s", p.SettleMs, p.Action)
	if p.Ref != "" {
		fmt.Fprintf(&sb, " on %s (center %d,%d)", p.Ref, p.X, p.Y)
	}

	w, h, scale, sizeErr := desktopPrimaryLogicalSize(ctx)
	if sizeErr == nil && w > 0 {
		fmt.Fprintf(&sb, "\nPrimary display: %dx%d logical points", w, h)
		if scale > 0 && scale != 1 {
			fmt.Fprintf(&sb, " (scale %.1f)", scale)
		}
	}

	// The accessibility walk and the screenshot are independent read-only
	// processes; run them concurrently so the observation costs roughly the
	// slower of the two instead of their sum.
	var walkCh chan desktopWalkResult
	if p.Observe != "screenshot" {
		walkCh = make(chan desktopWalkResult, 1)
		safego.Go("desktop-observe-walk", func() {
			info, err := desktopFrontmostElements(ctx, p.MaxDepth)
			walkCh <- desktopWalkResult{info: info, err: err}
		})
	}

	shot, shotErr := captureDesktopObserve(ctx, w)
	if shotErr != nil {
		fmt.Fprintf(&sb, "\nScreenshot failed: %v", shotErr)
	} else {
		res.Images = append(res.Images, shot)
		fmt.Fprintf(&sb, "\nScreenshot %dx%d: 1 image pixel = 1 logical point, so a pixel (px,py) in the image IS the click coordinate (x,y).",
			shot.Width, shot.Height)
	}

	if walkCh == nil {
		res.Content += sb.String()
		return res
	}
	walk := <-walkCh
	if walk.err != nil {
		fmt.Fprintf(&sb, "\nElement list unavailable: %v", walk.err)
		res.Content += sb.String()
		return res
	}
	info := walk.info
	if info.App != "" {
		fmt.Fprintf(&sb, "\nFrontmost: %s", info.App)
		if info.Window != "" {
			fmt.Fprintf(&sb, " %q", info.Window)
		}
	}
	els := storeDesktopRefs(filterDesktopContainerRoles(info.Elements))
	lines, hidden := renderDesktopElements(els, desktopObserveElementCap)
	if len(lines) > 0 {
		sb.WriteString("\nElements (center coordinates; refs valid until the next snapshot_ui/observation):")
		for _, l := range lines {
			sb.WriteString("\n  " + l)
		}
	}
	if hidden > 0 {
		fmt.Fprintf(&sb, "\n  (+%d more elements; observe \"full\" for the whole tree)", hidden)
	}
	if info.Truncated {
		sb.WriteString("\n  [element walk truncated by time/node budget]")
	}
	res.Content += sb.String()
	return res
}

// captureDesktopObserve screenshots the primary display and downscales it to
// the display's logical width so the image maps 1:1 onto click coordinates.
func captureDesktopObserve(ctx context.Context, logicalW int) (ResultImage, error) {
	opts := image.ScreenshotOptions{Format: "png"}
	if logicalW > 0 {
		opts.MaxWidth = logicalW
		opts.Display = desktopObserveDisplayIndex()
	}
	result, err := image.CaptureScreen(opts)
	if err != nil {
		return ResultImage{}, err
	}
	img := result.Image
	return ResultImage{
		MIME:       img.MIME,
		Base64:     image.EncodeBase64(img),
		Width:      img.Width,
		Height:     img.Height,
		SourcePath: result.SavedPath,
	}, nil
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
func renderDesktopElements(els []desktopElement, cap int) ([]string, int) {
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
		line := fmt.Sprintf("%s %-11s %s center (%d,%d) %dx%d",
			e.Ref, role, desktopLabelQuote(e.Label), e.centerX(), e.centerY(), int(e.W), int(e.H))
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
	}
	outEls := make([]out, 0, len(els)+1)
	for _, e := range els {
		o := out{Role: e.Role, Label: e.Label, Enabled: e.Enabled, Depth: e.Depth, Path: e.Path, Ref: e.Ref}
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
