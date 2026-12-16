//go:build darwin

package tool

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

func executeDesktopControl(ctx context.Context, p desktopParams) (Result, error) {
	switch p.Action {

	case "click":

		return mouseClick(ctx, p.X, p.Y, p.Button, 1)
	case "double_click":
		return mouseClick(ctx, p.X, p.Y, p.Button, 2)
	case "triple_click":
		return mouseClick(ctx, p.X, p.Y, p.Button, 3)
	case "right_click":
		return mouseClick(ctx, p.X, p.Y, "right", 1)
	case "middle_click":
		return mouseClick(ctx, p.X, p.Y, "middle", 1)
	case "mouse_down", "mouse_up":
		return mouseButtonEvent(ctx, p.X, p.Y, p.Button, p.Action == "mouse_down")
	case "move":
		return mouseMove(ctx, p.X, p.Y)
	case "drag":
		return mouseDrag(ctx, p.X, p.Y, p.ToX, p.ToY, p.Duration)
	case "scroll":
		return mouseScroll(ctx, p.X, p.Y, p.Direction, p.Amount)
	case "modifier_click":
		return modifierClick(ctx, p.X, p.Y, p.Text, p.Button)

	case "type":
		if err := desktopTypePrelude(ctx, p); err != nil {
			return Result{}, err
		}
		return typeText(ctx, p.Text)
	case "key_press", "key_combo":
		return keyComboResult(ctx, p.Text)
	case "hold_key":
		return holdKey(ctx, p.Text, p.Duration)

	case "set_window_bounds":
		return setWindowBounds(ctx, p)
	case "list_windows":
		return listWindowsAppleScript(ctx)
	case "focus_window":
		return appleScriptResult(ctx, fmt.Sprintf(`
tell application %s
  activate
end tell`, applescriptQuote(p.Text)))
	case "close_window":
		return appleScriptResult(ctx, fmt.Sprintf(`
tell application %s
  close front window
end tell`, applescriptQuote(p.Text)))
	case "minimize_window":
		return appleScriptResult(ctx, fmt.Sprintf(`
tell application %s
  set miniaturized of front window to true
end tell`, applescriptQuote(p.Text)))
	case "maximize_window":

		return appleScriptResult(ctx, fmt.Sprintf(`
tell application %s
  set fullscreen of front window to true
end tell`, applescriptQuote(p.Text)))

	case "open":
		return openTarget(ctx, p)
	case "launch_app":
		return appleScriptResult(ctx, fmt.Sprintf(`
tell application %s
  activate
end tell`, applescriptQuote(p.Text)))
	case "quit_app":
		return appleScriptResult(ctx, fmt.Sprintf(`
tell application %s
  quit
end tell`, applescriptQuote(p.Text)))
	case "list_apps":
		return appleScriptResult(ctx, `
tell application "System Events"
  set output to ""
  repeat with proc in (every process whose background only is false)
    set output to output & (name of proc) & "\n"
  end repeat
  return output
end tell`)
	case "active_app":
		return appleScriptResult(ctx, `
tell application "System Events"
  return name of first process whose frontmost is true
end tell`)

	case "menu_select":
		return menuSelect(ctx, p)
	case "snapshot_ui":
		return snapshotUI(ctx, p.MaxDepth)
	case "find_element":
		return findElement(ctx, p.Text, p.MaxDepth)
	case "find_and_click":
		return findAndClick(ctx, p.Text, p.MaxDepth, p.Index)
	case "wait_and_click":
		return waitAndClick(ctx, p.Text, p.MaxDepth, p.TimeoutMs, p.Index)
	case "display_info":
		return displayInfo(ctx)
	case "mouse_position":
		return mousePosition(ctx)

	default:
		return Result{}, fmt.Errorf("unknown action: %s", p.Action)
	}
}

func mouseClick(ctx context.Context, x, y int, button string, count int) (Result, error) {

	button = strings.ToLower(strings.TrimSpace(button))
	if button == "" {
		button = "left"
	}
	if button != "left" && button != "right" && button != "middle" {
		return Result{IsError: true, Content: fmt.Sprintf("unknown button %q (left, right, middle)", button)}, nil
	}
	// Native CGEvent path (microseconds); falls back to swift -e below.
	if res, ok, err := nativeCommand(ctx, screen.Command{Verb: "click", X: float64(x), Y: float64(y), Button: button, Count: count}); ok {
		return res, err
	}
	downType := ".leftMouseDown"
	upType := ".leftMouseUp"
	if button == "right" {
		downType = ".rightMouseDown"
		upType = ".rightMouseUp"
	} else if button == "middle" {
		downType = ".otherMouseDown"
		upType = ".otherMouseUp"
	}

	swiftButton := ".left"
	if button == "middle" {
		swiftButton = ".center"
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
let point = CGPoint(x: %d, y: %d)
for _ in 0..<%d {
    let eDown = CGEvent(mouseEventSource: nil, mouseType: CGEventType%s,
                        mouseCursorPosition: point, mouseButton: CGMouseButton%s)
    eDown?.post(tap: .cghidEventTap)
    let eUp = CGEvent(mouseEventSource: nil, mouseType: CGEventType%s,
                      mouseCursorPosition: point, mouseButton: CGMouseButton%s)
    eUp?.post(tap: .cghidEventTap)
}
`, x, y, count, downType, swiftButton, upType, swiftButton))
}

func mouseButtonEvent(ctx context.Context, x, y int, button string, down bool) (Result, error) {
	typeStr := "Up"
	if down {
		typeStr = "Down"
	}
	switch button {
	case "", "left":
		button = "left"
	case "right", "middle":
	default:
		return Result{}, fmt.Errorf("unknown button %q (left, right, middle)", button)
	}
	// Native CGEvent path; falls back to swift -e below.
	ev := screen.Event{Kind: screen.EventMouseUp, HasPos: true, X: float64(x), Y: float64(y), Button: button, ClickState: 1}
	if down {
		ev.Kind = screen.EventMouseDown
	}
	if res, ok, err := nativePostEvents(ctx, []screen.Event{ev}); ok {
		return res, err
	}
	var swiftType, swiftBtn string
	switch button {
	case "left":
		swiftType = ".leftMouse" + typeStr
		swiftBtn = ".left"
	case "right":
		swiftType = ".rightMouse" + typeStr
		swiftBtn = ".left"
	case "middle":
		swiftType = ".otherMouse" + typeStr
		swiftBtn = ".center"
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
let point = CGPoint(x: %d, y: %d)
let e = CGEvent(mouseEventSource: nil, mouseType: CGEventType%s,
                mouseCursorPosition: point, mouseButton: CGMouseButton%s)
e?.post(tap: .cghidEventTap)
`, x, y, swiftType, swiftBtn))
}

func holdKey(ctx context.Context, keys string, durationMs int) (Result, error) {
	duration, err := holdKeyDurationClamp(durationMs)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(keys) == "" {
		return Result{}, fmt.Errorf("hold_key requires 'text' (key or combo like 'shift' or 'cmd+tab')")
	}

	var holdMods []string
	for _, p := range strings.Split(keys, "+") {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "cmd", "command", "meta", "super", "ctrl", "control", "alt", "option", "opt", "shift":
			holdMods = append(holdMods, screen.NormalizeKey(p))
		default:
			return Result{}, fmt.Errorf("hold_key supports modifier keys only (cmd/ctrl/alt/shift, optionally combined like 'cmd+shift'); System Events cannot hold ordinary key %q - use key_press for taps", p)
		}
	}

	// Native CGEvent path (hold, sleep, release); falls back to osascript below.
	if evs, ok := nativeHoldKeyEvents(holdMods, duration); ok {
		if res, handled, err := nativePostEvents(ctx, evs); handled {
			return res, err
		}
	}

	script := fmt.Sprintf(`
tell application "System Events"
  key down %s
  delay %f
  key up %s
end tell`, applescriptKeyLiteral(keys), float64(duration)/1000.0, applescriptKeyLiteral(keys))
	return appleScriptResult(ctx, script)
}

func applescriptKeyLiteral(keys string) string {
	parts := strings.Split(keys, "+")
	var tokens []string
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		switch p {
		case "cmd", "command", "meta", "super":
			tokens = append(tokens, "command down")
		case "ctrl", "control":
			tokens = append(tokens, "control down")
		case "alt", "option", "opt":
			tokens = append(tokens, "option down")
		case "shift":
			tokens = append(tokens, "shift down")
		default:
			tokens = append(tokens, p)
		}
	}
	if len(tokens) == 1 {
		return tokens[0]
	}
	return "{" + strings.Join(tokens, ", ") + "}"
}

func mouseMove(ctx context.Context, x, y int) (Result, error) {
	if res, ok, err := nativeCommand(ctx, screen.Command{Verb: "move", X: float64(x), Y: float64(y)}); ok {
		return res, err
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
let point = CGPoint(x: %d, y: %d)
let e = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved,
                mouseCursorPosition: point, mouseButton: .left)
e?.post(tap: .cghidEventTap)
`, x, y))
}

func mouseDrag(ctx context.Context, x, y, toX, toY, durationMs int) (Result, error) {
	steps := 0
	intervalMs := 8
	if durationMs > 0 {
		steps = durationMs / intervalMs
		if steps < 2 {
			steps = 2
		}
		if steps > 250 {
			steps = 250
		}
	}
	// Native CGEvent path; falls back to swift -e below.
	if res, ok, err := nativePostEvents(ctx, nativeDragEvents(x, y, toX, toY, durationMs)); ok {
		return res, err
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
import Foundation
let start = CGPoint(x: %d, y: %d)
let end = CGPoint(x: %d, y: %d)
let eDown = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown,
                    mouseCursorPosition: start, mouseButton: .left)
eDown?.post(tap: .cghidEventTap)
let steps = %d
let intervalMs = %d.0
if steps < 1 {
    // Instant drag: single move to the end point (legacy behavior).
    let eDrag = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDragged,
                        mouseCursorPosition: end, mouseButton: .left)
    eDrag?.post(tap: .cghidEventTap)
} else {
    for i in 1...steps {
        let t = Double(i) / Double(steps)
        let p = CGPoint(x: start.x + (end.x - start.x) * t,
                        y: start.y + (end.y - start.y) * t)
        let eDrag = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDragged,
                             mouseCursorPosition: p, mouseButton: .left)
        eDrag?.post(tap: .cghidEventTap)
        if i < steps {
            usleep(useconds_t(intervalMs * 1000))
        }
    }
}
let eUp = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp,
                  mouseCursorPosition: end, mouseButton: .left)
eUp?.post(tap: .cghidEventTap)
`, x, y, toX, toY, steps, intervalMs))
}

const scrollPixelsPerStep = 40

func mouseScroll(ctx context.Context, x, y int, direction string, amount int) (Result, error) {
	// Native CGEvent path; falls back to swift -e below.
	if res, ok, err := nativePostEvents(ctx, nativeScrollEvents(x, y, direction, amount)); ok {
		return res, err
	}
	yDelta := amount * scrollPixelsPerStep
	if direction == "down" {
		yDelta = -yDelta
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
let point = CGPoint(x: %d, y: %d)
let e = CGEvent(scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 1, wheel1: %d, wheel2: 0, wheel3: 0)
e?.location = point
e?.post(tap: .cghidEventTap)
`, x, y, yDelta))
}

func listWindowsAppleScript(ctx context.Context) (Result, error) {
	return appleScriptResult(ctx, `
tell application "System Events"
  set output to ""
  repeat with proc in (every process whose background only is false)
    set output to output & (name of proc) & "\n"
    repeat with w in windows of proc
      try
        set output to output & "  " & (name of w) & "\n"
      end try
    end repeat
  end repeat
  return output
end tell`)
}

func typeText(ctx context.Context, text string) (Result, error) {
	// Native CGEvent path; falls back to swift -e below.
	if res, ok, err := nativeCommand(ctx, screen.Command{Verb: "type", Text: text}); ok {
		return res, err
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
let text = "%s"
for char in text {
    let keyCode: CGKeyCode = 0
    let chars = Array(String(char).utf16)
    // Key down
    let eDown = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: true)
    eDown?.keyboardSetUnicodeString(stringLength: chars.count, unicodeString: chars)
    eDown?.post(tap: .cghidEventTap)
    // Key up
    let eUp = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: false)
    eUp?.keyboardSetUnicodeString(stringLength: chars.count, unicodeString: chars)
    eUp?.post(tap: .cghidEventTap)
}
`, swiftStringLiteral(text)))
}

func swiftStringLiteral(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u{%X}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func runSwiftCGEvent(ctx context.Context, code string) (Result, error) {
	cmd := exec.CommandContext(ctx, "swift", "-e", code)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return Result{}, fmt.Errorf("Swift CGEvent failed: %w\n%s (ensure app has Accessibility permission)", err, string(out))
	}
	return Result{Content: "OK"}, nil
}

func modifierClick(ctx context.Context, x, y int, modifiers, button string) (Result, error) {
	mods, err := normalizeModifiers(modifiers)
	if err != nil {
		return Result{}, err
	}

	downType, upType := ".leftMouseDown", ".leftMouseUp"
	swiftButton := ".left"
	switch button {
	case "right":
		downType, upType = ".rightMouseDown", ".rightMouseUp"
	case "middle":
		downType, upType = ".otherMouseDown", ".otherMouseUp"
		swiftButton = ".center"
	case "", "left":
	default:
		return Result{}, fmt.Errorf("unsupported button %q (supported: left, right, middle)", button)
	}

	var flags uint64
	for _, m := range mods {
		switch m {
		case "cmd":
			flags |= 1 << 20
		case "ctrl":
			flags |= 1 << 18
		case "alt":
			flags |= 1 << 19
		case "shift":
			flags |= 1 << 17
		case "fn":
			flags |= 1 << 23
		}
	}
	// Native CGEvent path (hold modifiers, click, release); falls back to swift -e below.
	if evs, ok := nativeModifierClickEvents(x, y, mods, button); ok {
		if res, handled, err := nativePostEvents(ctx, evs); handled {
			return res, err
		}
	}
	return runSwiftCGEvent(ctx, fmt.Sprintf(`
import CoreGraphics
let point = CGPoint(x: %d, y: %d)
let flags = CGEventFlags(rawValue: %d)
let eDown = CGEvent(mouseEventSource: nil, mouseType: %s,
                    mouseCursorPosition: point, mouseButton: %s)
eDown?.flags = flags
eDown?.post(tap: .cghidEventTap)
let eUp = CGEvent(mouseEventSource: nil, mouseType: %s,
                  mouseCursorPosition: point, mouseButton: %s)
eUp?.flags = flags
eUp?.post(tap: .cghidEventTap)
`, x, y, flags, downType, swiftButton, upType, swiftButton))
}

func mousePosition(ctx context.Context) (Result, error) {
	// Native cursor read (~1 us); falls back to swift -e below.
	if mac.Permissions().Accessibility {
		if x, y, err := mac.CursorPosition(); err == nil {
			return Result{Content: fmt.Sprintf("%d %d", int(x), int(y))}, nil
		}
	}
	cmd := exec.CommandContext(ctx, "swift", "-e", `
import CoreGraphics
import Foundation
let loc = CGEvent(source: nil)?.location ?? CGPoint(x: 0, y: 0)
// CGEvent.location is in global display (top-left origin) coordinates —
// the same logical-pixel space the click/move actions use.
print(Int(loc.x), Int(loc.y))
`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return Result{}, fmt.Errorf("Swift CGEvent failed: %w\n%s (ensure app has Accessibility permission)", err, string(out))
	}
	return Result{Content: strings.TrimSpace(string(out))}, nil
}

func openTarget(ctx context.Context, p desktopParams) (Result, error) {
	target := strings.TrimSpace(p.Text)
	if target == "" {
		return Result{}, fmt.Errorf("open requires 'text' (URL or file path)")
	}
	args := []string{target}
	if app := strings.TrimSpace(p.App); app != "" {
		args = append([]string{"-a", app}, args...)
	}
	cmd := exec.CommandContext(ctx, "open", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return Result{}, fmt.Errorf("open failed: %w\n%s", err, string(out))
	}
	return Result{Content: "OK: opened " + target}, nil
}

func setWindowBounds(ctx context.Context, p desktopParams) (Result, error) {
	if p.ToX <= 0 || p.ToY <= 0 {
		return Result{}, fmt.Errorf("set_window_bounds requires positive to_x (width) and to_y (height)")
	}

	target := "(first process whose frontmost is true)"
	if name := strings.TrimSpace(p.App); name != "" {
		target = fmt.Sprintf("(first application process whose name is %s)", applescriptQuote(name))
	}
	return appleScriptResult(ctx, fmt.Sprintf(`
tell application "System Events"
  tell %s
    set position of front window to {%d, %d}
    set size of front window to {%d, %d}
  end tell
end tell`, target, p.X, p.Y, p.ToX, p.ToY))
}

func menuSelect(ctx context.Context, p desktopParams) (Result, error) {
	script, err := buildMenuSelectScript(p)
	if err != nil {
		return Result{}, err
	}
	return appleScriptResult(ctx, script)
}

func buildMenuSelectScript(p desktopParams) (string, error) {
	parts, err := parseMenuPath(p.Text)
	if err != nil {
		return "", err
	}
	target := "(first process whose frontmost is true)"
	if name := strings.TrimSpace(p.App); name != "" {
		target = fmt.Sprintf("(first application process whose name is %s)", applescriptQuote(name))
	}
	var sb strings.Builder
	sb.WriteString(`
tell application "System Events"
  tell ` + target + `
    tell menu bar 1
`)

	sb.WriteString(fmt.Sprintf("      click menu bar item %s\n", applescriptQuote(parts[0])))

	for depth := 1; depth < len(parts); depth++ {
		var chain strings.Builder
		chain.WriteString(fmt.Sprintf("menu item %s of menu %s",
			applescriptQuote(parts[depth]), applescriptQuote(parts[depth-1])))
		for j := depth - 1; j >= 1; j-- {
			chain.WriteString(fmt.Sprintf(" of menu item %s of menu %s",
				applescriptQuote(parts[j]), applescriptQuote(parts[j-1])))
		}
		chain.WriteString(fmt.Sprintf(" of menu bar item %s", applescriptQuote(parts[0])))
		sb.WriteString(fmt.Sprintf("      click %s\n", chain.String()))
	}
	sb.WriteString("    end tell\n  end tell\nend tell")
	return sb.String(), nil
}

// snapshotUI returns the frontmost app's accessibility tree through the
// budgeted walker shared with observations (#observe): the pre-#observe
// walk had no time bound and could hang for 80s on a terminal grid. Every
// element carries a @d ref and a center so the next click can use ref=.
func snapshotUI(ctx context.Context, maxDepth int) (Result, error) {
	info, err := desktopFrontmostElements(ctx, maxDepth)
	if err != nil {
		return Result{}, err
	}
	els := storeDesktopRefs(info.Elements)
	content, err := renderDesktopSnapshotJSON(els, info.Truncated)
	if err != nil {
		return Result{}, err
	}
	return Result{Content: content}, nil
}

// findElement returns the elements whose role/label/value contains the
// search text (case-insensitive), numbered with @d refs.
func findElement(ctx context.Context, searchText string, maxDepth int) (Result, error) {
	info, err := desktopFrontmostElements(ctx, maxDepth)
	if err != nil {
		return Result{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(searchText))
	var matches []desktopElement
	for _, e := range info.Elements {
		hay := strings.ToLower(e.Role + " " + e.Label)
		if needle != "" && strings.Contains(hay, needle) {
			matches = append(matches, e)
		}
	}

	// Refs are per snapshot: number the full tree so a ref from a concurrent
	// snapshot_ui stays meaningful, then report the matching subset.
	all := storeDesktopRefs(info.Elements)
	byOriginal := make(map[desktopElement]string, len(all))
	for _, e := range all {
		byOriginal[desktopElement{Role: e.Role, Label: e.Label, X: e.X, Y: e.Y, W: e.W, H: e.H, Depth: e.Depth}] = e.Ref
	}
	for i := range matches {
		key := desktopElement{Role: matches[i].Role, Label: matches[i].Label, X: matches[i].X, Y: matches[i].Y, W: matches[i].W, H: matches[i].H, Depth: matches[i].Depth}
		matches[i].Ref = byOriginal[key]
	}
	if len(matches) == 0 {
		return Result{Content: "[]"}, nil
	}
	content, err := renderDesktopSnapshotJSON(matches, info.Truncated)
	if err != nil {
		return Result{}, err
	}
	return Result{Content: content}, nil
}

func findAndClick(ctx context.Context, searchText string, maxDepth, index int) (Result, error) {
	findRes, err := findElement(ctx, searchText, maxDepth)
	if err != nil {
		return Result{}, fmt.Errorf("find_element failed: %w", err)
	}

	matches, err := parseDesktopElementMatches(findRes.Content)
	if err != nil || len(matches) == 0 {
		return Result{Content: fmt.Sprintf("No UI element found matching %q", searchText)}, nil
	}

	m, ok := pickDesktopMatch(matches, index)
	if !ok {
		return Result{IsError: true, Content: fmt.Sprintf("%d framed matches for %q; index %d is out of range (index is 1-based, 0 = smallest)", countFramed(matches), searchText, index)}, nil
	}
	if !ok || m.Frame == nil {
		return Result{Content: fmt.Sprintf("Found %d matches for %q but none had clickable coordinates", len(matches), searchText)}, nil
	}

	cx := int(m.Frame.X + m.Frame.W/2)
	cy := int(m.Frame.Y + m.Frame.H/2)
	_, err = mouseClick(ctx, cx, cy, "left", 1)
	if err != nil {
		return Result{}, fmt.Errorf("click at (%d,%d) failed: %w", cx, cy, err)
	}
	return Result{Content: fmt.Sprintf("Found %q at (%d,%d) size %.0fx%.0f among %d match(es), clicked center (%d,%d)",
		m.Label, int(m.Frame.X), int(m.Frame.Y), m.Frame.W, m.Frame.H, countFramed(matches), cx, cy)}, nil
}

func waitAndClick(ctx context.Context, searchText string, maxDepth, timeoutMs, index int) (Result, error) {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	pollInterval := 200 * time.Millisecond

	lastDetail := ""
	for first := true; first || time.Now().Before(deadline); first = false {
		res, err := findAndClick(ctx, searchText, maxDepth, index)
		if err == nil && !strings.Contains(res.Content, "No UI element") && !strings.Contains(res.Content, "none had clickable") {
			return res, nil
		}

		if err != nil {
			lastDetail = fmt.Sprintf(": last error: %v", err)
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
	return Result{IsError: true, Content: fmt.Sprintf("Timed out waiting for element %q after %dms%s", searchText, timeoutMs, lastDetail)}, nil
}

func runJXA(ctx context.Context, script string) (Result, error) {
	cmd := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script)

	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		if stderr != "" {
			return Result{}, fmt.Errorf("JXA failed: %w\n%s", err, stderr)
		}
		return Result{}, fmt.Errorf("JXA failed: %w (ensure Terminal/your app has Accessibility permissions in System Settings > Privacy & Security)", err)
	}
	result := strings.TrimSpace(string(out))
	if result == "" {
		result = "[]"
	}
	return Result{Content: result}, nil
}

func displayInfo(ctx context.Context) (Result, error) {
	script := `
ObjC.import('AppKit');
(function() {
  var results = [];
  var screens = $.NSScreen.screens;
  for (var i = 0; i < screens.count; i++) {
    var screen = screens.objectAtIndex(i);
    var frame = screen.frame;
    var bscale = screen.backingScaleFactor;
    var logicalW = frame.size.width;
    var logicalH = frame.size.height;
    results.push({
      index: i,
      logical: {width: logicalW, height: logicalH},
      physical: {width: Math.round(logicalW * bscale), height: Math.round(logicalH * bscale)},
      scale: bscale,
      isRetina: bscale > 1
    });
  }
  return JSON.stringify(results, null, 2);
})();
`
	return runJXA(ctx, script)
}

var keyCodeMap = map[string]int{
	"return": 36, "enter": 76, "tab": 48, "space": 49,

	"backspace": 51, "delete": 51,

	"forward-delete": 117, "forwarddelete": 117,
	"esc": 53, "escape": 53,
	"home": 115, "end": 119,
	"pageup": 116, "page-up": 116, "pagedown": 121, "page-down": 121,
	"arrowleft": 123, "arrow-left": 123, "arrowright": 124, "arrow-right": 124,
	"arrowdown": 125, "arrow-down": 125, "arrowup": 126, "arrow-up": 126,
	"f1": 122, "f2": 120, "f3": 99, "f4": 118,
	"f5": 96, "f6": 97, "f7": 98, "f8": 100,
	"f9": 101, "f10": 109, "f11": 103, "f12": 111,
}

func keyComboResult(ctx context.Context, combo string) (Result, error) {

	if strings.TrimSpace(combo) == "" {
		return Result{}, fmt.Errorf("empty key combo")
	}
	parts := strings.Split(combo, "+")
	if strings.TrimSpace(parts[len(parts)-1]) == "" {
		return Result{}, fmt.Errorf("key combo %q ends with an empty key (trailing "+"?)", combo)
	}

	modifiers := []string{}
	for _, mod := range parts[:len(parts)-1] {
		mod = strings.TrimSpace(strings.ToLower(mod))
		switch mod {
		case "cmd", "command":
			modifiers = append(modifiers, "command down")
		case "ctrl", "control":
			modifiers = append(modifiers, "control down")
		case "alt", "option":
			modifiers = append(modifiers, "option down")
		case "shift":
			modifiers = append(modifiers, "shift down")
		case "fn":
			modifiers = append(modifiers, "fn down")
		default:
			return Result{}, fmt.Errorf("unknown modifier: %s", mod)
		}
	}

	key := strings.TrimSpace(parts[len(parts)-1])
	keyLower := strings.ToLower(key)

	// Native CGEvent path when every key name is known to the macOS key table;
	// literal keystrokes and unknown-key errors keep the AppleScript path.
	if evs, ok := nativeKeyComboEvents(parts); ok {
		if res, handled, err := nativePostEvents(ctx, evs); handled {
			return res, err
		}
	}

	modList := ""
	if len(modifiers) > 0 {
		modList = " using {" + strings.Join(modifiers, ", ") + "}"
	}

	var script string
	if code, ok := keyCodeMap[keyLower]; ok {
		script = fmt.Sprintf(`tell application "System Events" to key code %d%s`, code, modList)
	} else {

		if unknownAlphaKeyName(keyLower) {
			return Result{IsError: true, Content: fmt.Sprintf("unknown key name %q; supported keys: return, enter, tab, space, backspace, delete, forward-delete, esc, escape, home, end, pageup, pagedown, arrowleft/right/up/down, f1-f12; single characters are typed literally", key)}, nil
		}

		if containsControlChar(key) {
			script = fmt.Sprintf(`tell application "System Events" to keystroke (character id %d)%s`, firstControlChar(key), modList)
			return appleScriptResult(ctx, script)
		}
		escaped := appleScriptStringLiteral(key)
		script = fmt.Sprintf(`tell application "System Events" to keystroke "%s"%s`, escaped, modList)
	}

	return appleScriptResult(ctx, script)
}

func appleScriptStringLiteral(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r >= 0x20 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 {
			return true
		}
	}
	return false
}

func firstControlChar(s string) int {
	for _, r := range s {
		if r < 0x20 {
			return int(r)
		}
	}
	return 0
}

func appleScriptResult(ctx context.Context, script string) (Result, error) {
	cmd := exec.CommandContext(ctx, "osascript", "-e", script)
	out, err := cmd.Output()
	if err != nil {

		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return Result{}, fmt.Errorf("osascript failed: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return Result{}, fmt.Errorf("osascript failed: %w", err)
	}
	result := strings.TrimSpace(string(out))
	if result == "" {
		result = "OK"
	}
	return Result{Content: result}, nil
}

func applescriptQuote(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")

	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "\\r")
	s = strings.ReplaceAll(s, "\t", "\\t")
	return "\"" + s + "\""
}
