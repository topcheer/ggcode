package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// roomUI is the single-agent start: the home panel is the screen.
func roomUI(t *testing.T) (*peers.Fleet, *fleetUI, map[string]*fakeRunner, tcell.SimulationScreen) {
	t.Helper()
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	runners := map[string]*fakeRunner{}
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) {
		r := &fakeRunner{}
		runners[spec.Name] = r
		return r, nil
	}
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{fleet: fleet, app: app}
	ui := newFleetUI(app, fleet, host, zhTestConfig())
	homeFrame := core.NewNode("tui2.frame.home")
	// IsVisible as the real host installs it (tui2_open.go): hidden under
	// the Room, the home shell's shortcuts must not act.
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {},
		IsVisible:       func() bool { return ui.screens.Current() == homeFrame },
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "HOME PANEL"}}})
	home.SetLanguage("zh") // the fixture reads the zh UI (i18n 2026-12-29)
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	host.homeShell = func() *tui2.Shell { return home }
	home.SetConsoleMirror(func(text string) { ui.consoleLine(text) })
	ui.refresh()
	stop := runCmdApp(t, app, sim, 120, 30)
	t.Cleanup(stop)
	waitScreen(t, app, sim, "AI CODING CLI TOOL")
	return fleet, ui, runners, sim
}

// TestFleetUIRoomTurnsRoomModeOn: in single-agent mode /room brings the
// Room host up beside home, the Room becomes the landing screen; a second
// /room changes nothing.
func TestFleetUIRoomTurnsRoomModeOn(t *testing.T) {
	fleet, ui, runners, sim := roomUI(t)
	if ui.landing || fleet.RoomActive() {
		t.Fatal("one agent: the home panel is the screen")
	}
	if !uiCommandHandled(ui, "/room") {
		t.Fatal("/room must be owned by the fleet UI")
	}
	// The host is built off the UI thread (a synchronous build would wait
	// for the UI thread to run its own request): the Room lands a beat later.
	waitScreen(t, ui.app, sim, "Alt+B board")
	if !fleet.RoomActive() || !fleet.RoomOn() || !ui.landing {
		t.Fatalf("/room must turn Room mode on: active=%v on=%v landing=%v", fleet.RoomActive(), fleet.RoomOn(), ui.landing)
	}
	if runners[peers.NameRoom] == nil || len(fleet.Agents()) != 2 {
		t.Fatalf("the Room holds room + home: %+v", fleet.Agents())
	}
	if cur := ui.screens.Current(); cur != ui.roomFrame {
		t.Fatal("the Room must be the screen after /room")
	}
	// Already on: no rebuild, no new notice (the Room is shown, nothing else).
	before := len(fleet.Room().Messages())
	uiCommand(ui, "/room")
	if len(fleet.Room().Messages()) != before || len(fleet.Agents()) != 2 {
		t.Fatal("a second /room must be ignored")
	}
	// The Room header shows the Room with no name yet (no LAN chat here).
	// The frame switch above is synchronous, the redraw is not: wait for the
	// Room's own header hint (verify-ci runs the package under -p 1 and
	// GOMAXPROCS=1, where a plain read could still catch the home banner).
	if text := waitScreen(t, ui.app, sim, "Alt+B board"); !strings.Contains(text, "Room") {
		t.Fatalf("the Room header must show:\n%s", text)
	}
}

// TestFleetUIRoomCloseDeletesTheRoom: /room close leaves home only, clears
// the name and the persisted files, and the home panel is the screen.
func TestFleetUIRoomCloseDeletesTheRoom(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	// The host is built off the UI thread: the Room lands a beat later, and
	// naming or closing before that would race the build.
	waitScreen(t, ui.app, sim, "Alt+B board")
	if err := fleet.SetRoomName("nova"); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.HumanSay("hello room"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(fleet.HostWorkspace(), "room")
	uiCommand(ui, "/room close")
	if fleet.RoomActive() || fleet.RoomOn() || fleet.RoomName() != "" || ui.landing {
		t.Fatalf("Room mode must be off: active=%v on=%v name=%q landing=%v", fleet.RoomActive(), fleet.RoomOn(), fleet.RoomName(), ui.landing)
	}
	if len(fleet.Agents()) != 1 {
		t.Fatalf("only home stays: %+v", fleet.Agents())
	}
	// meta.json stays as the dissolve marker (off + dissolved_at): the next
	// start drops roster entries created before it.
	if raw, err := os.ReadFile(filepath.Join(dir, peers.MetaFile)); err != nil ||
		!strings.Contains(string(raw), `"dissolved_at"`) || strings.Contains(string(raw), `"on":true`) {
		t.Fatalf("meta.json must record the dissolve: %s %v", raw, err)
	}
	// Closing again is refused politely (nothing to close).
	uiCommand(ui, "/room close")
	if strings.Contains(strings.Join(roomTexts(fleet), "\n"), "room 主持人已退出") {
		t.Fatal("a no-op close must not claim the host left")
	}
}

func roomTexts(f *peers.Fleet) []string {
	var out []string
	for _, m := range f.Room().Messages() {
		out = append(out, m.Text)
	}
	return out
}

// TestFleetUIRoomCloseWithoutHostOrSwitch: a restored roster holds agents
// but no Room host and no switch (owner report 2026-12-30: 15 agents after a
// dissolve, "Room mode is not on" on every /room close, the Room never
// went away). The Room is still the screen, so /room close must dissolve it:
// home only, the marker on disk, the home panel back.
func TestFleetUIRoomCloseWithoutHostOrSwitch(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	for _, name := range []string{"a1", "a2", "a3"} {
		if err := fleet.Add(&peers.Agent{Name: name, Role: "developer", Workspace: fleet.HostWorkspace(), Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
			t.Fatal(err)
		}
	}
	ui.refresh()
	if fleet.RoomActive() || fleet.RoomOn() || !ui.landing {
		t.Fatalf("fixture: a restored fleet with no host lands on the Room: active=%v on=%v landing=%v", fleet.RoomActive(), fleet.RoomOn(), ui.landing)
	}
	uiCommand(ui, "/room close")
	if len(fleet.Agents()) != 1 || ui.landing || fleet.Count() != 1 {
		t.Fatalf("/room close must leave home only, got %+v (landing=%v)", fleet.Agents(), ui.landing)
	}
	if cur := ui.screens.Current(); cur == ui.roomFrame {
		t.Fatal("the home panel must be the screen after /room close")
	}
	dir := filepath.Join(fleet.HostWorkspace(), "room")
	if raw, err := os.ReadFile(filepath.Join(dir, peers.MetaFile)); err != nil || !strings.Contains(string(raw), `"dissolved_at"`) {
		t.Fatalf("meta.json must record the dissolve: %s %v", raw, err)
	}
	if text := waitScreen(t, ui.app, sim, "输入消息或 /命令"); strings.Contains(text, "Alt+B board") {
		t.Fatalf("the home panel must be back on screen, not the Room:\n%s", text)
	}
}

// TestFleetUIRoomNameFollowsTheLANNick: /room setname renames the Room and
// the seat's LAN nick; a /nick change renames the Room back; the header
// shows the LAN nick by default.
func TestFleetUIRoomNameFollowsTheLANNick(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	if err := hub.SetNickRoleTeam("eager", "developer", "ggcode"); err != nil {
		t.Fatal(err)
	}
	ui.fleetLAN = newFleetLAN(hub, fleet)
	// Like startFleet: the nick's change is the Room's.
	hub.SetOnSelfNick(func(name string) {
		if err := fleet.SetRoomName(name); err != nil {
			t.Errorf("room name after nick change: %v", err)
		}
	})
	if got := ui.roomName(); got != "eager" {
		t.Fatalf("the default Room name is the LAN nick: %q", got)
	}
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Room · eager")

	uiCommand(ui, "/room setname  nova ")
	if fleet.RoomName() != "nova" {
		t.Fatalf("RoomName = %q", fleet.RoomName())
	}
	if hub.HumanNick() != "nova_developer" || hub.AgentNick() != "nova_developer_agent" {
		t.Fatalf("the LAN nick must follow the Room name: %q / %q", hub.HumanNick(), hub.AgentNick())
	}
	waitScreen(t, ui.app, sim, "Room · nova")

	// The other way: /nick zen renames the Room.
	if err := hub.SetNickRoleTeam("zen", hub.Role(), hub.Team()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for fleet.RoomName() != "zen" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fleet.RoomName() != "zen" {
		t.Fatalf("a /nick change must rename the Room: %q", fleet.RoomName())
	}
	// Invalid names are refused with a notice and change nothing.
	uiCommand(ui, "/room setname")
	uiCommand(ui, "/room setname bad\x1bname")
	if fleet.RoomName() != "zen" || hub.HumanNick() != "zen_developer" {
		t.Fatalf("an invalid name must change nothing: %q %q", fleet.RoomName(), hub.HumanNick())
	}
}

// TestFleetUICompletions pins what /agent and /room offer at each word.
func TestFleetUICompletions(t *testing.T) {
	fleet, ui, _, _ := roomUI(t)
	uiCommand(ui, "/room")
	if err := fleet.Add(&peers.Agent{Name: "alice", Role: "developer", Workspace: fleet.HostWorkspace(), Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	names := func(s []tui2.SlashSuggestion) string {
		var out []string
		for _, c := range s {
			out = append(out, c.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(ui.agentCompletions(nil, "")); got != "spawn,close,list,subscribe,home,alice" {
		t.Fatalf("/agent: %q", got)
	}
	if got := names(ui.agentCompletions([]string{"sp"}, "")); got != "" {
		t.Fatalf("an unknown word offers nothing: %q", got)
	}
	if got := names(ui.agentCompletions([]string{"spawn"}, "-")); got != "--workspace,--worktree,--model,--session,--new,--charter" {
		t.Fatalf("/agent spawn -: %q", got)
	}
	// The shell narrows a partial word itself (slash_complete.go); the
	// completer answers for the dash only.
	if got := names(ui.agentCompletions([]string{"spawn"}, "--w")); got != "--workspace,--worktree,--model,--session,--new,--charter" {
		t.Fatalf("/agent spawn --w: %q", got)
	}
	if got := names(ui.agentCompletions([]string{"spawn"}, "rev")); got != "" {
		t.Fatalf("a free role name offers nothing: %q", got)
	}
	if got := names(ui.agentCompletions([]string{"close"}, "")); got != "alice" {
		t.Fatalf("/agent close: home and the Room host are not offered: %q", got)
	}
	if got := names(ui.agentCompletions([]string{"subscribe"}, "")); got != "home,alice" {
		t.Fatalf("/agent subscribe: %q", got)
	}
	if got := names(ui.agentCompletions([]string{"subscribe", "alice"}, "")); got != "mentions,all,none" {
		t.Fatalf("/agent subscribe alice: %q", got)
	}
	if got := names(ui.roomCompletions(nil, "")); got != "close,setname" {
		t.Fatalf("/room: %q", got)
	}
	if got := names(ui.roomCompletions([]string{"setname"}, "")); got != "Room" {
		t.Fatalf("/room setname offers the current name: %q", got)
	}
	if got := names(ui.roomCompletions([]string{"close"}, "")); got != "" {
		t.Fatalf("/room close takes no argument: %q", got)
	}
}

// TestFleetUINoticeShowsAtOnce: a Room notice (a refused command, a mode
// switch) is on the screen at once - not after the human switches to an
// agent panel and back (owner report 2026-12-28).
func TestFleetUINoticeShowsAtOnce(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	before := len(fleet.Room().Messages())
	uiCommand(ui, "/continue")
	waitScreen(t, ui.app, sim, "已解除对话限制")
	if len(fleet.Room().Messages()) != before+1 {
		t.Fatalf("the notice must be one Room row, got %d new", len(fleet.Room().Messages())-before)
	}
	if ui.screens.Current() != ui.roomFrame {
		t.Fatal("a notice keeps the Room on screen")
	}
}

// TestFleetUIRoomRoutesProcessCommandsToHome: webui, share, et, model,
// effort, config, MCP... are the process's commands - the home shell runs
// them when typed in the Room, and its answer shows in the Room stream as a
// "⌂" row at once (owner report 2026-12-28: "在room里面这些命令现在是完全不可用的").
func TestFleetUIRoomRoutesProcessCommandsToHome(t *testing.T) {
	fleet, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	before := len(fleet.Room().Messages())
	uiSay(ui, "/nosuchcommand")
	// The Room runs in zh here, and the home's reply is a catalog row: the
	// unknown-command notice follows the interface language (audit follow-up 2).
	waitScreen(t, ui.app, sim, "⌂ 未知命令 /nosuchcommand")
	if len(fleet.Room().Messages()) != before {
		t.Fatalf("a slash typed in the Room is never posted to the ring, got %d new rows", len(fleet.Room().Messages())-before)
	}
	if ui.screens.Current() != ui.roomFrame {
		t.Fatal("a reply-only command keeps the Room on screen")
	}
	// The Room's own help names the split.
	uiSay(ui, "/help")
	waitScreen(t, ui.app, sim, "由 home agent 执行")
}

// TestFleetUIRoomDialogCommandShowsHome: a command that opens a dialog on
// the home panel (/keys here) shows that panel, so the human sees what they
// asked for; the Room stays one Alt+R away.
func TestFleetUIRoomDialogCommandShowsHome(t *testing.T) {
	_, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	if ui.screens.Current() == ui.frames[homeAgentName] {
		t.Fatal("precondition: the Room is the screen")
	}
	uiSay(ui, "/keys")
	home := ui.host.homeShell()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ok := make(chan bool, 1)
		ui.app.Post(func() { ok <- ui.screens.Current() == ui.frames[homeAgentName] && home.DialogOpen() })
		if <-ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the home panel with its dialog must be shown")
}

// The IM panel is not a process command: the binding a panel makes belongs
// to the agent whose panel it is (owner rule 2027-01-01 - in Room mode home
// is just the seat the process was started with), so /im and its aliases
// typed in a seat panel are the seat's own and are never forwarded to home.
func TestFleetUIIMCommandIsThePanelsOwn(t *testing.T) {
	for _, cmd := range []string{"/im", "/tg", "/wechat"} {
		if isProcessCommand(cmd) {
			t.Fatalf("%s must not be forwarded to home any more", cmd)
		}
		if !tui2.IsIMPanelCommand(cmd) {
			t.Fatalf("%s must open the IM panel", cmd)
		}
	}
	if !isProcessCommand("/share") || !isProcessCommand("/restart") {
		t.Fatal("the lifecycle-only group stays forwarded")
	}
}

// From the Room, /im opens the IM panel on the Room host (a binding made
// there is the Room host's), showing that panel; home is the fallback only
// while the Room host has no panel.
func TestFleetUIRoomIMCommandRunsOnTheRoomHost(t *testing.T) {
	_, ui, _, sim := roomUI(t)
	uiCommand(ui, "/room")
	waitScreen(t, ui.app, sim, "Alt+B board")
	// /room already created the Room host agent in the fleet; give it the
	// panel the real host registers (fleet_ui.go RegisterAgent).
	frame := core.NewNode("tui2.frame.peer." + peers.NameRoom)
	room := tui2.New(tui2.Options{App: ui.app, FrameHost: frame, NoFocus: true, OnSubmit: func(string) {},
		IsVisible: func() bool { return ui.screens.Current() == frame },
		// The real Room host's shell carries the IM panel hooks (its own, see
		// peer_seat.go); the panel opens only when a provider is wired.
		IMProvider:      func() []tui2.IMAdapterInfo { return nil },
		ActiveSessionID: "s-room", Sessions: []tui2.SessionSummary{{ID: "s-room", Title: "ROOM"}}})
	ui.callOnUI(func() { ui.RegisterAgent(peers.NameRoom, frame, room) })
	uiSay(ui, "/im")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ok := make(chan bool, 1)
		ui.app.Post(func() { ok <- ui.screens.Current() == ui.frames[peers.NameRoom] && room.DialogOpen() })
		if <-ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the Room's /im must open the IM panel on the Room host and show it")
}
