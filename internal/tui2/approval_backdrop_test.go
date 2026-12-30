package tui2

import (
	"context"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// A click on the backdrop is not a Deny: the approval dialog answers a
// blocking question like ask_user, so only Esc / Enter / y / a / n or a
// button decides (hint audit 2026-12-28).
func TestApprovalBackdropClickIsNoOp(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 1)
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		d := req.OnApproval(ctx, "read_file", `{"file_path":"demo.go"}`)
		decisions <- d
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	New(Options{App: app, SessionName: "approval-backdrop", Backend: backend})
	startRun(t, app)
	typeAndEnter(sim, "read it")
	waitText(t, app, sim, "Permission required")
	// The card is 78 wide and 95% tall in the 80x25 overlay: the corners
	// are backdrop.
	for _, pt := range [][2]int{{0, 0}, {40, 0}, {0, 24}, {79, 24}} {
		clickCell(t, sim, pt[0], pt[1])
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case d := <-decisions:
		t.Fatalf("a backdrop click answered the approval with %v", d)
	default:
	}
	waitText(t, app, sim, "Permission required")
	// Esc is the explicit deny.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case d := <-decisions:
		if d != permission.Deny {
			t.Fatalf("decision = %v want deny", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Esc did not resolve approval")
	}
}
