package main

// Room view audit 2026-12-28 (TUI side): the stream wraps long rows so
// /agent list and /help are readable; "/agent <name>" typed in a panel keeps
// that panel open; a seat panel's process commands run on the home shell and
// their failure reaches the Room; the home panel's own output is not mirrored
// while it is on screen; a remote surface's slash (browser, phone) runs on the
// host with its answer echoed to the Room ring.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/peers"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// uiCommand / uiSay / uiShowAgent / uiShowRoom run the UI mutations on the
// app goroutine and wait for them: the Room tests used to call them from the
// test goroutine while the app rendered, a data race on the stream list
// (VirtualList.ensureHeights crashed 1 run in 3 - room view audit P20).
func uiCommandHandled(ui *fleetUI, text string) bool {
	var handled bool
	ui.callOnUI(func() { handled = ui.Command(text) })
	return handled
}
func uiCommand(ui *fleetUI, text string)   { ui.callOnUI(func() { ui.Command(text) }) }
func uiSay(ui *fleetUI, text string)       { ui.callOnUI(func() { ui.onSay(text) }) }
func uiShowAgent(ui *fleetUI, name string) { ui.callOnUI(func() { ui.ShowAgent(name) }) }
func uiShowRoom(ui *fleetUI)               { ui.callOnUI(func() { ui.ShowRoom() }) }

// addRoomPanel registers an idle agent and its panel with the Room UI.
func addRoomPanel(t *testing.T, fleet *peers.Fleet, ui *fleetUI, name string) *tui2.Shell {
	t.Helper()
	if err := fleet.Add(&peers.Agent{Name: name, Role: "developer", Workspace: fleet.HostWorkspace(),
		Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	frame := core.NewNode("tui2.frame.peer." + name)
	// IsVisible as the fleet host installs it (fleet_ui.go): a panel hidden
	// under the Room must not act on its shortcuts - the keymap is shared.
	sh := tui2.New(tui2.Options{App: ui.app, FrameHost: frame, NoFocus: true, OnSubmit: func(string) {},
		IsVisible:       func() bool { return ui.screens.Current() == frame },
		ActiveSessionID: "s-" + name, Sessions: []tui2.SessionSummary{{ID: "s-" + name, Title: strings.ToUpper(name)}}})
	ui.callOnUI(func() { ui.RegisterAgent(name, frame, sh) })
	return sh
}

// TestFleetUIRoomBuildsTheHostOffTheUIThread: the real seat build hops to the
// UI thread (peerHost.onUI); /room must build the host on a goroutine -
// from the UI thread the build waited for the UI thread to run its own
// request and the TUI froze on "/room" from a single-agent session (UX
// journey 2026-12-29).
func TestFleetUIRoomBuildsTheHostOffTheUIThread(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	hopped := make(chan struct{})
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) {
		ui.host.onUI(func() { close(hopped) }) // what buildPeerSeat does
		return &fakeRunner{}, nil
	}
	if !uiCommandHandled(ui, "/room") {
		t.Fatal("/room must be owned by the fleet UI")
	}
	select {
	case <-hopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the host build never reached the UI thread: /room blocked it")
	}
	waitScreen(t, ui.app, sim, "Alt+B board")
	if !fleet.RoomActive() {
		t.Fatal("/room must turn Room mode on")
	}
	// A second /room while the host is being built changes nothing (the
	// guard), and once on, it just shows the Room.
	uiCommand(ui, "/room")
	ui.callOnUI(func() {})
	if len(fleet.Agents()) != 2 {
		t.Fatalf("a second /room must not build another host: %+v", fleet.Agents())
	}
}

// TestFleetUIRoomAgentListIsReadable: every agent's row of /agent list shows
// whole (wrapped over several lines) instead of one truncated line.
func TestFleetUIRoomAgentListIsReadable(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	addRoomPanel(t, fleet, ui, "alice")
	addRoomPanel(t, fleet, ui, "bob")
	uiSay(ui, "/agent list")
	text := waitScreen(t, ui.app, sim, "- bob")
	if !strings.Contains(text, "- alice") || !strings.Contains(text, "- bob") || !strings.Contains(text, "- home") {
		t.Fatalf("every agent has its list row:\n%s", text)
	}
	// The workspace path of a row shows whole: no ellipsis on a list row.
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- ") && strings.Contains(line, "…") {
			t.Fatalf("a list row is still truncated: %q", line)
		}
	}
	// The workspace path is whole across the wrapped lines of a row (a long
	// path breaks mid-word): the alice row and its continuation, joined.
	lines := strings.Split(text, "\n")
	joined := ""
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "- alice") {
			continue
		}
		// The row and its continuation lines, up to the next list row.
		for j := i; j < len(lines); j++ {
			row := strings.TrimSpace(strings.Split(lines[j], "│")[0])
			if j > i && strings.HasPrefix(row, "- ") {
				break
			}
			joined += strings.ReplaceAll(row, " ", "")
		}
	}
	if !strings.Contains(joined, fleet.HostWorkspace()) {
		t.Fatalf("the wrapped row must carry the whole workspace path %s:\n%s", fleet.HostWorkspace(), text)
	}
}

// TestFleetUIAgentNameCommandKeepsThePanel: "/agent <name>" typed in a panel
// opens that agent's panel and stays on it (the Room jump is for commands
// whose answer is a Room row).
func TestFleetUIAgentNameCommandKeepsThePanel(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	addRoomPanel(t, fleet, ui, "alice")
	uiShowAgent(ui, homeAgentName)
	waitScreen(t, ui.app, sim, "AI CODING CLI TOOL")
	if !uiCommandHandled(ui, "/agent alice") {
		t.Fatal("/agent alice is a fleet command")
	}
	ui.showRoomAfterCommand("/agent alice")
	ui.callOnUI(func() {}) // the posted navigation ran
	if ui.screens.Current() != ui.frames["alice"] {
		t.Fatalf("/agent alice must leave the alice panel on screen, got %p", ui.screens.Current())
	}
	// /agent list, whose answer is a Room row, does bring the Room back.
	if !uiCommandHandled(ui, "/agent list") {
		t.Fatal("/agent list is a fleet command")
	}
	ui.showRoomAfterCommand("/agent list")
	ui.callOnUI(func() {}) // the posted navigation ran
	if ui.screens.Current() != ui.roomFrame {
		t.Fatalf("/agent list must show the Room, got %p", ui.screens.Current())
	}
}

// TestFleetUISeatProcessCommandRunsOnHome: a process command typed in an
// agent panel (/unshare here) is forwarded to the home shell; what the home
// shell says about it - an error row included - shows in the Room.
func TestFleetUISeatProcessCommandRunsOnHome(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	addRoomPanel(t, fleet, ui, "alice")
	if !isProcessCommand("/unshare") || isProcessCommand("/model") || isProcessCommand("/agent") {
		t.Fatal("the process command set is the lifecycle-only group")
	}
	before := len(fleet.Room().Messages())
	if !ui.runOnHome("alice", "/unshare") {
		t.Fatal("runOnHome takes the command")
	}
	// The fixture's home shell has no share hooks: it answers with an error
	// row, which must reach the Room like a success row would.
	waitScreen(t, ui.app, sim, "当前会话不支持共享。")
	if len(fleet.Room().Messages()) != before {
		t.Fatalf("the command itself is not posted to the ring, got %d new rows", len(fleet.Room().Messages())-before)
	}
	// A command the fleet owns is not a process command: runOnHome is not for it.
	if isProcessCommand("/room") {
		t.Fatal("/room belongs to the fleet")
	}
}

// TestFleetUIConsoleMirrorSkipsTheVisibleHomePanel: while the human looks at
// the home panel its own output is not copied into the Room stream; from any
// other screen it is (the Room-issued command's answer).
func TestFleetUIConsoleMirrorSkipsTheVisibleHomePanel(t *testing.T) {
	_, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	uiShowAgent(ui, homeAgentName)
	waitScreen(t, ui.app, sim, "AI CODING CLI TOOL")
	n := len(ui.consoleSnapshot())
	ui.callOnUI(func() { ui.consoleLine("switched while home is visible") })
	if len(ui.consoleSnapshot()) != n {
		t.Fatal("the home panel's own output must not be mirrored while it is on screen")
	}
	uiShowRoom(ui)
	waitScreen(t, ui.app, sim, "Alt+B board")
	ui.callOnUI(func() { ui.consoleLine("answer for the Room") })
	waitScreen(t, ui.app, sim, "⌂ answer for the Room")
}

// TestFleetUIRemoteCommandRunsOnHost: a slash typed in a browser's or the
// phone's Room composer runs on the host (/room on the fleet, the rest on the
// home shell) and the home shell's answer is echoed to the Room ring, so the
// remote surface reads it; a spawn without --new/--session is refused with a
// hint instead of opening a picker nobody can see.
func TestFleetUIRemoteCommandRunsOnHost(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	if err := ui.CommandFromRemote("webui", "/room"); err != nil {
		t.Fatalf("/room from the browser: %v", err)
	}
	waitScreen(t, ui.app, sim, "Alt+B board")
	if !fleet.RoomActive() {
		t.Fatal("/room from the browser turns Room mode on")
	}
	err := ui.CommandFromRemote("tunnel", "/agent spawn dev")
	if err == nil || !strings.Contains(err.Error(), "--new") {
		t.Fatalf("a picker-opening spawn must be refused with a hint, got %v", err)
	}
	before := len(fleet.Room().Messages())
	if err := ui.CommandFromRemote("tunnel", "/unshare"); err != nil {
		t.Fatalf("/unshare from the phone: %v", err)
	}
	waitScreen(t, ui.app, sim, "当前会话不支持共享。")
	// The echo is a ring row (redacted), so every remote surface gets it.
	var echoed bool
	for _, m := range fleet.Room().Messages()[before:] {
		if m.From == peers.SystemFrom && strings.Contains(m.Text, "当前会话不支持共享") {
			echoed = true
		}
	}
	if !echoed {
		t.Fatalf("the home shell's answer must be echoed to the Room ring, rows: %+v", fleet.Room().Messages()[before:])
	}
	if err := ui.CommandFromRemote("webui", "hello"); err == nil {
		t.Fatal("a non-command text is refused by the dispatcher (it is a post)")
	}
}

// One focus for every surface: a client's fleet_focus (the browser's panel
// click, the phone's) moves the TUI to that screen, as the TUI's own focus
// moves the clients (UX journey 2026-12-29: the click used to be undone by
// the next snapshot mirroring the TUI's Room).
func TestFleetUIFollowsRemoteFocus(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {}, ActiveSessionID: "s-home"})
	host := &peerHost{fleet: fleet, app: app, homeShell: func() *tui2.Shell { return home }}
	ui := newFleetUI(app, fleet, host, zhTestConfig())
	_ = fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{})
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	ui.screens.Show(homeFrame)
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	app.Post(func() { ui.Command("/room") })
	waitScreen(t, app, sim, "Alt+B board")
	if ui.screens.Current() != ui.roomFrame {
		t.Fatal("precondition: the Room is the screen")
	}
	// The browser looks at the home agent's panel.
	if err := fleet.SetFocus(homeAgentName); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, app, sim, "← Room")
	if ui.screens.Current() != ui.frames[homeAgentName] {
		t.Fatal("the TUI must show the panel the client looked at")
	}
	// And back to the Room.
	if err := fleet.SetFocus(""); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, app, sim, "Alt+B board")
	if ui.screens.Current() != ui.roomFrame {
		t.Fatal("the TUI must be back on the Room")
	}
	// An unknown name never moves the screen (and is refused by the fleet).
	if err := fleet.SetFocus("ghost"); err == nil {
		t.Fatal("unknown agent must be refused")
	}
	if ui.screens.Current() != ui.roomFrame {
		t.Fatal("a refused focus must not move the screen")
	}
	// The Board is the human's own choice: a client's focus does not close it.
	app.Post(ui.ShowBoard)
	waitScreen(t, app, sim, "Board")
	if err := fleet.SetFocus(homeAgentName); err != nil {
		t.Fatal(err)
	}
	app.Post(func() { app.RequestRender() })
	time.Sleep(150 * time.Millisecond)
	if ui.screens.Current() != ui.boardFrame {
		t.Fatal("a client's focus must not close the Board the human opened")
	}
	// A draft in the panel's composer: the human's typing wins.
	app.Post(func() {
		ui.boardBack()
		home.SetComposerText("half-written")
		ui.ShowAgent(homeAgentName)
	})
	waitScreen(t, app, sim, "← Room")
	if err := fleet.SetFocus(""); err != nil {
		t.Fatal(err)
	}
	app.Post(func() { app.RequestRender() })
	time.Sleep(150 * time.Millisecond)
	if ui.screens.Current() != ui.frames[homeAgentName] {
		t.Fatal("a client's focus must not pull the human off a half-written draft")
	}
}

// The keyboard never stays nowhere: with nothing focused on the Room, the
// watchdog gives the composer the keys (UX journey 2026-12-29: after Alt+R
// back from /webui the first keystrokes went nowhere until a Tab); a focus
// anything holds is left alone.
func TestFleetUIEnsureFocus(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	app := ui.app
	uiCommand(ui, "/room")
	waitScreen(t, app, sim, "Alt+B board")
	ui.callOnUI(func() {
		app.Focus(nil)
		ui.ensureFocus()
		if f := app.Focused(); f == nil || f.ID != "tui2.room.composer" {
			t.Fatalf("nothing focused on the Room: ensureFocus must give the composer the keys, got %v", f)
		}
		first := app.Focused()
		ui.ensureFocus()
		if app.Focused() != first {
			t.Fatalf("ensureFocus must not move a focus that is held")
		}
	})
	// A hidden panel's node holding the keys (its sidebar filter kept them
	// after a screen switch) is taken back for the shown screen.
	hidden := addRoomPanel(t, fleet, ui, "worker")
	ui.callOnUI(func() {
		hidden.FocusComposer()
		if f := app.Focused(); f == nil || f.ID != "tui2.composer" {
			t.Fatalf("fixture: the hidden panel's composer should hold the keys, got %v", f)
		}
		ui.ensureFocus()
		if f := app.Focused(); f == nil || f.ID != "tui2.room.composer" {
			t.Fatalf("a hidden panel held the keys: ensureFocus must give them to the Room composer, got %v", f)
		}
	})
}

// A hidden panel's open question counts on the Room badge (the dialog itself
// is an app-level layer shown over the Room, titled with the agent's name)
// and the resolve hook clears it (UX journey 2026-12-29: ask_user from a
// hidden agent left the agent sitting "working" with nothing to see).
func TestSeatAskUserCountsOnTheRoomBadge(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	_ = fleet.Add(&peers.Agent{Name: "worker", Role: "developer", Workspace: fleet.HostWorkspace(),
		Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{})
	hidden := &peerSeat{host: ui.host, frame: core.NewNode("tui2.frame.peer.worker")}
	opened := hidden.askUserOpened("worker")
	ui.callOnUI(func() { opened("ask-1", toolpkg.AskUserRequest{Title: "Tea or coffee?"}, 0) })
	if a := agentByName(fleet, "worker"); a == nil || a.Approvals != 1 {
		t.Fatalf("an open question must count on the badge: %+v", a)
	}
	// A question switch fires the open hook again: the badge moves once.
	ui.callOnUI(func() { opened("ask-1", toolpkg.AskUserRequest{Title: "Tea or coffee?"}, 1) })
	if a := agentByName(fleet, "worker"); a == nil || a.Approvals != 1 {
		t.Fatalf("one question, one badge: %+v", a)
	}
	resolved := hidden.askUserResolved("worker")
	ui.callOnUI(func() { resolved("ask-1", toolpkg.AskUserRequest{}, toolpkg.AskUserResponse{}) })
	if a := agentByName(fleet, "worker"); a == nil || a.Approvals != 0 {
		t.Fatalf("the resolve hook must clear the badge: %+v", a)
	}
	// An approval waiting behind the question adds up; the resolve hook
	// leaves the approval's count (OnApprovalQueue reports approvals + open
	// questions together).
	hidden.approvalsPending = 1
	fleet.SetApprovals("worker", hidden.badgeCount())
	ui.callOnUI(func() { opened("ask-2", toolpkg.AskUserRequest{Title: "Again?"}, 0) })
	if a := agentByName(fleet, "worker"); a == nil || a.Approvals != 2 {
		t.Fatalf("approval + question = 2 on the badge: %+v", a)
	}
	ui.callOnUI(func() { resolved("ask-2", toolpkg.AskUserRequest{}, toolpkg.AskUserResponse{}) })
	if a := agentByName(fleet, "worker"); a == nil || a.Approvals != 1 {
		t.Fatalf("the resolve hook must drop only the question: %+v", a)
	}
	ui.callOnUI(func() { resolved("ask-2", toolpkg.AskUserRequest{}, toolpkg.AskUserResponse{}) })
	if a := agentByName(fleet, "worker"); a == nil || a.Approvals != 1 {
		t.Fatalf("a second resolve (no question open) changes nothing: %+v", a)
	}
}

// The focus watchdog never pulls the keys off a dialog: a hidden agent's
// ask_user shows over the Room as an app-level modal and must keep the
// keyboard (journey rounds 34-35: Space/Enter went to the Room composer
// instead, the question stayed "0/1 answered").
func TestFleetUIEnsureFocusLeavesADialogAlone(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	worker := addRoomPanel(t, fleet, ui, "worker")
	ui.callOnUI(func() {
		worker.OpenPalette() // a live layer on the hidden panel, owning the keyboard
		if !worker.DialogOpen() {
			t.Fatalf("fixture: the hidden panel should have a dialog open")
		}
		if f := ui.app.Focused(); f == nil || f.ID != "palette.filter" {
			t.Fatalf("fixture: the dialog's filter should hold the keys, got %v", f)
		}
		ui.ensureFocus()
		if f := ui.app.Focused(); f == nil || f.ID != "palette.filter" {
			t.Fatalf("the watchdog pulled the keys off a dialog: focused %v", f)
		}
	})
	// Esc on the dialog's filter closes it (a human's way out); with no
	// layer left, the watchdog hands the keys back to the Room composer.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && worker.DialogOpen() {
		time.Sleep(10 * time.Millisecond)
	}
	if worker.DialogOpen() {
		t.Fatal("Esc did not close the hidden panel's dialog")
	}
	ui.callOnUI(func() {
		ui.ensureFocus()
		if f := ui.app.Focused(); f == nil || f.ID != "tui2.room.composer" {
			t.Fatalf("after the dialog closes the Room composer takes the keys back, got %v", f)
		}
	})
}

func agentByName(fleet *peers.Fleet, name string) *peers.Agent {
	for _, a := range fleet.Agents() {
		if a.Name == name {
			return a
		}
	}
	return nil
}

func roomHasText(fleet *peers.Fleet, want string) bool { return countRoomText(fleet, want) > 0 }

func countRoomText(fleet *peers.Fleet, want string) int {
	n := 0
	for _, s := range roomTexts(fleet) {
		if strings.Contains(s, want) {
			n++
		}
	}
	return n
}

// A refused spawn reads in the Room's language, not as the fleet's English
// error with its package prefix (UX journey 2026-12-29:
// `创建失败：peers: agent "x" already exists`).
func TestSpawnFailureReadsInUILanguage(t *testing.T) {
	if got := zhUI().spawnFailure("ux-worker", errors.New(`peers: agent "ux-worker" already exists`)); !strings.Contains(got, "ux-worker 已存在") {
		t.Fatalf("duplicate: %q", got)
	}
	if got := zhUI().spawnFailure("bad name", errors.New(`peers: invalid agent name "bad name" (1-32 characters: letters, digits, _ and -)`)); !strings.Contains(got, "名字") || strings.Contains(got, "peers:") {
		t.Fatalf("bad name: %q", got)
	}
	if got := zhUI().spawnFailure("dev", errors.New("workspace /nope: no such file")); got != "workspace /nope: no such file" {
		t.Fatalf("other errors stay as they are: %q", got)
	}
}

// zhUI is a fleetUI with the zh catalog and no shell: the configured
// language before the home shell exists.
func zhUI() *fleetUI { return &fleetUI{cfg: zhTestConfig()} }

// zhTestConfig is the fixture's config with the zh UI language: the Room's
// strings are English keys the host translates (i18n 2026-12-29), and these
// tests read the Chinese a zh user sees.
func zhTestConfig() *config.Config {
	c := config.DefaultConfig()
	c.Language = "zh"
	return c
}

// TestFleetUITranslatorFollowsTheHomeShellThenTheConfig pins ui.tr (owner
// question 2026-12-29: Room mode had no i18n): the home shell's live language
// wins, the configured language stands in before a shell exists, and a
// language without a catalog renders the English key.
func TestFleetUITranslatorFollowsTheHomeShellThenTheConfig(t *testing.T) {
	ui := zhUI()
	if got := ui.tr("Room mode is not on"); got != "Room 模式未开启" {
		t.Fatalf("config language: %q", got)
	}
	if got := ui.trf("%s already exists (/agent list for the roster, or another name)", "dev"); got != "dev 已存在（/agent list 看名单，或换个名字）" {
		t.Fatalf("trf: %q", got)
	}
	// A home shell (the live language) wins over the config.
	sim := newCmdSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	home := tui2.New(tui2.Options{App: app, FrameHost: core.NewNode("tui2.frame.home"), NoFocus: true, OnSubmit: func(string) {}})
	home.SetLanguage("en")
	ui.host = &peerHost{homeShell: func() *tui2.Shell { return home }}
	if got := ui.tr("Room mode is not on"); got != "Room mode is not on" {
		t.Fatalf("the shell's language must win: %q", got)
	}
	home.SetLanguage("ja")
	if got := ui.tr("Room mode is not on"); got == "Room mode is not on" || got == "Room 模式未开启" {
		t.Fatalf("the shell's live language must be read every call: %q", got)
	}
	// Without either: the key.
	bare := &fleetUI{}
	if bare.tr("Room mode is not on") != "Room mode is not on" {
		t.Fatal("no config, no shell: the key verbatim")
	}
}
