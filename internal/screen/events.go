package screen

// Command to OS event planning, ported from freefall (MIT):
// src/freefall/act/events.py.

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// EventKind identifies one OS input event.
type EventKind string

// Event kinds produced by PlanEvents.
const (
	EventMouseMove EventKind = "mouse_move"
	EventMouseDown EventKind = "mouse_down"
	EventMouseUp   EventKind = "mouse_up"
	EventMouseDrag EventKind = "mouse_drag"
	EventKeyDown   EventKind = "key_down"
	EventKeyUp     EventKind = "key_up"
	EventScroll    EventKind = "scroll"
	EventUnicode   EventKind = "unicode"
	EventSleep     EventKind = "sleep"
)

// Planning constants, ported from freefall.
const (
	// ScrollPxPerLine is the screenshot-pixel size of one scroll line.
	ScrollPxPerLine = 40
	// TypeChunkUnits is the longest unicode chunk: CGEventKeyboardSetUnicodeString
	// handles up to 20 UTF-16 units.
	TypeChunkUnits = 20
	// DragSteps and DragStepMS pace an interpolated drag.
	DragSteps  = 8
	DragStepMS = 12
	// DragPressMS is the pause between mouse down and the first drag step.
	DragPressMS = 50
)

// ErrNoMapping is returned for a pointer command planned without a frame mapping.
var ErrNoMapping = errors.New("screen: pointer command without a frame mapping")

// ErrUnknownVerb is returned for a verb that is neither an input verb nor a
// non-input (say/done/note/inspect/task) command.
var ErrUnknownVerb = errors.New("screen: unknown command verb")

// Event is one planned OS input operation. Coordinates are global logical
// points. A scroll carries line units with the CGEvent sign (negative scrolls
// down). Modifiers lists the modifiers held for this event in press order,
// canonical form (cmd, ctrl, alt, shift).
type Event struct {
	Kind       EventKind
	HasPos     bool
	X, Y       float64
	Button     string
	ClickState int
	Key        string
	Modifiers  []string
	Text       string
	DX, DY     int
	MS         int
}

// Describe renders the event for logs and dry-run output.
func (e Event) Describe() string {
	switch e.Kind {
	case EventMouseMove, EventMouseDown, EventMouseUp, EventMouseDrag:
		button := ""
		if e.Kind != EventMouseMove {
			button = " " + e.Button
		}
		cs := ""
		if (e.Kind == EventMouseDown || e.Kind == EventMouseUp) && e.ClickState > 1 {
			cs = fmt.Sprintf(" n=%d", e.ClickState)
		}
		where := "cursor"
		if e.HasPos {
			where = fmt.Sprintf("%.1f,%.1f", e.X, e.Y)
		}
		return fmt.Sprintf("%s(%s)%s%s%s", e.Kind, where, button, cs, modsSuffix(e.Modifiers))
	case EventKeyDown, EventKeyUp:
		return fmt.Sprintf("%s(%s)%s", e.Kind, e.Key, modsSuffix(e.Modifiers))
	case EventScroll:
		return fmt.Sprintf("scroll(%.1f,%.1f dx=%d dy=%d)", e.X, e.Y, e.DX, e.DY)
	case EventUnicode:
		t := e.Text
		if len(t) > 40 {
			t = t[:40] + "..."
		}
		return fmt.Sprintf("unicode(%q)", t)
	case EventSleep:
		return fmt.Sprintf("sleep(%dms)", e.MS)
	}
	return string(e.Kind)
}

func modsSuffix(mods []string) string {
	if len(mods) == 0 {
		return ""
	}
	return " [" + strings.Join(mods, "+") + "]"
}

// DescribeEvents renders a plan for logs and dry-run output.
func DescribeEvents(evs []Event) string {
	parts := make([]string, 0, len(evs))
	for _, e := range evs {
		parts = append(parts, e.Describe())
	}
	return strings.Join(parts, " ")
}

// HeldState tracks keys and mouse buttons the session is holding down.
type HeldState struct {
	Keys   []string // canonical names in press order
	Button string   // held mouse button, "" when none
}

// Modifiers returns the held modifier keys in press order.
func (h *HeldState) Modifiers() []string {
	if h == nil {
		return nil
	}
	out := make([]string, 0, len(h.Keys))
	seen := make(map[string]bool, len(h.Keys))
	for _, k := range h.Keys {
		nk := NormalizeKey(k)
		if !IsModifier(nk) || seen[nk] {
			continue
		}
		seen[nk] = true
		out = append(out, nk)
	}
	return out
}

// Describe renders the held state for logs.
func (h *HeldState) Describe() string {
	if h == nil {
		return "none"
	}
	parts := append([]string(nil), h.Keys...)
	if h.Button != "" {
		parts = append(parts, "mouse:"+h.Button)
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// Canonical modifier names and their aliases.
var canonicalModifiers = map[string]string{
	"cmd": "cmd", "command": "cmd", "meta": "cmd", "win": "cmd", "super": "cmd", "cmdorctrl": "cmd",
	"ctrl": "ctrl", "control": "ctrl",
	"alt": "alt", "option": "alt", "opt": "alt",
	"shift": "shift",
	"fn":    "fn",
}

// NormalizeKey returns the canonical name of a key or modifier.
func NormalizeKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	if c, ok := canonicalModifiers[k]; ok {
		return c
	}
	switch k {
	case "enter":
		return "return"
	case "esc":
		return "escape"
	case "spacebar":
		return "space"
	}
	return k
}

// IsModifier reports whether k is a modifier key name (or alias).
func IsModifier(k string) bool {
	_, ok := canonicalModifiers[strings.ToLower(strings.TrimSpace(k))]
	return ok
}

// NormalizeButton returns left, right or middle; an empty name is left.
func NormalizeButton(b string) string {
	switch strings.ToLower(strings.TrimSpace(b)) {
	case "right", "secondary":
		return "right"
	case "middle", "center", "centre":
		return "middle"
	}
	return "left"
}

// ParseCombo splits "cmd+shift+tab" into canonical key names. A bare "+"
// (as in "cmd++") is kept as the plus key.
func ParseCombo(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if s == "+" {
		return []string{"+"}
	}
	parts := strings.Split(s, "+")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, NormalizeKey(p))
	}
	return out
}

// Command is one high-level screen command. Only the fields its verb uses
// are read.
type Command struct {
	Verb   string // move, click, double, drag, scroll, type, press, hold, release, wait
	X, Y   float64
	X2, Y2 float64
	DX, DY float64 // screenshot-pixel scroll delta
	Text   string
	Keys   []string // press: combo keys ("cmd+c", or "cmd", "c")
	Key    string   // hold/release: key name, or "mouse"
	Button string
	Count  int // click: repeat count (double forces 2)
	Ms     int // wait: milliseconds
}

// String renders the command the way the planner messages show it.
func (c Command) String() string {
	v := strings.ToLower(strings.TrimSpace(c.Verb))
	switch v {
	case "move":
		return fmt.Sprintf("move %g %g", c.X, c.Y)
	case "click":
		return fmt.Sprintf("click %g %g", c.X, c.Y)
	case "double":
		return fmt.Sprintf("double %g %g", c.X, c.Y)
	case "drag":
		return fmt.Sprintf("drag %g %g %g %g", c.X, c.Y, c.X2, c.Y2)
	case "scroll":
		return fmt.Sprintf("scroll %g %g dx=%g dy=%g", c.X, c.Y, c.DX, c.DY)
	case "type":
		t := c.Text
		if len(t) > 40 {
			t = t[:40] + "..."
		}
		return fmt.Sprintf("type %q", t)
	case "press":
		return "press " + strings.Join(c.Keys, "+")
	case "hold":
		if NormalizeKey(c.Key) == "mouse" {
			return "hold mouse " + NormalizeButton(c.Button)
		}
		return "hold " + NormalizeKey(c.Key)
	case "release":
		return "release " + NormalizeKey(c.Key)
	case "wait":
		return fmt.Sprintf("wait %dms", c.Ms)
	}
	return v
}

// IsPointerVerb reports whether the verb needs a frame mapping.
func IsPointerVerb(verb string) bool {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "move", "click", "double", "drag", "scroll":
		return true
	}
	return false
}

// pressKeys flattens the press combo keys into canonical key names.
func pressKeys(cmd Command) []string {
	out := make([]string, 0, len(cmd.Keys))
	for _, k := range cmd.Keys {
		out = append(out, ParseCombo(k)...)
	}
	return out
}

// PlanEvents translates one command into OS events. It is pure apart from the
// held state it mutates for hold/release, so dry-run and tests see exactly
// what live input posts. Pointer coordinates arrive in screenshot pixels and
// leave in global logical points of mapping. Platform backends resolve the key
// names to native key codes; an unknown key name is their error to report.
func PlanEvents(cmd Command, m *Mapping, held *HeldState) ([]Event, error) {
	if held == nil {
		held = &HeldState{}
	}
	verb := strings.ToLower(strings.TrimSpace(cmd.Verb))
	base := held.Modifiers()
	ptr := func(x, y float64) (float64, float64, error) {
		if m == nil || !m.Valid() {
			return 0, 0, ErrNoMapping
		}
		gx, gy := m.ToGlobal(x, y)
		return gx, gy, nil
	}

	switch verb {
	case "move":
		x, y, err := ptr(cmd.X, cmd.Y)
		if err != nil {
			return nil, err
		}
		ev := Event{Kind: EventMouseMove, HasPos: true, X: x, Y: y, Modifiers: base}
		if held.Button != "" { // moving with a button held is a drag
			ev.Kind = EventMouseDrag
			ev.Button = held.Button
		}
		return []Event{ev}, nil

	case "click", "double":
		x, y, err := ptr(cmd.X, cmd.Y)
		if err != nil {
			return nil, err
		}
		button := NormalizeButton(cmd.Button)
		count := cmd.Count
		if verb == "double" {
			count = 2
		} else if count <= 0 {
			count = 1
		}
		evs := make([]Event, 0, 1+2*count)
		evs = append(evs, Event{Kind: EventMouseMove, HasPos: true, X: x, Y: y, Modifiers: base})
		for n := 1; n <= count; n++ {
			evs = append(evs,
				Event{Kind: EventMouseDown, HasPos: true, X: x, Y: y, Button: button, ClickState: n, Modifiers: base},
				Event{Kind: EventMouseUp, HasPos: true, X: x, Y: y, Button: button, ClickState: n, Modifiers: base},
			)
		}
		return evs, nil

	case "drag":
		x1, y1, err := ptr(cmd.X, cmd.Y)
		if err != nil {
			return nil, err
		}
		x2, y2, err := ptr(cmd.X2, cmd.Y2)
		if err != nil {
			return nil, err
		}
		button := NormalizeButton(cmd.Button)
		evs := make([]Event, 0, 4+2*DragSteps)
		evs = append(evs,
			Event{Kind: EventMouseMove, HasPos: true, X: x1, Y: y1, Modifiers: base},
			Event{Kind: EventMouseDown, HasPos: true, X: x1, Y: y1, Button: button, ClickState: 1, Modifiers: base},
			Event{Kind: EventSleep, MS: DragPressMS},
		)
		for i := 1; i <= DragSteps; i++ {
			f := float64(i) / float64(DragSteps)
			evs = append(evs,
				Event{Kind: EventMouseDrag, HasPos: true, X: x1 + (x2-x1)*f, Y: y1 + (y2-y1)*f, Button: button, Modifiers: base},
				Event{Kind: EventSleep, MS: DragStepMS},
			)
		}
		evs = append(evs, Event{Kind: EventMouseUp, HasPos: true, X: x2, Y: y2, Button: button, ClickState: 1, Modifiers: base})
		return evs, nil

	case "scroll":
		x, y, err := ptr(cmd.X, cmd.Y)
		if err != nil {
			return nil, err
		}
		// The model gives pixel deltas in screenshot space (positive dy = content
		// moves down the page, i.e. scroll down). Event line units use the
		// CGEvent sign: negative = down.
		return []Event{
			{Kind: EventMouseMove, HasPos: true, X: x, Y: y, Modifiers: base},
			{Kind: EventScroll, HasPos: true, X: x, Y: y, DX: scrollLines(cmd.DX), DY: scrollLines(cmd.DY), Modifiers: base},
		}, nil

	case "type":
		chunks := chunkUTF16(cmd.Text, TypeChunkUnits)
		evs := make([]Event, 0, len(chunks))
		for _, chunk := range chunks {
			evs = append(evs, Event{Kind: EventUnicode, Text: chunk, Modifiers: base})
		}
		return evs, nil

	case "press":
		return planPress(pressKeys(cmd), base), nil

	case "hold":
		key := NormalizeKey(cmd.Key)
		if key == "mouse" {
			if held.Button != "" {
				return nil, nil
			}
			held.Button = NormalizeButton(cmd.Button)
			return []Event{{Kind: EventMouseDown, Button: held.Button, ClickState: 1, Modifiers: held.Modifiers()}}, nil
		}
		if containsKey(held.Keys, key) {
			return nil, nil
		}
		held.Keys = append(held.Keys, key)
		return []Event{{Kind: EventKeyDown, Key: key, Modifiers: held.Modifiers()}}, nil

	case "release":
		key := NormalizeKey(cmd.Key)
		if key == "mouse" {
			if held.Button == "" {
				return nil, nil
			}
			b := held.Button
			held.Button = ""
			return []Event{{Kind: EventMouseUp, Button: b, ClickState: 1, Modifiers: held.Modifiers()}}, nil
		}
		if key == "all" {
			return ReleaseAll(held), nil
		}
		if !containsKey(held.Keys, key) {
			return nil, nil
		}
		held.Keys = removeKey(held.Keys, key)
		return []Event{{Kind: EventKeyUp, Key: key, Modifiers: held.Modifiers()}}, nil

	case "wait":
		ms := cmd.Ms
		if ms < 0 {
			ms = 0
		}
		return []Event{{Kind: EventSleep, MS: ms}}, nil

	case "", "say", "done", "note", "inspect", "task":
		return nil, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownVerb, cmd.Verb)
}

// planPress holds the chord modifiers in order, taps the main keys, then
// releases the modifiers in reverse. base is the set of modifiers the session
// already holds; a chord never releases a modifier that was held before it.
func planPress(keys, base []string) []Event {
	mods := make([]string, 0, len(keys))
	mains := make([]string, 0, len(keys))
	for _, k := range keys {
		nk := NormalizeKey(k)
		if nk == "" {
			continue
		}
		if IsModifier(nk) {
			mods = append(mods, nk)
			continue
		}
		mains = append(mains, nk)
	}
	// A constant capacity: size arithmetic on len() trips CodeQL's
	// go/allocation-size-overflow, and 8 covers every realistic chord.
	evs := make([]Event, 0, 8)
	acc := append([]string(nil), base...)
	preHeld := make(map[string]bool, len(base))
	for _, b := range base {
		preHeld[b] = true
	}
	for _, m := range mods {
		acc = appendUniqueKey(acc, m)
		evs = append(evs, Event{Kind: EventKeyDown, Key: m, Modifiers: append([]string(nil), acc...)})
	}
	full := append([]string(nil), acc...)
	for _, k := range mains {
		evs = append(evs,
			Event{Kind: EventKeyDown, Key: k, Modifiers: append([]string(nil), full...)},
			Event{Kind: EventKeyUp, Key: k, Modifiers: append([]string(nil), full...)},
		)
	}
	for i := len(mods) - 1; i >= 0; i-- {
		m := mods[i]
		if !preHeld[m] {
			acc = removeKey(acc, m)
		}
		evs = append(evs, Event{Kind: EventKeyUp, Key: m, Modifiers: append([]string(nil), acc...)})
	}
	return evs
}

// ReleaseAll lets go of every held button and key (button first, then keys in
// reverse press order). Backends run this on error, cancel and stop.
func ReleaseAll(held *HeldState) []Event {
	if held == nil {
		return nil
	}
	// A constant capacity (see planPress).
	evs := make([]Event, 0, 8)
	if held.Button != "" {
		evs = append(evs, Event{Kind: EventMouseUp, Button: held.Button, ClickState: 1, Modifiers: held.Modifiers()})
		held.Button = ""
	}
	for len(held.Keys) > 0 {
		k := held.Keys[len(held.Keys)-1]
		held.Keys = held.Keys[:len(held.Keys)-1]
		evs = append(evs, Event{Kind: EventKeyUp, Key: k, Modifiers: held.Modifiers()})
	}
	return evs
}

// scrollLines converts a screenshot-pixel delta into CGEvent line units
// (negative scrolls down) and never returns 0 for a non-zero delta.
func scrollLines(delta float64) int {
	if delta == 0 {
		return 0
	}
	n := -int(math.Round(delta / ScrollPxPerLine))
	if n == 0 {
		if delta > 0 {
			return -1
		}
		return 1
	}
	return n
}

// chunkUTF16 splits s into chunks of at most max UTF-16 code units without
// splitting a surrogate pair.
func chunkUTF16(s string, max int) []string {
	if s == "" || max <= 0 {
		return nil
	}
	var out []string
	var b strings.Builder
	units := 0
	for _, r := range s {
		u := 1
		if r > 0xFFFF {
			u = 2
		}
		if units+u > max && units > 0 {
			out = append(out, b.String())
			b.Reset()
			units = 0
		}
		b.WriteRune(r)
		units += u
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

func containsKey(keys []string, k string) bool {
	for _, x := range keys {
		if NormalizeKey(x) == k {
			return true
		}
	}
	return false
}

func removeKey(keys []string, k string) []string {
	out := make([]string, 0, len(keys))
	for _, x := range keys {
		if NormalizeKey(x) == k {
			continue
		}
		out = append(out, x)
	}
	return out
}

func appendUniqueKey(keys []string, k string) []string {
	if containsKey(keys, k) {
		return keys
	}
	return append(keys, k)
}
