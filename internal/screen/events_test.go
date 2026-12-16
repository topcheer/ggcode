package screen

import (
	"errors"
	"strings"
	"testing"
)

// testMapping is a 1000x1000 1:1 mapping, so ToGlobal(x,y) = (x+0.5, y+0.5).
func testMapping() *Mapping {
	return &Mapping{ShotW: 1000, ShotH: 1000, WidthPt: 1000, HeightPt: 1000}
}

func eventKinds(evs []Event) string {
	parts := make([]string, 0, len(evs))
	for _, e := range evs {
		parts = append(parts, string(e.Kind))
	}
	return strings.Join(parts, ",")
}

func TestPlanEventsPointerVerbs(t *testing.T) {
	m := testMapping()
	held := &HeldState{}

	evs, err := PlanEvents(Command{Verb: "move", X: 100, Y: 50}, m, held)
	if err != nil || len(evs) != 1 || evs[0].Kind != EventMouseMove || evs[0].X != 100.5 || evs[0].Y != 50.5 || !evs[0].HasPos {
		t.Fatalf("move: got %+v err=%v", evs, err)
	}

	evs, err = PlanEvents(Command{Verb: "click", X: 412, Y: 88}, m, held)
	if err != nil || eventKinds(evs) != "mouse_move,mouse_down,mouse_up" {
		t.Fatalf("click: got %s err=%v", eventKinds(evs), err)
	}
	if evs[1].ClickState != 1 || evs[1].Button != "left" || evs[2].ClickState != 1 {
		t.Errorf("click detail: got %+v", evs)
	}

	evs, err = PlanEvents(Command{Verb: "double", X: 10, Y: 10}, m, held)
	if err != nil || eventKinds(evs) != "mouse_move,mouse_down,mouse_up,mouse_down,mouse_up" {
		t.Fatalf("double: got %s err=%v", eventKinds(evs), err)
	}
	if evs[1].ClickState != 1 || evs[2].ClickState != 1 || evs[3].ClickState != 2 || evs[4].ClickState != 2 {
		t.Errorf("double click states: got %d %d %d %d want 1 1 2 2", evs[1].ClickState, evs[2].ClickState, evs[3].ClickState, evs[4].ClickState)
	}

	evs, err = PlanEvents(Command{Verb: "click", X: 10, Y: 10, Count: 3, Button: "right"}, m, held)
	if err != nil || len(evs) != 7 {
		t.Fatalf("triple click: got %d events err=%v", len(evs), err)
	}
	for i, want := range []int{1, 1, 2, 2, 3, 3} {
		if evs[i+1].ClickState != want || evs[i+1].Button != "right" {
			t.Errorf("triple click event %d: got n=%d button=%s want n=%d right", i+1, evs[i+1].ClickState, evs[i+1].Button, want)
		}
	}

	// Drag: move, down, sleep(50), 8*(drag, sleep(12)), up.
	evs, err = PlanEvents(Command{Verb: "drag", X: 0, Y: 0, X2: 80, Y2: 40}, m, held)
	if err != nil {
		t.Fatalf("drag: %v", err)
	}
	if len(evs) != 4+2*DragSteps {
		t.Fatalf("drag: got %d events want %d", len(evs), 4+2*DragSteps)
	}
	if evs[0].Kind != EventMouseMove || evs[1].Kind != EventMouseDown || evs[2].Kind != EventSleep || evs[2].MS != DragPressMS {
		t.Errorf("drag head: got %s", DescribeEvents(evs[:3]))
	}
	if evs[3].Kind != EventMouseDrag || evs[3].X != 10.5 || evs[3].Y != 5.5 {
		t.Errorf("drag first step: got %+v want 10.5,5.5", evs[3])
	}
	if evs[4].Kind != EventSleep || evs[4].MS != DragStepMS {
		t.Errorf("drag step sleep: got %+v", evs[4])
	}
	last := evs[len(evs)-1]
	if last.Kind != EventMouseUp || last.X != 80.5 || last.Y != 40.5 {
		t.Errorf("drag end: got %+v want mouse_up at 80.5,40.5", last)
	}

	// Scroll: 40 px per line, CGEvent sign (negative = down), never 0.
	tests := []struct {
		name   string
		dx, dy float64
		wantDX int
		wantDY int
	}{
		{"down", 0, 120, 0, -3},
		{"up", 0, -80, 0, 2},
		{"tiny down is one line", 0, 10, 0, -1},
		{"tiny up is one line", 0, -1, 0, 1},
		{"horizontal", 200, 0, -5, 0},
		{"both axes", -40, 40, 1, -1},
		{"diagonal tiny", 5, 5, -1, -1},
	}
	for _, tc := range tests {
		evs, err := PlanEvents(Command{Verb: "scroll", X: 10, Y: 10, DX: tc.dx, DY: tc.dy}, m, held)
		if err != nil || len(evs) != 2 || evs[1].Kind != EventScroll {
			t.Errorf("%s: got %s err=%v", tc.name, DescribeEvents(evs), err)
			continue
		}
		if evs[1].DX != tc.wantDX || evs[1].DY != tc.wantDY {
			t.Errorf("%s: got dx=%d dy=%d want %d,%d", tc.name, evs[1].DX, evs[1].DY, tc.wantDX, tc.wantDY)
		}
		if evs[0].Kind != EventMouseMove || evs[0].X != 10.5 {
			t.Errorf("%s: move before scroll missing: %s", tc.name, evs[0].Describe())
		}
	}
}

func TestPlanEventsType(t *testing.T) {
	held := &HeldState{}
	evs, err := PlanEvents(Command{Verb: "type", Text: "hello"}, testMapping(), held)
	if err != nil || len(evs) != 1 || evs[0].Kind != EventUnicode || evs[0].Text != "hello" {
		t.Fatalf("short type: got %+v err=%v", evs, err)
	}
	if len(evs[0].Modifiers) != 0 {
		t.Errorf("type modifiers: got %v want none", evs[0].Modifiers)
	}
	// 45 chars -> 20 + 20 + 5.
	long := strings.Repeat("x", 45)
	evs, err = PlanEvents(Command{Verb: "type", Text: long}, testMapping(), held)
	if err != nil || len(evs) != 3 {
		t.Fatalf("long type: got %d events err=%v", len(evs), err)
	}
	wantLens := []int{20, 20, 5}
	for i, w := range wantLens {
		if len(evs[i].Text) != w {
			t.Errorf("chunk %d: got len %d want %d", i, len(evs[i].Text), w)
		}
	}
	// An emoji is two UTF-16 units: 10 fill a chunk, the 11th starts a new one.
	emoji := strings.Repeat("😀", 11)
	evs, err = PlanEvents(Command{Verb: "type", Text: emoji}, testMapping(), held)
	if err != nil || len(evs) != 2 {
		t.Fatalf("emoji type: got %d events err=%v", len(evs), err)
	}
	if n := len([]rune(evs[0].Text)); n != 10 {
		t.Errorf("emoji chunk 0: got %d runes want 10 (no surrogate split)", n)
	}
	if n := len([]rune(evs[1].Text)); n != 1 {
		t.Errorf("emoji chunk 1: got %d runes want 1", n)
	}
	// 19 ASCII + emoji would be 21 units: the emoji moves to the next chunk.
	mixed := strings.Repeat("a", 19) + "😀" + "b"
	evs, _ = PlanEvents(Command{Verb: "type", Text: mixed}, testMapping(), held)
	if len(evs) != 2 || evs[0].Text != strings.Repeat("a", 19) || evs[1].Text != "😀b" {
		t.Errorf("mixed type: got %d chunks %q", len(evs), DescribeEvents(evs))
	}
	// Empty text produces no events.
	if evs, err := PlanEvents(Command{Verb: "type"}, testMapping(), held); err != nil || len(evs) != 0 {
		t.Errorf("empty type: got %v err=%v", evs, err)
	}
}

func TestPlanEventsPress(t *testing.T) {
	m := testMapping()
	held := &HeldState{}

	evs, err := PlanEvents(Command{Verb: "press", Keys: []string{"return"}}, m, held)
	if err != nil || eventKinds(evs) != "key_down,key_up" {
		t.Fatalf("press return: got %s err=%v", eventKinds(evs), err)
	}
	if evs[0].Key != "return" || evs[1].Key != "return" || len(evs[0].Modifiers) != 0 {
		t.Errorf("press return detail: got %+v", evs)
	}

	evs, _ = PlanEvents(Command{Verb: "press", Keys: []string{"cmd+c"}}, m, held)
	if eventKinds(evs) != "key_down,key_down,key_up,key_up" {
		t.Fatalf("press cmd+c: got %s", eventKinds(evs))
	}
	if evs[0].Key != "cmd" || evs[0].Modifiers[0] != "cmd" {
		t.Errorf("chord mod down: got %+v", evs[0])
	}
	if evs[1].Key != "c" || strings.Join(evs[1].Modifiers, "+") != "cmd" {
		t.Errorf("chord main down: got %+v", evs[1])
	}
	if evs[3].Key != "cmd" || len(evs[3].Modifiers) != 0 {
		t.Errorf("chord mod up: got %+v", evs[3])
	}

	// Ctrl+Shift+Tab releases in reverse order, flags shrink step by step.
	evs, _ = PlanEvents(Command{Verb: "press", Keys: []string{"ctrl", "shift", "tab"}}, m, held)
	if len(evs) != 6 {
		t.Fatalf("three-key chord: got %d events", len(evs))
	}
	wantMods := []string{"ctrl", "ctrl+shift", "ctrl+shift", "ctrl+shift", "ctrl", ""}
	for i, want := range wantMods {
		if got := strings.Join(evs[i].Modifiers, "+"); got != want {
			t.Errorf("chord event %d (%s): got mods %q want %q", i, evs[i].Key, got, want)
		}
	}
	if evs[2].Key != "tab" || evs[3].Key != "tab" {
		t.Errorf("chord main: got %s %s want tab tab", evs[2].Key, evs[3].Key)
	}
	if evs[4].Key != "shift" || evs[5].Key != "ctrl" {
		t.Errorf("chord release order: got %s,%s want shift,ctrl", evs[4].Key, evs[5].Key)
	}

	// Held modifiers stay held: a chord never releases a pre-held modifier.
	h2 := &HeldState{}
	if _, err := PlanEvents(Command{Verb: "hold", Key: "cmd"}, m, h2); err != nil {
		t.Fatal(err)
	}
	evs, _ = PlanEvents(Command{Verb: "press", Keys: []string{"cmd+c"}}, m, h2)
	if got := evs[len(evs)-1].Modifiers; len(got) != 1 || got[0] != "cmd" {
		t.Errorf("pre-held modifier release: got %v want [cmd]", got)
	}
	evs, _ = PlanEvents(Command{Verb: "press", Keys: []string{"c"}}, m, h2)
	if evs[0].Key != "c" || strings.Join(evs[0].Modifiers, "+") != "cmd" {
		t.Errorf("press under held cmd: got %+v", evs[0])
	}
	// Aliases normalize: command/option.
	evs, _ = PlanEvents(Command{Verb: "press", Keys: []string{"command+option+x"}}, m, &HeldState{})
	if evs[0].Key != "cmd" || evs[1].Key != "alt" || evs[2].Key != "x" {
		t.Errorf("alias press: got %s,%s,%s", evs[0].Key, evs[1].Key, evs[2].Key)
	}
}

func TestPlanEventsHoldRelease(t *testing.T) {
	m := testMapping()
	held := &HeldState{}

	evs, _ := PlanEvents(Command{Verb: "hold", Key: "cmd"}, m, held)
	if len(evs) != 1 || evs[0].Kind != EventKeyDown || evs[0].Key != "cmd" {
		t.Fatalf("hold cmd: got %+v", evs)
	}
	if evs, _ := PlanEvents(Command{Verb: "hold", Key: "cmd"}, m, held); len(evs) != 0 {
		t.Errorf("double hold: got %+v want none", evs)
	}
	evs, _ = PlanEvents(Command{Verb: "hold", Key: "shift"}, m, held)
	if len(evs) != 1 || strings.Join(evs[0].Modifiers, "+") != "cmd+shift" {
		t.Errorf("hold shift: got %+v want mods cmd+shift", evs)
	}
	if got := held.Describe(); got != "cmd, shift" {
		t.Errorf("held describe: got %q want \"cmd, shift\"", got)
	}

	// Moving with a held mouse button is a drag.
	evs, _ = PlanEvents(Command{Verb: "hold", Key: "mouse", Button: "left"}, m, held)
	if len(evs) != 1 || evs[0].Kind != EventMouseDown || evs[0].Button != "left" || evs[0].HasPos {
		t.Fatalf("hold mouse: got %+v", evs)
	}
	if evs, _ := PlanEvents(Command{Verb: "hold", Key: "mouse"}, m, held); len(evs) != 0 {
		t.Errorf("double hold mouse: got %+v want none", evs)
	}
	evs, _ = PlanEvents(Command{Verb: "move", X: 5, Y: 6}, m, held)
	if len(evs) != 1 || evs[0].Kind != EventMouseDrag || evs[0].Button != "left" || evs[0].X != 5.5 {
		t.Errorf("move while held: got %+v want mouse_drag", evs)
	}
	// Click while a button is held still moves via drag, then posts down/up.
	evs, _ = PlanEvents(Command{Verb: "click", X: 1, Y: 2}, m, held)
	if evs[0].Kind != EventMouseMove {
		t.Errorf("click while held starts with move: got %s", evs[0].Kind)
	}

	evs, _ = PlanEvents(Command{Verb: "release", Key: "mouse"}, m, held)
	if len(evs) != 1 || evs[0].Kind != EventMouseUp || held.Button != "" {
		t.Errorf("release mouse: got %+v held=%q", evs, held.Button)
	}
	if evs, _ := PlanEvents(Command{Verb: "release", Key: "mouse"}, m, held); len(evs) != 0 {
		t.Errorf("release unheld mouse: got %+v want none", evs)
	}

	// Release a key in the middle keeps the rest held.
	evs, _ = PlanEvents(Command{Verb: "release", Key: "cmd"}, m, held)
	if len(evs) != 1 || evs[0].Kind != EventKeyUp || evs[0].Key != "cmd" || strings.Join(evs[0].Modifiers, "+") != "shift" {
		t.Errorf("release cmd: got %+v want key_up cmd with shift held", evs)
	}
	if evs, _ := PlanEvents(Command{Verb: "release", Key: "cmd"}, m, held); len(evs) != 0 {
		t.Errorf("release unheld key: got %+v want none", evs)
	}

	// release all: button first, then keys in reverse press order.
	held = &HeldState{Keys: []string{"cmd", "shift"}, Button: "right"}
	evs = ReleaseAll(held)
	if eventKinds(evs) != "mouse_up,key_up,key_up" {
		t.Fatalf("release all: got %s", eventKinds(evs))
	}
	if evs[0].Button != "right" || evs[1].Key != "shift" || evs[2].Key != "cmd" {
		t.Errorf("release all order: got %s", DescribeEvents(evs))
	}
	if len(held.Keys) != 0 || held.Button != "" {
		t.Errorf("held not cleared: %+v", held)
	}
	if got := ReleaseAll(nil); got != nil {
		t.Errorf("ReleaseAll(nil): got %v want nil", got)
	}
	// release all via PlanEvents.
	held = &HeldState{Keys: []string{"alt"}}
	evs, _ = PlanEvents(Command{Verb: "release", Key: "all"}, m, held)
	if eventKinds(evs) != "key_up" || evs[0].Key != "alt" {
		t.Errorf("release all via command: got %s", eventKinds(evs))
	}
}

func TestPlanEventsOtherVerbs(t *testing.T) {
	m := testMapping()
	held := &HeldState{}
	evs, err := PlanEvents(Command{Verb: "wait", Ms: 250}, m, held)
	if err != nil || len(evs) != 1 || evs[0].Kind != EventSleep || evs[0].MS != 250 {
		t.Errorf("wait: got %+v err=%v", evs, err)
	}
	if evs, _ := PlanEvents(Command{Verb: "wait", Ms: -5}, m, held); evs[0].MS != 0 {
		t.Errorf("negative wait: got %+v want 0ms", evs[0])
	}
	for _, verb := range []string{"", "say", "done", "note", "inspect", "task"} {
		if evs, err := PlanEvents(Command{Verb: verb}, m, held); err != nil || len(evs) != 0 {
			t.Errorf("verb %q: got %v err=%v want no events", verb, evs, err)
		}
	}
	if _, err := PlanEvents(Command{Verb: "teleport"}, m, held); !errors.Is(err, ErrUnknownVerb) {
		t.Errorf("unknown verb: got err %v want ErrUnknownVerb", err)
	}
	for _, verb := range []string{"move", "click", "double", "drag", "scroll"} {
		cmd := Command{Verb: verb, X: 1, Y: 1, X2: 2, Y2: 2}
		if _, err := PlanEvents(cmd, nil, held); !errors.Is(err, ErrNoMapping) {
			t.Errorf("%s without mapping: got err %v want ErrNoMapping", verb, err)
		}
		if _, err := PlanEvents(cmd, &Mapping{}, held); !errors.Is(err, ErrNoMapping) {
			t.Errorf("%s with invalid mapping: got err %v want ErrNoMapping", verb, err)
		}
	}
	// Keyboard verbs need no mapping.
	if _, err := PlanEvents(Command{Verb: "press", Keys: []string{"tab"}}, nil, held); err != nil {
		t.Errorf("press without mapping: got err %v", err)
	}
	if _, err := PlanEvents(Command{Verb: "type", Text: "x"}, nil, held); err != nil {
		t.Errorf("type without mapping: got err %v", err)
	}
}

func TestCommandStringAndDescribe(t *testing.T) {
	tests := []struct {
		name string
		cmd  Command
		want string
	}{
		{"click", Command{Verb: "click", X: 412, Y: 88}, "click 412 88"},
		{"double", Command{Verb: "double", X: 10, Y: 20}, "double 10 20"},
		{"drag", Command{Verb: "drag", X: 1, Y: 2, X2: 3, Y2: 4}, "drag 1 2 3 4"},
		{"scroll", Command{Verb: "scroll", X: 5, Y: 6, DX: 0, DY: 120}, "scroll 5 6 dx=0 dy=120"},
		{"type", Command{Verb: "type", Text: "hello"}, `type "hello"`},
		{"press return", Command{Verb: "press", Keys: []string{"return"}}, "press return"},
		{"press combo", Command{Verb: "press", Keys: []string{"cmd", "c"}}, "press cmd+c"},
		{"hold key", Command{Verb: "hold", Key: "Shift"}, "hold shift"},
		{"hold mouse", Command{Verb: "hold", Key: "mouse"}, "hold mouse left"},
		{"release", Command{Verb: "release", Key: "all"}, "release all"},
		{"wait", Command{Verb: "wait", Ms: 100}, "wait 100ms"},
	}
	for _, tc := range tests {
		if got := tc.cmd.String(); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}

	descTests := []struct {
		name string
		ev   Event
		want string
	}{
		{"move", Event{Kind: EventMouseMove, HasPos: true, X: 100.5, Y: 50.5}, "mouse_move(100.5,50.5)"},
		{"down", Event{Kind: EventMouseDown, HasPos: true, X: 1, Y: 2, Button: "left", ClickState: 2}, "mouse_down(1.0,2.0) left n=2"},
		{"up cursor", Event{Kind: EventMouseUp, Button: "right"}, "mouse_up(cursor) right"},
		{"key", Event{Kind: EventKeyDown, Key: "c", Modifiers: []string{"cmd"}}, "key_down(c) [cmd]"},
		{"scroll", Event{Kind: EventScroll, HasPos: true, X: 5.5, Y: 6.5, DY: -3}, "scroll(5.5,6.5 dx=0 dy=-3)"},
		{"unicode", Event{Kind: EventUnicode, Text: "hi"}, `unicode("hi")`},
		{"sleep", Event{Kind: EventSleep, MS: 50}, "sleep(50ms)"},
	}
	for _, tc := range descTests {
		if got := tc.ev.Describe(); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestKeyNormalization(t *testing.T) {
	comboTests := []struct {
		in   string
		want string
	}{
		{"cmd+shift+tab", "cmd,shift,tab"},
		{"Control+C", "ctrl,c"},
		{"option+enter", "alt,return"},
		{"win+x", "cmd,x"},
		{"super+esc", "cmd,escape"},
		{"+", "+"},
		{"", ""},
	}
	for _, tc := range comboTests {
		got := strings.Join(ParseCombo(tc.in), ",")
		if got != tc.want {
			t.Errorf("ParseCombo(%q): got %q want %q", tc.in, got, tc.want)
		}
	}
	if !IsModifier("Command") || !IsModifier("OPTION") || !IsModifier("fn") || IsModifier("return") || IsModifier("c") {
		t.Error("IsModifier misclassified a key")
	}
	if got := NormalizeKey("Spacebar"); got != "space" {
		t.Errorf("NormalizeKey(Spacebar): got %q want space", got)
	}
	btnTests := []struct {
		in, want string
	}{
		{"", "left"},
		{"Left", "left"},
		{"right", "right"},
		{"secondary", "right"},
		{"middle", "middle"},
		{"center", "middle"},
		{"weird", "left"},
	}
	for _, tc := range btnTests {
		if got := NormalizeButton(tc.in); got != tc.want {
			t.Errorf("NormalizeButton(%q): got %q want %q", tc.in, got, tc.want)
		}
	}
}

func TestChunkUTF16(t *testing.T) {
	tests := []struct {
		name string
		in   string
		max  int
		want int
	}{
		{"empty", "", 20, 0},
		{"20 ascii", strings.Repeat("a", 20), 20, 1},
		{"21 ascii", strings.Repeat("a", 21), 20, 2},
		{"10 emoji", strings.Repeat("😀", 10), 20, 1},
		{"11 emoji", strings.Repeat("😀", 11), 20, 2},
		{"zero max", "abc", 0, 0},
		{"single wide", "😀", 1, 1},
	}
	for _, tc := range tests {
		got := chunkUTF16(tc.in, tc.max)
		if len(got) != tc.want {
			t.Errorf("%s: got %d chunks want %d", tc.name, len(got), tc.want)
		}
		if tc.want > 0 && strings.Join(got, "") != tc.in {
			t.Errorf("%s: chunks do not rejoin to the input", tc.name)
		}
	}
}
