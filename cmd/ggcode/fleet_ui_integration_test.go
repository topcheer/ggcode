package main

import (
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/tui2"
)

// fakeRunner is a peers.Runner that records wakes.
type fakeRunner struct {
	mu     sync.Mutex
	texts  []string
	images [][]string // per SubmitImages: the image paths of that turn
	closed int
}

func (r *fakeRunner) Submit(text string) error {
	r.mu.Lock()
	r.texts = append(r.texts, text)
	r.mu.Unlock()
	return nil
}
func (r *fakeRunner) Busy() bool    { return false }
func (r *fakeRunner) Cancel() error { return nil }
func (r *fakeRunner) Close() error  { r.mu.Lock(); r.closed++; r.mu.Unlock(); return nil }

func newCmdSim(t *testing.T, w, h int) tcell.SimulationScreen {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(w, h)
	t.Cleanup(sim.Fini)
	return sim
}

func runCmdApp(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w, h int) func() {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app.Run failed before ready: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app.Run not ready in time")
	}
	// tcell's Init() (called by App.Run) resets a simulation screen to 80x25:
	// restore the size and wipe the stale cells before the first full frame.
	done := make(chan struct{})
	app.Post(func() {
		sim.SetSize(w, h)
		app.RequestRender()
		close(done)
	})
	<-done
	var once sync.Once
	return func() {
		once.Do(func() {
			app.Quit()
			select {
			case <-errCh:
			case <-time.After(2 * time.Second):
			}
		})
	}
}

// wideRune reports the CJK / fullwidth ranges that occupy two cells.
func wideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF, r >= 0xFF00 && r <= 0xFF60, r >= 0x20000:
		return true
	}
	return false
}

// waitRoomText waits until a Room message contains want.
func waitRoomText(t *testing.T, fleet *peers.Fleet, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range fleet.Room().Messages() {
			if strings.Contains(m.Text, want) {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no Room message contains %q", want)
}

// simTextOn reads the simulation screen on the UI thread: the renderer
// draws from the app loop, so GetContents from the test goroutine races.
func simTextOn(app *opentui.App, sim tcell.SimulationScreen) string {
	done := make(chan string, 1)
	app.Post(func() { done <- simText(sim) })
	return <-done
}

func simText(sim tcell.SimulationScreen) string {
	sim.Show()
	cells, w, h := sim.GetContents()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			b.Write(cells[y*w+x].Bytes)
			r, _ := utf8.DecodeRune(cells[y*w+x].Bytes)
			if wideRune(r) {
				// The second cell of a wide rune: the renderer never writes it
				// (a real terminal shows the glyph over both cells), so a stale
				// narrow glyph from an earlier frame may linger in the simulation.
				x++
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// waitScreen renders until the screen contains want (or times out).
func waitScreen(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		app.Post(func() { app.RequestRender() })
		time.Sleep(20 * time.Millisecond)
		last = simTextOn(app, sim)
		if strings.Contains(last, want) {
			return last
		}
	}
	t.Fatalf("screen never showed %q; screen:\n%s", want, last)
	return last
}

func TestFleetUILandingRoomAndPanels(t *testing.T) {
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

	cfg := zhTestConfig()
	host := &peerHost{fleet: fleet, app: app}
	ui := newFleetUI(app, fleet, host, cfg)
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {},
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "AI CODING CLI TOOL"}}})
	home.SetLanguage("zh") // the fixture reads the zh UI (i18n 2026-12-29)
	homeRunner := &fakeRunner{}
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, homeRunner); err != nil {
		t.Fatal(err)
	}
	// Like startFleet: the home panel is mounted before the loop runs.
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	ui.refresh()
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	waitScreen(t, app, sim, "AI CODING CLI TOOL")

	// One agent: no Room landing, no back button.
	if strings.Contains(simTextOn(app, sim), "← Room") {
		t.Fatal("a single agent must not show the back button")
	}

	// Second agent: the Room becomes the landing screen, the host is created.
	// Like launchSpawn: the host comes up before afterSpawn (a real host
	// build hops to the UI thread, so afterSpawn itself must not build it).
	spawned, err := fleet.SpawnBuilt(peers.AgentSpec{Name: "reviewer", Role: "main", Workspace: hostWs, Charter: "review"}, "")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatalf("room host: %v", err)
	}
	app.Post(func() { ui.afterSpawn(spawned) })
	text := waitScreen(t, app, sim, "AGENTS")
	// The workspace path is truncated in the list; its prefix must show (the
	// temp dir differs by platform: /var/folders on macOS, /tmp on Linux).
	wsPrefix := hostWs
	if len(wsPrefix) > 5 {
		wsPrefix = wsPrefix[:5]
	}
	for _, want := range []string{"Room", "reviewer", "room · host", wsPrefix} {
		if !strings.Contains(text, want) {
			t.Fatalf("Room landing must show %q:\n%s", want, text)
		}
	}
	if _, ok := fleet.Agent(peers.NameRoom); !ok {
		t.Fatal("the Room host must exist with two agents")
	}

	// A human post wakes the host (routing) and lands in the stream.
	app.Post(func() { ui.onSay("who is reviewing?") })
	text = waitScreen(t, app, sim, "who is reviewing?")
	roomRunner := runners[peers.NameRoom]
	if roomRunner == nil {
		t.Fatalf("room runner missing: %v", runners)
	}
	roomRunner.mu.Lock()
	got := len(roomRunner.texts)
	roomRunner.mu.Unlock()
	if got != 1 {
		t.Fatalf("the room host must be woken once by a bare message, got %d", got)
	}
	// A mention wakes the named agent only.
	app.Post(func() { ui.onSay("@reviewer please start") })
	waitScreen(t, app, sim, "please start")
	reviewer := runners["reviewer"]
	reviewer.mu.Lock()
	got = len(reviewer.texts)
	reviewer.mu.Unlock()
	if got != 1 {
		t.Fatalf("reviewer must be woken once, got %d", got)
	}

	// Panels: the home panel shows the back button; Alt+R toggles back.
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	waitScreen(t, app, sim, "← Room")
	app.Post(ui.toggle)
	waitScreen(t, app, sim, "AGENTS")
	app.Post(func() { ui.Command("/continue") })
	waitRoomText(t, fleet, "继续")
	if fleet.Guard().Tripped() {
		t.Fatal("/continue must lift the guard")
	}

	// Close from the roster: the runner is released and the agent disappears.
	app.Post(func() { ui.closeAgent("reviewer", true) })
	// One agent left: the host is pruned and the home panel is the screen again.
	waitScreen(t, app, sim, "AI CODING CLI TOOL")
	if _, ok := fleet.Agent("reviewer"); ok {
		t.Fatal("reviewer must be gone from the roster")
	}
	if _, ok := fleet.Agent(peers.NameRoom); ok {
		t.Fatal("the Room host must be pruned with fewer than two agents")
	}
	roomRunner.mu.Lock()
	hostClosed := roomRunner.closed
	roomRunner.mu.Unlock()
	if hostClosed != 1 {
		t.Fatalf("room host runner closed = %d, want 1", hostClosed)
	}
	if strings.Contains(simTextOn(app, sim), "← Room") {
		t.Fatal("with one agent the back button must disappear")
	}
}

func TestFleetUISpawnCommandBuildsThroughFleet(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	ui := newFleetUI(app, fleet, &peerHost{fleet: fleet, app: app}, zhTestConfig())
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Errorf("add home: %v", err)
	}
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	app.Post(func() { ui.Command(`/agent spawn tester --charter "writes tests"`) })
	// home + tester + the Room host the spawn creates.
	waitScreen(t, app, sim, "3 个代理")
	a, ok := fleet.Agent("tester")
	if !ok {
		t.Fatal("tester must be in the roster")
	}
	if !strings.Contains(a.Charter, "writes tests") || a.SpawnedBy != "human" {
		t.Fatalf("spawn spec not honoured: %+v", a)
	}
	// Duplicate names are refused with a notice, not a second agent.
	app.Post(func() { ui.Command(`/agent spawn tester`) })
	// The duplicate is refused with a system row and nothing is spawned.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		if n := len(fleet.Room().Messages()); n >= 3 {
			break
		}
	}
	if n := fleet.Count(); n != 3 { // home + tester + room host
		t.Fatalf("fleet count = %d, want 3", n)
	}
}

// /agent spawn without --session/--new asks which session the newcomer loads;
// --new skips the picker.
func TestFleetUISpawnAsksForSessionUnlessNew(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {}, ActiveSessionID: "s-home"})
	home.SetLanguage("zh") // the fixture reads the zh UI (i18n 2026-12-29)
	host := &peerHost{fleet: fleet, app: app, homeShell: func() *tui2.Shell { return home }}
	ui := newFleetUI(app, fleet, host, zhTestConfig())
	_ = fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{})
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	ui.screens.Show(homeFrame)
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	waitScreen(t, app, sim, "AI CODING CLI TOOL")

	// Explicit --new: no picker, straight to the spawn.
	app.Post(func() { ui.Command("/agent spawn tester --new") })
	// home + tester + the Room host the spawn creates.
	waitScreen(t, app, sim, "3 个代理")
	if _, ok := fleet.Agent("tester"); !ok {
		t.Fatal("tester must be spawned without the picker")
	}
	// Every panel's status bar carries the back button and keeps its context
	// meter; the fleet summary lives in the panel's right sidebar (the Room
	// block, owner report 2027-01-02). The Room itself shows its own footer, so
	// open a panel.
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	waitScreen(t, app, sim, "← Room")

	// No session flag: the picker opens on the home shell over the Room.
	app.Post(func() { ui.Command("/agent spawn reviewer") })
	waitScreen(t, app, sim, "加载")
	if _, ok := fleet.Agent("reviewer"); ok {
		t.Fatal("the spawn must wait for the picker")
	}
	// Enter picks "New session" (first row) and the spawn runs (the home
	// panel is the screen, so the roster - not a header - is the evidence).
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	deadline := time.Now().Add(3 * time.Second)
	var a *peers.Agent
	var ok bool
	for time.Now().Before(deadline) {
		if a, ok = fleet.Agent("reviewer"); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ok || a == nil {
		t.Fatal("reviewer must be spawned after the pick")
	}
	if a.SessionID != "" {
		t.Fatalf("reviewer must spawn with a fresh session: %+v", a)
	}
	// Its panel is registered and opening it shows the back button too.
	app.Post(func() { ui.ShowAgent("reviewer") })
	waitScreen(t, app, sim, "← Room")
}

// Alt+B opens the Board from the Room; 'a' accepts the delivered task through
// the Board's CAS API; Alt+B returns to the Room. Alt+R toggles a panel and
// the Room.
func TestFleetUIBoardAcceptsDeliveredTaskAndAltKeys(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	homeFrame := core.NewNode("tui2.frame.home")
	var ui *fleetUI
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {}, ActiveSessionID: "s-home",
		OnRoomToggle: func() bool { ui.toggle(); return true },
		OnBoard:      func() bool { ui.ToggleBoard(); return true },
	})
	home.SetLanguage("zh") // the fixture reads the zh UI (i18n 2026-12-29)
	host := &peerHost{fleet: fleet, app: app, homeShell: func() *tui2.Shell { return home }}
	ui = newFleetUI(app, fleet, host, zhTestConfig())
	_ = fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{})
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	waitScreen(t, app, sim, "AI CODING CLI TOOL")
	// A second worker makes the Room the landing screen.
	app.Post(func() { ui.Command("/agent spawn tester --new") })
	waitScreen(t, app, sim, "Room")

	// A plan with one delivered task (the human accepts).
	b := fleet.Board()
	p, err := b.CreatePlan("refactor login", "ship it", homeAgentName, []peers.TaskSpec{{Title: "write the form", Owner: "tester"}})
	if err != nil {
		t.Fatal(err)
	}
	taskID := p.Tasks[0].ID
	p, err = b.StartTask(p.ID, p.Rev, taskID, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.DoneTask(p.ID, p.Rev, taskID, "tester", "done", "login.go"); err != nil {
		t.Fatal(err)
	}

	// Alt+B on the Room opens the Board with the plan and its task.
	sim.InjectKey(tcell.KeyRune, 'b', tcell.ModAlt)
	text := waitScreen(t, app, sim, "协调者")
	for _, want := range []string{"Board", taskID, "delivered", "tester"} {
		if !strings.Contains(strings.ReplaceAll(text, " ", ""), want) {
			t.Fatalf("board must show %q:\n%s", want, text)
		}
	}
	// 'a' accepts the selected (only) task through the Board.
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := fleet.Board().Plan(p.ID)
		if got.Tasks[0].State == "accepted" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := fleet.Board().Plan(p.ID)
	if got.Tasks[0].State != "accepted" {
		t.Fatalf("task state = %s, want accepted", got.Tasks[0].State)
	}
	waitScreen(t, app, sim, "accepted "+taskID)
	// Alt+B returns to the Room (landing).
	sim.InjectKey(tcell.KeyRune, 'b', tcell.ModAlt)
	waitScreen(t, app, sim, "Room")

	// Alt+R from the Room shows the last panel; Alt+R again the Room.
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	waitScreen(t, app, sim, "← Room")
	sim.InjectKey(tcell.KeyRune, 'r', tcell.ModAlt)
	waitScreen(t, app, sim, "Room")
	sim.InjectKey(tcell.KeyRune, 'r', tcell.ModAlt)
	waitScreen(t, app, sim, "← Room")
}

// TestFleetUILandingGuardKeepsATypedDraft pins the landing guard: when the
// second agent joins while the human has a draft in the panel they look at,
// the Room is announced (once) instead of replacing the screen; the switch
// lands by itself once the draft is gone, and opening a panel on purpose
// cancels it.
func TestFleetUILandingGuardKeepsATypedDraft(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(spec peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	sim := newCmdSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	host := &peerHost{fleet: fleet, app: app}
	ui := newFleetUI(app, fleet, host, zhTestConfig())
	homeFrame := core.NewNode("tui2.frame.home")
	home := tui2.New(tui2.Options{App: app, FrameHost: homeFrame, NoFocus: true, OnSubmit: func(string) {}, SessionName: "Ask a question",
		ActiveSessionID: "s-home", Sessions: []tui2.SessionSummary{{ID: "s-home", Title: "Ask a question"}}})
	home.SetLanguage("zh") // the fixture reads the zh UI (i18n 2026-12-29)
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	ui.RegisterAgent(homeAgentName, homeFrame, home)
	ui.refresh()
	stop := runCmdApp(t, app, sim, 120, 30)
	defer stop()
	waitScreen(t, app, sim, "SESSIONS")

	// A draft in the home panel: the Room is announced, the panel stays.
	app.Post(func() { home.SetComposerText("half-typed") })
	if _, err := fleet.SpawnBuilt(peers.AgentSpec{Name: "reviewer", Role: "main", Workspace: hostWs, Charter: "review"}, ""); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatalf("room host: %v", err)
	}
	spawned, _ := fleet.Agent("reviewer")
	app.Post(func() { ui.afterSpawn(spawned) })
	waitRoomText(t, fleet, "Room 就绪")
	if cur := currentFrameOn(app, ui); cur != homeFrame {
		t.Fatalf("a typed draft must keep the panel on screen, current = %p want %p", cur, homeFrame)
	}
	// Another refresh while the draft is there: no second notice.
	app.Post(func() { ui.refresh() })
	waitScreen(t, app, sim, "SESSIONS")
	if n := countRoomNotices(fleet, "Room 就绪"); n != 1 {
		t.Fatalf("the Room notice must be posted once, got %d", n)
	}

	// The draft goes away: the next refresh lands the Room by itself.
	app.Post(func() { home.SetComposerText(""); ui.refresh() })
	waitScreen(t, app, sim, "AGENTS")

	// Opening a panel on purpose cancels the pending switch: the next
	// refresh does not pull the human back to the Room.
	app.Post(func() { ui.ShowAgent(homeAgentName) })
	waitScreen(t, app, sim, "SESSIONS")
	app.Post(func() { ui.refresh() })
	time.Sleep(100 * time.Millisecond)
	if cur := currentFrameOn(app, ui); cur != homeFrame {
		t.Fatalf("a panel opened on purpose must stay, current = %p want %p", cur, homeFrame)
	}
}

func countRoomNotices(fleet *peers.Fleet, needle string) int {
	n := 0
	for _, m := range fleet.Room().Messages() {
		if m.Kind == peers.KindNotice && strings.Contains(m.Text, needle) {
			n++
		}
	}
	return n
}

// currentFrameOn reads the shown screen on the UI thread.
func currentFrameOn(app *opentui.App, ui *fleetUI) *core.Node {
	done := make(chan *core.Node, 1)
	app.Post(func() { done <- ui.screens.Current() })
	return <-done
}
