package tool

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/screen"
)

// Platform-independent in-process input. Every helper is built on
// nativeInput / nativeMainDisplay / nativeKeyComboEvents, which each platform
// provides (a stub reports unusable so the caller keeps its legacy path).
// Coordinates are global logical points (DirectMapping), the space the tool's
// actions use.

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
	// A constant capacity: size arithmetic on len()/steps trips CodeQL's
	// go/allocation-size-overflow, and appends grow the slice anyway.
	evs := make([]screen.Event, 0, 32)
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
	// Constant capacity: see nativeDragEvents.
	out := make([]screen.Event, 0, 16)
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
	// Constant capacity: see nativeDragEvents.
	out := make([]screen.Event, 0, 16)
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

// nativeDesktopAction runs one input action through the planner and the
// in-process backend. handled=false means "not an input action, or no usable
// in-process input on this platform": the caller keeps its own
// implementation, including its platform-specific error messages.
func nativeDesktopAction(ctx context.Context, p desktopParams) (Result, bool, error) {
	if nativeInput() == nil {
		return Result{}, false, nil
	}
	switch p.Action {
	case "click", "double_click", "triple_click", "right_click", "middle_click":
		button, count := p.Button, 1
		switch p.Action {
		case "double_click":
			count = 2
		case "triple_click":
			count = 3
		case "right_click":
			button = "right"
		case "middle_click":
			button = "middle"
		}
		button = strings.ToLower(strings.TrimSpace(button))
		if button == "" {
			button = "left"
		}
		if button != "left" && button != "right" && button != "middle" {
			return Result{IsError: true, Content: fmt.Sprintf("unknown button %q (left, right, middle)", button)}, true, nil
		}
		return nativeCommand(ctx, screen.Command{Verb: "click", X: float64(p.X), Y: float64(p.Y), Button: button, Count: count})

	case "mouse_down", "mouse_up":
		button := strings.ToLower(strings.TrimSpace(p.Button))
		switch button {
		case "", "left":
			button = "left"
		case "right", "middle":
		default:
			return Result{}, true, fmt.Errorf("unknown button %q (left, right, middle)", button)
		}
		ev := screen.Event{Kind: screen.EventMouseUp, HasPos: true, X: float64(p.X), Y: float64(p.Y), Button: button, ClickState: 1}
		if p.Action == "mouse_down" {
			ev.Kind = screen.EventMouseDown
		}
		return nativePostEvents(ctx, []screen.Event{ev})

	case "move":
		return nativeCommand(ctx, screen.Command{Verb: "move", X: float64(p.X), Y: float64(p.Y)})

	case "drag":
		return nativePostEvents(ctx, nativeDragEvents(p.X, p.Y, p.ToX, p.ToY, p.Duration))

	case "scroll":
		return nativePostEvents(ctx, nativeScrollEvents(p.X, p.Y, p.Direction, p.Amount))

	case "modifier_click":
		mods, err := normalizeModifiers(p.Text)
		if err != nil {
			return Result{}, true, err
		}
		button := strings.ToLower(strings.TrimSpace(p.Button))
		switch button {
		case "", "left", "right", "middle":
		default:
			return Result{}, true, fmt.Errorf("unsupported button %q (supported: left, right, middle)", button)
		}
		evs, ok := nativeModifierClickEvents(p.X, p.Y, mods, button)
		if !ok {
			return Result{}, false, nil
		}
		return nativePostEvents(ctx, evs)

	case "type":
		if err := desktopTypePrelude(ctx, p); err != nil {
			return Result{}, true, err
		}
		return nativeCommand(ctx, screen.Command{Verb: "type", Text: p.Text})

	case "key_press", "key_combo":
		combo := strings.TrimSpace(p.Text)
		if combo == "" {
			return Result{}, true, fmt.Errorf("empty key combo")
		}
		parts := strings.Split(combo, "+")
		if strings.TrimSpace(parts[len(parts)-1]) == "" {
			return Result{}, true, fmt.Errorf("key combo %q ends with an empty key (trailing \"+\"?)", p.Text)
		}
		evs, ok := nativeKeyComboEvents(parts)
		if !ok {
			return Result{}, false, nil
		}
		return nativePostEvents(ctx, evs)

	case "hold_key":
		duration, err := holdKeyDurationClamp(p.Duration)
		if err != nil {
			return Result{}, true, err
		}
		var mods []string
		for _, part := range strings.Split(p.Text, "+") {
			part = strings.ToLower(strings.TrimSpace(part))
			if !screen.IsModifier(part) {
				return Result{}, false, nil
			}
			mods = append(mods, screen.NormalizeKey(part))
		}
		if len(mods) == 0 {
			return Result{}, false, nil
		}
		evs, ok := nativeHoldKeyEvents(mods, duration)
		if !ok {
			return Result{}, false, nil
		}
		return nativePostEvents(ctx, evs)
	}
	return Result{}, false, nil
}
