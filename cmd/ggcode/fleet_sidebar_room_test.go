package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
)

// cellCol is the screen column of want in a simText line, counted in cells:
// simText writes one wide rune per two cells, so a byte index overshoots.
func cellCol(line, want string) int {
	runes, w := []rune(line), []rune(want)
	for i := 0; i+len(w) <= len(runes); i++ {
		if string(runes[i:i+len(w)]) == string(w) {
			return i
		}
	}
	return -1
}

// rowOfLine is the index of the screen line holding want (-1 when absent).
func rowOfLine(text, want string) int {
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, want) {
			return i
		}
	}
	return -1
}

// currentFrame names the shown screen on the UI thread ("" while unknown).
func currentFrame(app *opentui.App, ui *fleetUI) string {
	done := make(chan string, 1)
	app.Post(func() {
		cur := ui.screens.Current()
		if cur == nil {
			done <- ""
			return
		}
		ui.mu.Lock()
		defer ui.mu.Unlock()
		for name, frame := range ui.frames {
			if frame == cur {
				done <- name
				return
			}
		}
		done <- "other"
	})
	return <-done
}

// roomSelection is the Room's selected AGENTS block on the UI thread.
func roomSelection(app *opentui.App, ui *fleetUI) string {
	done := make(chan string, 1)
	app.Post(func() { done <- ui.room.SelectedAgent() })
	return <-done
}

// Owner report 2027-01-02: the fleet summary ("◆ 5 working · ① 129 unread ·
// Alt+R Room"), the inbox badge and the agents strip crowded every seat's
// status bar and squeezed out the context meter. They moved to the panel's
// right sidebar as the Room block: the working seats by name, the Unread and
// Approvals rows, each a click target wired to the host - while the status
// bar keeps the back button and the meter only.
func TestFleetUIRoomBlockListsWorkingSeatsInPanelSidebar(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	cfg := zhTestConfig()
	host := &peerHost{fleet: fleet, app: app}
	// The production shells (tui2_open.go, peer_seat.go) wire these hooks;
	// the fixture builds its home shell by hand, so it wires them itself.
	ui := newFleetUI(app, fleet, host, cfg)
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "AI CODING CLI TOOL"}},
		OnShowAgent:     func(name string) { ui.ShowAgent(name) },
		OnShowRoom:      func(firstUnread bool) { ui.ShowRoomAt(firstUnread) },
		OnShowApprovals: func() { ui.ShowApprovals() },
	})
	home.SetLanguage("zh") // the fixture reads the zh UI (i18n 2026-12-29)
	host.homeShell = func() *tui2.Shell { return home }
	_ = fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{})
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	// The fixture's Build hands out bare runners, so the second seat's panel
	// is built and registered by hand as the home's is - before the app loop
	// runs, like every shell the fixture builds (a shell built beside the
	// running loop races the renderer).
	testerFrame := core.NewNode("tui2.frame.tester")
	tester := tui2.New(tui2.Options{App: app, FrameHost: testerFrame, NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-tester", Sessions: []tui2.SessionSummary{{ID: "s-tester", Title: "tester"}}})
	tester.SetLanguage("zh")
	ui.refresh()
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	waitScreen(t, app, sim, "AI CODING CLI TOOL")
	if strings.Contains(simTextOn(app, sim), "◆") {
		t.Fatal("a single agent must not show the Room block")
	}

	// A second seat: the Room becomes the landing screen. The seat works, has
	// unread output and an open approval.
	spawned, err := fleet.SpawnBuilt(peers.AgentSpec{Name: "tester", Role: "dev", Workspace: hostWs, Charter: "test"}, "")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatalf("room host: %v", err)
	}
	app.Post(func() { ui.afterSpawn(spawned) })
	waitScreen(t, app, sim, "AGENTS")
	app.Post(func() {
		ui.RegisterAgent("tester", testerFrame, tester)
		ui.refresh()
	})
	fleet.SetStatus("tester", true)
	fleet.SetUnread("tester", 7)
	fleet.SetApprovals("tester", 1)

	// The home panel's sidebar carries the Room block; its status bar carries
	// neither the fleet summary nor the Alt+R hint (zh: 工作中 / 未读).
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	text := waitScreen(t, app, sim, "Room · ◆ 1 工作中")
	// The rows follow the catalog like the rest of the zh UI (未读 / 待审批).
	for _, want := range []string{"▸ tester", "未读 7", "待审批 1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Room block missing %q:\n%s", want, text)
		}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	bar := lines[len(lines)-1]
	for _, unwanted := range []string{"工作中", "未读", "Alt+R Room", "待审批", "Room ·"} {
		if strings.Contains(bar, unwanted) {
			t.Fatalf("the status bar must not carry the fleet summary (%q): %q", unwanted, bar)
		}
	}
	for _, want := range []string{"← Room", "ctx"} {
		if !strings.Contains(bar, want) {
			t.Fatalf("the status bar must keep %q: %q", want, bar)
		}
	}

	// The Unread row opens the Room with the unread seat selected.
	clickRowUntil(t, app, sim, "未读 7", "未读", "the Unread row opens the Room at the unread seat", func() bool {
		return roomSelection(app, ui) == "tester"
	})

	// The working seat's row opens that seat's panel.
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	clickRowUntil(t, app, sim, "▸ tester", "tester", "the seat row opens that seat's panel", func() bool {
		return currentFrame(app, ui) == "tester"
	})

	// The Approvals row opens the seat that waits (the tester panel, whose
	// queued dialogs open when it is shown).
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	clickRowUntil(t, app, sim, "待审批 1", "待审批", "the Approvals row opens the seat with pending approvals", func() bool {
		return currentFrame(app, ui) == "tester"
	})
}

// clickRowUntil clicks the cell of want on the screen line holding row and
// waits for cond; a click that lands on a frame the screen switch had not
// settled yet is retried (the row is looked up again on the fresh screen).
func clickRowUntil(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, row, want, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		if attempt > 0 {
			time.Sleep(60 * time.Millisecond)
		}
		lines := strings.Split(strings.TrimRight(simTextOn(app, sim), "\n"), "\n")
		if rowOfLine(strings.Join(lines, "\n"), row) < 0 {
			app.Post(func() { app.RequestRender() })
			continue
		}
		clickRow(t, sim, lines, row, want)
		settled := time.Now().Add(time.Second)
		for time.Now().Before(settled) {
			if cond() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// clickRow clicks the cell of want on the screen line holding row.
func clickRow(t *testing.T, sim tcell.SimulationScreen, lines []string, row, want string) {
	t.Helper()
	y := rowOfLine(strings.Join(lines, "\n"), row)
	if y < 0 {
		t.Fatalf("row %q missing:\n%s", row, strings.Join(lines, "\n"))
	}
	x := cellCol(lines[y], want)
	if x < 0 {
		t.Fatalf("%q missing from row %q", want, lines[y])
	}
	sim.InjectMouse(x, y, tcell.Button1, 0)
	sim.InjectMouse(x, y, tcell.ButtonNone, 0)
}
