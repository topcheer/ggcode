package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Owner request 2026-12-29: two Ctrl+C in the Room exit the TUI, as they do
// on the home screen. The Room is its own screen, so the interrupt state
// machine must still be reachable from the Room's composer and the second
// press must land while the first is still armed.
func TestRoomDoubleCtrlCExitsTheTUI(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{fleet: fleet, app: app}
	ui := newFleetUI(app, fleet, host, zhTestConfig())
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "HOME PANEL"}}})
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	host.homeShell = func() *tui2.Shell { return home }
	ui.refresh()

	errCh := make(chan error, 1)
	go func() { errCh <- app.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app.Run failed before ready: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app.Run not ready in time")
	}
	t.Cleanup(func() { app.Quit() })
	done := make(chan struct{})
	app.Post(func() { sim.SetSize(120, 30); app.RequestRender(); close(done) })
	<-done
	waitScreen(t, app, sim, "AI CODING CLI TOOL")
	uiShowRoom(ui)
	waitScreen(t, app, sim, "Alt+B board")

	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	// The arming must be visible on the Room itself (owner report: it
	// looked as if Ctrl+C did nothing there).
	txt := ""
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		app.Post(func() { app.RequestRender() })
		time.Sleep(50 * time.Millisecond)
		txt = simTextOn(app, sim)
		if strings.Contains(txt, "Ctrl+C") {
			break
		}
	}
	if !strings.Contains(txt, "Ctrl+C") {
		t.Fatalf("the first ctrl+c must show its hint on the Room:\n%s", txt)
	}
	select {
	case err := <-errCh:
		t.Fatalf("a single ctrl+c in the Room exited the app: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("app exit error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("two ctrl+c in the Room did not exit the TUI")
	}
}
