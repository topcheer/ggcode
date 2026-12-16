//go:build darwin

package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

// TestDesktopReleaseAllLive posts one lone mouse-up (no press precedes it, so
// nothing is clicked) at the current cursor position and clears the registry.
func TestDesktopReleaseAllLive(t *testing.T) {
	if !mac.Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
	resetDesktopHeld(t)
	// A press recorded earlier, with the cursor since moved elsewhere: the
	// release must go to the cursor position, not back to the press point.
	desktopHeldNote(desktopParams{Action: "mouse_down", X: 7, Y: 8})
	desktopHeldNote(desktopParams{Action: "move", X: 400, Y: 300})

	res, err := DesktopControlTool{}.Execute(context.Background(), json.RawMessage(`{"action":"release_all"}`))
	if err != nil {
		t.Fatalf("Execute: unexpected error %v", err)
	}
	if res.IsError {
		t.Fatalf("release_all: got an error %+v", res)
	}
	if !strings.Contains(res.Content, "release_all: released 1 of 1 held button(s)") {
		t.Errorf("release_all result: %q", res.Content)
	}
	if !strings.Contains(res.Content, "released at 400,300") {
		t.Errorf("release must be posted at the cursor, not the press point: %q", res.Content)
	}
	if got := desktopHeldDescribe(); got != "nothing is held" {
		t.Errorf("registry after release_all: %q", got)
	}
}
