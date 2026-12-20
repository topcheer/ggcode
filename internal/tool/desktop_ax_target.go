package tool

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// desktopBackgroundPressTarget presses the element a coordinate or a text
// names: the target app is walked afresh (coordinates from an old picture go
// stale), the element is found in the tree, and the press goes through
// accessibility like a ref would. wait_and_click polls until the element
// appears (timeout_ms). Nothing is posted.
func desktopBackgroundPressTarget(ctx context.Context, p desktopParams) (Result, bool) {
	deadline := time.Now()
	if p.Action == "wait_and_click" {
		deadline = time.Now().Add(time.Duration(p.TimeoutMs) * time.Millisecond)
	}
	var last string
	for {
		info, err := desktopAppElements(ctx, p.MaxDepth, p.appPID)
		if err != nil {
			last = err.Error()
		} else {
			els := storeDesktopRefs(info.Elements)
			var e desktopElement
			var ok bool
			if p.Action == "click" {
				e, ok = desktopHitTest(els, p.X, p.Y)
				if !ok {
					last = fmt.Sprintf("no element of %s lies at (%d,%d) - observe again (coordinates from an old picture go stale), or use mode=drive for a real pointer event", info.App, p.X, p.Y)
				}
			} else {
				e, ok = desktopTextMatch(els, p.Text, p.Index)
				if !ok {
					last = fmt.Sprintf("no UI element of %s matching %q", info.App, p.Text)
				}
			}
			if ok {
				snap, _ := desktopAXSnapshot()
				if snap == nil || e.AX < 0 {
					return Result{IsError: true, Content: fmt.Sprintf("background %s: %s %q has no element handle (the walk kept none); use mode=drive for a real pointer event", p.Action, e.Role, e.Label)}, true
				}
				line, perr := desktopBackgroundPress(snap, e)
				if perr != nil {
					return Result{IsError: true, Content: fmt.Sprintf("background %s: %v", p.Action, perr)}, true
				}
				if p.Action != "click" {
					line = fmt.Sprintf("found %q among the elements of %s: %s", strings.TrimSpace(p.Text), info.App, line)
				}
				return Result{Content: line}, true
			}
		}
		if p.Action != "wait_and_click" || time.Now().After(deadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	return Result{IsError: true, Content: fmt.Sprintf("background %s: %s", p.Action, last)}, true
}

// desktopBackgroundPress presses an element through accessibility; a text
// field has no press, so it is focused instead (the app stays in the
// background) and a following type lands in it.
func desktopBackgroundPress(snap axActions, e desktopElement) (string, error) {
	what := fmt.Sprintf("%s (%s %s at %d,%d %dx%d)", e.Ref, shortDesktopRole(e.Role), desktopLabelQuote(e.Label), int(e.X), int(e.Y), int(e.W), int(e.H))
	if err := snap.Press(e.AX); err == nil {
		return fmt.Sprintf("pressed %s through accessibility - no pointer event, nothing raised", what), nil
	} else if desktopIsTextRole(e.Role) {
		if ferr := snap.SetFocused(e.AX, true); ferr == nil {
			return fmt.Sprintf("focused %s through accessibility - the element has no press action, a following type lands in it", what), nil
		}
	}
	return "", fmt.Errorf("%s %s has no press action here (a real pointer event needs mode=drive)", e.Role, desktopLabelQuote(e.Label))
}

// desktopElementCanPress reports whether the walk saw a press action on the
// element (or an interactive element whose actions were not enumerated).
func desktopElementCanPress(e desktopElement) bool {
	for _, a := range e.Actions {
		if a == "AXPress" {
			return true
		}
	}
	return e.Interactive && len(e.Actions) == 0
}

// desktopHitTest returns the element a screen point lies in: the smallest
// one that can be pressed (or focused, for a text field), else the smallest
// one at all, else none. Walk coordinates are screen points, like x/y.
func desktopHitTest(els []desktopElement, x, y int) (desktopElement, bool) {
	var best, smallest desktopElement
	haveBest, haveSmallest := false, false
	for _, e := range els {
		if e.AX < 0 || !e.hasFrame() {
			continue
		}
		inside := float64(x) >= e.X && float64(x) < e.X+e.W && float64(y) >= e.Y && float64(y) < e.Y+e.H
		if !inside {
			continue
		}
		if !haveSmallest || e.W*e.H < smallest.W*smallest.H {
			smallest, haveSmallest = e, true
		}
		canAct := desktopElementCanPress(e) || desktopIsTextRole(e.Role)
		if canAct && (!haveBest || e.W*e.H < best.W*best.H) {
			best, haveBest = e, true
		}
	}
	if haveBest {
		return best, true
	}
	return smallest, haveSmallest
}

// desktopTextMatch finds the element a text names the way find_element does
// (role + label contains the text); elements that can be pressed win over
// the containers that merely carry the label. index is 1-based, 0 = the
// smallest-area match.
func desktopTextMatch(els []desktopElement, text string, index int) (desktopElement, bool) {
	needle := strings.ToLower(strings.TrimSpace(text))
	var matches, pressable []desktopElement
	for _, e := range els {
		if e.AX < 0 || !e.hasFrame() || needle == "" {
			continue
		}
		if !strings.Contains(strings.ToLower(e.Role+" "+e.Label), needle) {
			continue
		}
		matches = append(matches, e)
		if desktopElementCanPress(e) || desktopIsTextRole(e.Role) {
			pressable = append(pressable, e)
		}
	}
	if len(pressable) > 0 {
		matches = pressable
	}
	if len(matches) == 0 {
		return desktopElement{}, false
	}
	if index >= 1 {
		if index > len(matches) {
			return desktopElement{}, false
		}
		return matches[index-1], true
	}
	best := matches[0]
	for _, e := range matches[1:] {
		if e.W*e.H < best.W*best.H {
			best = e
		}
	}
	return best, true
}
