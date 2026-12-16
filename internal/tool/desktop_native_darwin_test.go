//go:build darwin

package tool

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

func TestNativeDragEvents(t *testing.T) {
	// Instant drag: move, down, drag, up.
	evs := nativeDragEvents(10, 20, 110, 220, 0)
	if len(evs) != 4 {
		t.Fatalf("instant drag: got %d events want 4", len(evs))
	}
	got := []screen.EventKind{evs[0].Kind, evs[1].Kind, evs[2].Kind, evs[3].Kind}
	want := []screen.EventKind{screen.EventMouseMove, screen.EventMouseDown, screen.EventMouseDrag, screen.EventMouseUp}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("instant drag event %d: got %s want %s", i, got[i], want[i])
		}
	}
	if evs[2].X != 110 || evs[2].Y != 220 || evs[3].X != 110 || evs[3].Y != 220 {
		t.Errorf("instant drag end: got %+v %+v", evs[2], evs[3])
	}

	// Duration 80 ms -> 10 steps of 8 ms: move, down, (drag, sleep)*9, drag, up.
	evs = nativeDragEvents(0, 0, 100, 50, 80)
	if len(evs) != 2+10+9+1 {
		t.Fatalf("paced drag: got %d events want 22", len(evs))
	}
	sleeps, drags := 0, 0
	for _, e := range evs {
		switch e.Kind {
		case screen.EventSleep:
			if e.MS != 8 {
				t.Errorf("drag sleep: got %dms want 8", e.MS)
			}
			sleeps++
		case screen.EventMouseDrag:
			drags++
		}
	}
	if sleeps != 9 || drags != 10 {
		t.Errorf("paced drag: got %d sleeps %d drags want 9/10", sleeps, drags)
	}
	// First drag step is 1/10 of the way.
	var firstDrag screen.Event
	for _, e := range evs {
		if e.Kind == screen.EventMouseDrag {
			firstDrag = e
			break
		}
	}
	if math.Abs(firstDrag.X-10) > 0.001 || math.Abs(firstDrag.Y-5) > 0.001 {
		t.Errorf("first drag step: got %v,%v want 10,5", firstDrag.X, firstDrag.Y)
	}
	// Duration is clamped: 10 s stays at 250 steps.
	evs = nativeDragEvents(0, 0, 10, 10, 10000)
	drags = 0
	for _, e := range evs {
		if e.Kind == screen.EventMouseDrag {
			drags++
		}
	}
	if drags != 250 {
		t.Errorf("clamped drag: got %d drags want 250", drags)
	}
}

func TestNativeScrollEvents(t *testing.T) {
	tests := []struct {
		name      string
		direction string
		amount    int
		wantDY    int
	}{
		{"up default", "up", 3, 3},
		{"down", "down", 3, -3},
		{"empty dir is up", "", 2, 2},
	}
	for _, tc := range tests {
		evs := nativeScrollEvents(100, 200, tc.direction, tc.amount)
		if len(evs) != 2 || evs[0].Kind != screen.EventMouseMove || evs[1].Kind != screen.EventScroll {
			t.Errorf("%s: got %s want move+scroll", tc.name, screen.DescribeEvents(evs))
			continue
		}
		if evs[1].DY != tc.wantDY {
			t.Errorf("%s: got DY=%d want %d", tc.name, evs[1].DY, tc.wantDY)
		}
		if evs[0].X != 100 || evs[0].Y != 200 || !evs[1].HasPos {
			t.Errorf("%s: scroll position: got %+v %+v", tc.name, evs[0], evs[1])
		}
	}
}

func TestNativeKeyComboEvents(t *testing.T) {
	// cmd+c -> cmd down, c down, c up, cmd up.
	evs, ok := nativeKeyComboEvents([]string{"cmd", "c"})
	if !ok {
		t.Fatal("cmd+c: got ok=false want true")
	}
	if len(evs) != 4 || evs[0].Key != "cmd" || evs[1].Key != "c" || evs[3].Key != "cmd" {
		t.Fatalf("cmd+c: got %s", screen.DescribeEvents(evs))
	}
	if len(evs[1].Modifiers) != 1 || evs[1].Modifiers[0] != "cmd" {
		t.Errorf("cmd+c main key modifiers: got %v want [cmd]", evs[1].Modifiers)
	}
	// fn is a modifier in the core too, so fn+left holds the fn flag.
	evs, ok = nativeKeyComboEvents([]string{"fn", "left"})
	if !ok || len(evs) != 4 {
		t.Fatalf("fn+left: got %d events ok=%v want 4/true", len(evs), ok)
	}
	if evs[0].Key != "fn" || len(evs[2].Modifiers) != 1 || evs[2].Modifiers[0] != "fn" {
		t.Errorf("fn+left: got %s", screen.DescribeEvents(evs))
	}
	// Single character key: key down + key up, no modifiers.
	evs, ok = nativeKeyComboEvents([]string{"a"})
	if !ok || len(evs) != 2 || evs[0].Kind != screen.EventKeyDown {
		t.Errorf("press a: got %s ok=%v", screen.DescribeEvents(evs), ok)
	}
	// Unknown key names keep the legacy path.
	for _, parts := range [][]string{{"cmd", "hyper"}, {"backspac"}, {""}, {}} {
		if _, ok := nativeKeyComboEvents(parts); ok {
			t.Errorf("parts %v: got ok=true want false (legacy path)", parts)
		}
	}
}

func TestNativeModifierClickEvents(t *testing.T) {
	evs, ok := nativeModifierClickEvents(50, 60, []string{"cmd", "shift"}, "right")
	if !ok {
		t.Skip("native display geometry unavailable")
	}
	// hold cmd, hold shift, move, down, up, release shift, release cmd.
	if len(evs) != 7 {
		t.Fatalf("modifier click: got %d events want 7: %s", len(evs), screen.DescribeEvents(evs))
	}
	if evs[0].Kind != screen.EventKeyDown || evs[0].Key != "cmd" || evs[1].Key != "shift" {
		t.Errorf("modifier holds: got %s", screen.DescribeEvents(evs[:2]))
	}
	down := evs[3]
	if down.Kind != screen.EventMouseDown || down.Button != "right" || down.X != 50 || down.Y != 60 {
		t.Errorf("modifier click down: got %+v", down)
	}
	if got := strings.Join(down.Modifiers, "+"); got != "cmd+shift" {
		t.Errorf("modifier click down modifiers: got %q want cmd+shift", got)
	}
	if evs[5].Key != "shift" || evs[6].Key != "cmd" || evs[6].Kind != screen.EventKeyUp {
		t.Errorf("modifier releases: got %s", screen.DescribeEvents(evs[5:]))
	}
}

func TestNativeHoldKeyEvents(t *testing.T) {
	evs, ok := nativeHoldKeyEvents([]string{"shift"}, 120)
	if !ok {
		t.Fatal("hold key: got ok=false want true")
	}
	if len(evs) != 3 {
		t.Fatalf("hold key: got %d events want 3: %s", len(evs), screen.DescribeEvents(evs))
	}
	if evs[0].Kind != screen.EventKeyDown || evs[0].Key != "shift" {
		t.Errorf("hold key down: got %+v", evs[0])
	}
	if evs[1].Kind != screen.EventSleep || evs[1].MS != 120 {
		t.Errorf("hold key sleep: got %+v want 120ms", evs[1])
	}
	if evs[2].Kind != screen.EventKeyUp || evs[2].Key != "shift" {
		t.Errorf("hold key up: got %+v", evs[2])
	}
}

func TestNativeCommandMoveIsHandledWhenPermitted(t *testing.T) {
	if !mac.Permissions().Accessibility {
		t.Skip("accessibility permission not granted")
	}
	x, y, err := mac.CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition: %v", err)
	}
	res, handled, err := nativeCommand(context.Background(), screen.Command{Verb: "move", X: x, Y: y})
	if !handled {
		t.Fatal("nativeCommand(move): got handled=false want true")
	}
	if err != nil || res.IsError {
		t.Fatalf("nativeCommand(move): got res=%+v err=%v", res, err)
	}
	if res.Content != "OK" {
		t.Errorf("nativeCommand(move): got content %q want OK", res.Content)
	}
	nx, ny, err := mac.CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition after move: %v", err)
	}
	if math.Abs(nx-x) > 1 || math.Abs(ny-y) > 1 {
		t.Errorf("cursor moved: got %.1f,%.1f want ~%.1f,%.1f", nx, ny, x, y)
	}
	// Unknown key: handled=true with an error (nothing posted).
	if _, handled, err := nativeCommand(context.Background(), screen.Command{Verb: "press", Keys: []string{"hyper"}}); !handled {
		t.Error("nativeCommand(press hyper): got handled=false want true (error)")
	} else if err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Errorf("nativeCommand(press hyper): got err %v want unknown key", err)
	}
}

func TestNativeKeyComboMatchesLegacyContract(t *testing.T) {
	// Unknown alpha key names must still be a clear IsError, never a silent wrong action.
	for _, key := range []string{"backspac", "whatever"} {
		res, err := keyComboResult(context.Background(), key)
		if err != nil {
			t.Fatalf("keyComboResult(%q): unexpected err %v", key, err)
		}
		if !res.IsError || !strings.Contains(res.Content, "unknown key name") {
			t.Errorf("keyComboResult(%q): got %+v want IsError unknown key name", key, res)
		}
	}
	// Empty and trailing-plus combos still fail with a clear error.
	for _, combo := range []string{"", "+", "cmd+"} {
		if _, err := keyComboResult(context.Background(), combo); err == nil {
			t.Errorf("keyComboResult(%q): got nil error want error", combo)
		}
	}
}

func TestDesktopFrontmostElementsNative(t *testing.T) {
	if !mac.Permissions().Accessibility {
		t.Skip("accessibility permission not granted")
	}
	start := time.Now()
	info, ok := desktopFrontmostElementsNative(4)
	elapsed := time.Since(start)
	if !ok {
		t.Fatal("desktopFrontmostElementsNative: got ok=false want the native walk")
	}
	if info.App == "" {
		t.Error("native walk: got empty app name")
	}
	if len(info.Elements) == 0 {
		t.Error("native walk: got no elements")
	}
	t.Logf("native AX walk: app=%q window=%q elements=%d truncated=%v in %v", info.App, info.Window, len(info.Elements), info.Truncated, elapsed)
	// The desktop observation path must consume the native walk.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := desktopFrontmostElements(ctx, 4)
	if err != nil {
		t.Fatalf("desktopFrontmostElements: %v", err)
	}
	if got.App == "" || len(got.Elements) == 0 {
		t.Errorf("desktopFrontmostElements: got app=%q elements=%d want the native walk result", got.App, len(got.Elements))
	}
}
