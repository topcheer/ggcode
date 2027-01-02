package main

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
)

// addRoomPanelWithUsage is addRoomPanel over a shell that carries the usage
// probe a real seat gets (peer_seat.go: UsageProvider for its own provider).
// Like buildPeerSeat it builds the shell on the UI thread (peerHost.onUI):
// tui2.New mutates the shared App (image plan, keymap) while it renders.
func addRoomPanelWithUsage(t *testing.T, fleet *peers.Fleet, ui *fleetUI, name string, usage func() []tui2.UsageInfo) *tui2.Shell {
	t.Helper()
	if err := fleet.Add(&peers.Agent{Name: name, Role: "developer", Workspace: fleet.HostWorkspace(),
		Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	frame := core.NewNode("tui2.frame.peer." + name)
	var sh *tui2.Shell
	ui.callOnUI(func() {
		sh = tui2.New(tui2.Options{App: ui.app, FrameHost: frame, NoFocus: true, OnSubmit: func(string) {},
			IsVisible:       func() bool { return ui.screens.Current() == frame },
			ActiveSessionID: "s-" + name, Sessions: []tui2.SessionSummary{{ID: "s-" + name, Title: strings.ToUpper(name)}},
			UsageProvider: usage})
		ui.RegisterAgent(name, frame, sh)
	})
	return sh
}

// TestFleetUISeatPanelRunsItsOwnUsageLifecycle pins the host side of the seat
// sidebar fix (owner report 2027-01-02: home's panel showed "Usage <vendor>"
// and the quota rows, every other seat's panel showed none). A seat's shell is
// mounted on a hidden frame and never runs Shell.Run, where the home shell's
// ambient probe starts alone; so RegisterAgent starts the seat's own probe,
// ShowAgent probes a panel whose mount probe landed nothing, and retirePanel
// stops it again.
func TestFleetUISeatPanelRunsItsOwnUsageLifecycle(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	var calls atomic.Int32
	addRoomPanelWithUsage(t, fleet, ui, "alice", func() []tui2.UsageInfo {
		if calls.Add(1) == 1 {
			return nil // the selection was not usable when the panel mounted
		}
		return []tui2.UsageInfo{{Vendor: "alice-vendor", Balance: "5.00"}}
	})
	// Mounted: the startup kick probed once (and landed nothing).
	deadline := time.Now().Add(3 * time.Second)
	for calls.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("after RegisterAgent the seat's probe ran %d times, want the one startup kick", got)
	}
	// Shown: the panel probes now instead of at the next tick, and its
	// sidebar shows its own vendor.
	uiShowAgent(ui, "alice")
	if text := waitScreen(t, ui.app, sim, "alice-vendor"); !strings.Contains(text, "5.00") {
		t.Fatalf("the seat's usage block must show its own balance:\n%s", text)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("after ShowAgent the seat's probe ran %d times, want the show kick", got)
	}
	if ui.screens.Current() != ui.frames["alice"] {
		t.Fatal("the alice panel must be the screen")
	}
	// Retired: the probe stops with the panel (the ticker handles are the
	// shell's; the stop is pinned in source below, the idempotence in tui2).
	ui.callOnUI(func() { ui.retirePanel("alice") })
	if _, _, ok := ui.panel("alice"); ok {
		t.Fatal("the alice panel must be retired")
	}
}

// TestFleetUIRetirePanelStopsTheSeatUsageProbe pins the retire half of the
// lifecycle, which has no short-term observable (the refresh tick is a minute
// and the stop handles are the shell's private state): retirePanel hands the
// panel to StopSidebarUsage before its seat is released.
func TestFleetUIRetirePanelStopsTheSeatUsageProbe(t *testing.T) {
	body, err := os.ReadFile("fleet_ui.go")
	if err != nil {
		t.Fatal(err)
	}
	retire := strings.Index(string(body), "func (ui *fleetUI) retirePanel(")
	if retire < 0 {
		t.Fatal("retirePanel not found")
	}
	end := strings.Index(string(body)[retire:], "\n}\n")
	if end < 0 {
		t.Fatal("retirePanel body not terminated")
	}
	if !strings.Contains(string(body)[retire:retire+end], "sh.StopSidebarUsage()") {
		t.Fatal("retirePanel must stop the retired panel's sidebar usage probe")
	}
	seat, err := os.ReadFile("peer_seat.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(seat), "s.shell.Post(func() { s.shell.StopSidebarUsage() })") {
		t.Fatal("peerSeat.Close must stop the seat panel's sidebar usage probe for the paths that skip retirePanel")
	}
}
