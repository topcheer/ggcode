//go:build darwin

package tool

import (
	"context"
	"fmt"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// Native desktop backends (internal/screen/mac, cgo). Each helper reports
// handled=false when the bridge is unavailable (CGO_ENABLED=0 stub) or the
// Accessibility permission is not granted, so the caller keeps its existing
// swift/osascript path as the fallback.

// nativeInput returns the in-process CGEvent backend when usable.
func nativeInput() screen.InputBackend {
	if !mac.Permissions().Accessibility {
		return nil
	}
	return mac.NewInput()
}

// nativeMainDisplay returns the primary display geometry from the bridge.
func nativeMainDisplay() (screen.DisplayGeometry, bool) {
	d, err := mac.MainDisplay()
	if err != nil || d.WidthPt <= 0 || d.HeightPt <= 0 {
		return screen.DisplayGeometry{}, false
	}
	return d, true
}

// nativePostEvents posts planned events in-process.
func nativePostEvents(ctx context.Context, evs []screen.Event) (Result, bool, error) {
	in := nativeInput()
	if in == nil {
		return Result{}, false, nil
	}
	if err := screen.PostAll(ctx, in, evs); err != nil {
		return Result{}, true, fmt.Errorf("native input failed: %w", err)
	}
	return Result{Content: "OK"}, true, nil
}

// nativeCommand plans one command and posts it in-process. Coordinates are
// global logical points (DirectMapping), the space the tool's actions use.
func nativeCommand(ctx context.Context, cmd screen.Command) (Result, bool, error) {
	if nativeInput() == nil {
		return Result{}, false, nil
	}
	var m *screen.Mapping
	if screen.IsPointerVerb(cmd.Verb) {
		d, ok := nativeMainDisplay()
		if !ok {
			return Result{}, false, nil
		}
		dm := screen.DirectMapping(d.WidthPt, d.HeightPt)
		m = &dm
	}
	evs, err := screen.PlanEvents(cmd, m, &screen.HeldState{})
	if err != nil {
		return Result{}, true, err
	}
	return nativePostEvents(ctx, evs)
}

// nativeDragEvents mirrors the legacy drag pacing: durationMs/8 steps of 8 ms
// (clamped to 2..250), and for durationMs <= 0 a single drag to the end point.
func nativeDragEvents(x, y, toX, toY, durationMs int) []screen.Event {
	x1, y1 := float64(x), float64(y)
	x2, y2 := float64(toX), float64(toY)
	steps := 0
	if durationMs > 0 {
		steps = durationMs / 8
		if steps < 2 {
			steps = 2
		}
		if steps > 250 {
			steps = 250
		}
	}
	evs := make([]screen.Event, 0, 4+2*steps)
	evs = append(evs,
		screen.Event{Kind: screen.EventMouseMove, HasPos: true, X: x1, Y: y1},
		screen.Event{Kind: screen.EventMouseDown, HasPos: true, X: x1, Y: y1, Button: "left", ClickState: 1},
	)
	if steps == 0 {
		evs = append(evs, screen.Event{Kind: screen.EventMouseDrag, HasPos: true, X: x2, Y: y2, Button: "left"})
	} else {
		for i := 1; i <= steps; i++ {
			t := float64(i) / float64(steps)
			evs = append(evs, screen.Event{Kind: screen.EventMouseDrag, HasPos: true, X: x1 + (x2-x1)*t, Y: y1 + (y2-y1)*t, Button: "left"})
			if i < steps {
				evs = append(evs, screen.Event{Kind: screen.EventSleep, MS: 8})
			}
		}
	}
	evs = append(evs, screen.Event{Kind: screen.EventMouseUp, HasPos: true, X: x2, Y: y2, Button: "left", ClickState: 1})
	return evs
}

// nativeScrollEvents builds the scroll plan: move to the point, then a line
// scroll (up/down -> CGEvent line sign).
func nativeScrollEvents(x, y int, direction string, amount int) []screen.Event {
	lines := amount
	if direction == "down" {
		lines = -lines
	}
	evs := []screen.Event{
		{Kind: screen.EventMouseMove, HasPos: true, X: float64(x), Y: float64(y)},
		{Kind: screen.EventScroll, HasPos: true, X: float64(x), Y: float64(y), DY: lines},
	}
	return evs
}

// nativeModifierClickEvents holds the modifiers, clicks, then releases them:
// PlanEvents carries the held set into the click events' modifiers.
func nativeModifierClickEvents(x, y int, mods []string, button string) ([]screen.Event, bool) {
	d, ok := nativeMainDisplay()
	if !ok {
		return nil, false
	}
	dm := screen.DirectMapping(d.WidthPt, d.HeightPt)
	held := &screen.HeldState{}
	out := make([]screen.Event, 0, len(mods)*2+3)
	for _, m := range mods {
		evs, err := screen.PlanEvents(screen.Command{Verb: "hold", Key: m}, &dm, held)
		if err != nil {
			return nil, false
		}
		out = append(out, evs...)
	}
	evs, err := screen.PlanEvents(screen.Command{Verb: "click", X: float64(x), Y: float64(y), Button: button}, &dm, held)
	if err != nil {
		return nil, false
	}
	out = append(out, evs...)
	out = append(out, screen.ReleaseAll(held)...)
	return out, true
}

// nativeHoldKeyEvents holds the modifier chord for durationMs and lets go.
func nativeHoldKeyEvents(mods []string, durationMs int) ([]screen.Event, bool) {
	held := &screen.HeldState{}
	out := make([]screen.Event, 0, len(mods)*2+1)
	for _, m := range mods {
		evs, err := screen.PlanEvents(screen.Command{Verb: "hold", Key: m}, nil, held)
		if err != nil {
			return nil, false
		}
		out = append(out, evs...)
	}
	out = append(out, screen.Event{Kind: screen.EventSleep, MS: durationMs})
	out = append(out, screen.ReleaseAll(held)...)
	return out, true
}

// nativeKeyComboEvents plans a key chord in-process when every key name is
// known to the macOS key table. ok=false keeps the legacy AppleScript path
// (literal keystrokes, unknown-key error messages).
func nativeKeyComboEvents(parts []string) ([]screen.Event, bool) {
	if len(parts) == 0 {
		return nil, false
	}
	keys := make([]string, 0, len(parts))
	for _, p := range parts {
		k := screen.NormalizeKey(p)
		if k == "" {
			return nil, false
		}
		if _, ok := mac.KeyCode(k); !ok {
			return nil, false
		}
		keys = append(keys, k)
	}
	evs, err := screen.PlanEvents(screen.Command{Verb: "press", Keys: keys}, nil, &screen.HeldState{})
	if err != nil {
		return nil, false
	}
	return evs, true
}

// desktopFrontmostElementsNative walks the frontmost app's accessibility tree
// through the native bridge. ok=false falls back to the JXA walker.
func desktopFrontmostElementsNative(maxDepth int) (desktopFrontmostInfo, bool) {
	if !mac.Permissions().Accessibility {
		return desktopFrontmostInfo{}, false
	}
	if maxDepth <= 0 {
		maxDepth = 8
	}
	opts := mac.AXOptions{
		MaxDepth: maxDepth,
		MaxNodes: desktopWalkMaxNodes,
		ChildCap: desktopWalkChildCap,
		Budget:   time.Duration(desktopWalkBudgetMs) * time.Millisecond,
	}
	res, err := mac.AXTree(opts)
	if err != nil {
		return desktopFrontmostInfo{}, false
	}
	els := make([]desktopElement, 0, len(res.Elements))
	for _, el := range res.Elements {
		els = append(els, desktopElement{
			Role: el.Role, Label: el.Label,
			X: el.X, Y: el.Y, W: el.W, H: el.H,
			Depth: el.Depth, Enabled: el.Enabled, Path: el.Path, Interactive: el.Interactive,
		})
	}
	if d, ok := nativeMainDisplay(); ok {
		cacheDesktopPrimarySize(int(d.WidthPt), int(d.HeightPt), d.Scale)
	}
	return desktopFrontmostInfo{App: res.App, Window: res.Window, Elements: els, Truncated: res.Truncated}, true
}
