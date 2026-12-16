package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func resetDesktopHeld(t *testing.T) {
	t.Helper()
	desktopHeld.mu.Lock()
	desktopHeld.buttons = map[string]desktopHeldButton{}
	desktopHeld.cursorX, desktopHeld.cursorY, desktopHeld.cursorOK = 0, 0, false
	desktopHeld.mu.Unlock()
}

func TestDesktopHeldRegistryTracksButtonsAndCursor(t *testing.T) {
	resetDesktopHeld(t)
	if got := desktopHeldDescribe(); got != "nothing is held" {
		t.Fatalf("empty registry: %q", got)
	}

	desktopHeldNote(desktopParams{Action: "mouse_down", X: 10, Y: 20})
	desktopHeldNote(desktopParams{Action: "mouse_down", X: 30, Y: 40, Button: "RIGHT"})
	if got := desktopHeldDescribe(); got != "left button (pressed at 10,20), right button (pressed at 30,40)" {
		t.Fatalf("two held: %q", got)
	}
	x, y, ok := desktopHeld.cursor()
	if !ok || x != 30 || y != 40 {
		t.Errorf("cursor after press: got %d,%d ok=%v want 30,40", x, y, ok)
	}

	// The cursor follows the agent's own actions: move, then drag.
	desktopHeldNote(desktopParams{Action: "move", X: 100, Y: 200})
	if x, y, _ := desktopHeld.cursor(); x != 100 || y != 200 {
		t.Errorf("cursor after move: got %d,%d want 100,200", x, y)
	}
	desktopHeldNote(desktopParams{Action: "drag", X: 1, Y: 2, ToX: 300, ToY: 400})
	if x, y, _ := desktopHeld.cursor(); x != 300 || y != 400 {
		t.Errorf("cursor after drag: got %d,%d want 300,400 (the drop point)", x, y)
	}

	// Re-pressing a button replaces its record; mouse_up lets go of it.
	desktopHeldNote(desktopParams{Action: "mouse_down", X: 50, Y: 60})
	desktopHeldNote(desktopParams{Action: "mouse_up", X: 50, Y: 60})
	if got := desktopHeldDescribe(); got != "right button (pressed at 30,40)" {
		t.Fatalf("after left release: %q", got)
	}
	desktopHeldNote(desktopParams{Action: "mouse_up", Button: "right"})
	if got := desktopHeldDescribe(); got != "nothing is held" {
		t.Fatalf("after right release: %q", got)
	}
}

func TestDesktopReleaseAllNothingHeld(t *testing.T) {
	resetDesktopHeld(t)
	res, err := DesktopControlTool{}.Execute(context.Background(), json.RawMessage(`{"action":"release_all"}`))
	if err != nil {
		t.Fatalf("Execute: unexpected error %v", err)
	}
	if res.IsError || !strings.Contains(res.Content, "release_all: nothing is held") {
		t.Errorf("release_all with nothing held: got %+v", res)
	}
}

func TestDesktopDryRunReleaseAll(t *testing.T) {
	resetDesktopHeld(t)
	res, err := DesktopControlTool{}.Execute(context.Background(), json.RawMessage(`{"action":"release_all","dry_run":true}`))
	if err != nil || res.IsError {
		t.Fatalf("dry_run release_all (empty): err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "would release every held button - nothing is held") {
		t.Errorf("empty dry_run release_all: %q", res.Content)
	}

	desktopHeldNote(desktopParams{Action: "mouse_down", X: 12, Y: 34})
	res, err = DesktopControlTool{}.Execute(context.Background(), json.RawMessage(`{"action":"release_all","dry_run":true}`))
	if err != nil || res.IsError {
		t.Fatalf("dry_run release_all: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "would release every held button - left button (pressed at 12,34)") {
		t.Errorf("dry_run release_all lacks the held description: %q", res.Content)
	}
	if got := desktopHeldDescribe(); got != "left button (pressed at 12,34)" {
		t.Errorf("dry_run must not release anything, registry now: %q", got)
	}
	resetDesktopHeld(t)
}

func TestReleaseHeldIfCancelled(t *testing.T) {
	resetDesktopHeld(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Nothing held: the result is returned untouched.
	res := releaseHeldIfCancelled(ctx, Result{Content: "done"})
	if res.Content != "done" {
		t.Errorf("nothing held: got %q", res.Content)
	}

	// A held button is released on a detached context and reported.
	desktopHeldNote(desktopParams{Action: "mouse_down", X: 50, Y: 60})
	res = releaseHeldIfCancelled(ctx, Result{Content: "done"})
	if !strings.HasPrefix(res.Content, "done\ncancelled: release_all:") {
		t.Errorf("cancel with a held button: got %q", res.Content)
	}
	if !strings.Contains(res.Content, "left button (pressed at 50,60)") {
		t.Errorf("cancel release does not name the button: %q", res.Content)
	}

	// An empty result gets the line without a leading newline.
	resetDesktopHeld(t)
	desktopHeldNote(desktopParams{Action: "mouse_down", X: 1, Y: 2})
	res = releaseHeldIfCancelled(ctx, Result{})
	if !strings.HasPrefix(res.Content, "cancelled: release_all:") {
		t.Errorf("cancel with an empty result: got %q", res.Content)
	}

	// Without a cancellation nothing is released.
	resetDesktopHeld(t)
	desktopHeldNote(desktopParams{Action: "mouse_down", X: 3, Y: 4})
	res = releaseHeldIfCancelled(context.Background(), Result{Content: "done"})
	if res.Content != "done" || desktopHeldDescribe() != "left button (pressed at 3,4)" {
		t.Errorf("no cancel: content %q, registry %q", res.Content, desktopHeldDescribe())
	}
	resetDesktopHeld(t)
}
