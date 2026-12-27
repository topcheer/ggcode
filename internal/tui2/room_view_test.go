package tui2

import (
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// roomTestSnapshot lists the Room host in the middle of the roster so the
// sidebar's host-first order is observable, and mixes a notice, a post and an
// @mentioned row in the stream.
func roomTestSnapshot() RoomSnapshot {
	now := time.Now()
	return RoomSnapshot{
		Messages: []RoomRow{
			{From: "room", Text: "welcome to the room", At: now, Kind: peers.KindNotice},
			{From: "human", Text: "@alpha please check the build", At: now, Kind: peers.KindPost},
			{From: "alpha", Text: "on it, running go test now", At: now, Kind: peers.KindPost},
			{From: "beta", Text: "@human can you review my PR?", At: now, Kind: peers.KindPost, Mentioned: true},
		},
		Agents: []AgentRow{
			{Name: "alpha", Role: "dev", Status: peers.StatusWorking, Tool: "go test ./...", Model: "glm-5.3", Workspace: "/ws/alpha", Elapsed: "0:12", Unread: 2},
			{Name: "room", Role: peers.RoleRoom, Status: peers.StatusIdle, Model: "glm-5.3", Workspace: "/ws/host", IsRoom: true, Approvals: 1},
			{Name: "beta", Role: "dev", Status: peers.StatusIdle, Model: "glm-5.3", Workspace: "/ws/beta"},
		},
		GuardStreak: 4, GuardLimit: 6, Working: 1, Unread: 2, Approvals: 1,
	}
}

// roomCallbacks records the Room screen's callbacks (they fire on the UI
// thread; tests read them under the lock).
type roomCallbacks struct {
	mu      sync.Mutex
	said    []string
	opened  []string
	closed  []string
	catchUp int
}

func (c *roomCallbacks) record(kind, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch kind {
	case "say":
		c.said = append(c.said, text)
	case "open":
		c.opened = append(c.opened, text)
	case "close":
		c.closed = append(c.closed, text)
	}
}

// has reports whether kind recorded text; waitForUI evaluates it on the UI
// thread, so the condition may also read the view's state alongside.
func (c *roomCallbacks) has(kind, text string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	var list []string
	switch kind {
	case "say":
		list = c.said
	case "open":
		list = c.opened
	case "close":
		list = c.closed
	}
	for _, s := range list {
		if s == text {
			return true
		}
	}
	return false
}

func (c *roomCallbacks) catchUps() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.catchUp
}

// The Room screen is designed for 120x30.
const (
	roomTestW      = 120
	roomTestH      = 30
	roomSidebarX   = roomTestW - roomSidebarWidth // first column of the AGENTS sidebar
	roomSidebarInX = roomSidebarX + 1             // its inner (padded) column: block borders
)

// roomRunAtSize runs the app loop and makes the simulation screen 120x30
// again: tcell's Init() (called by App.Run) resets a simulation screen to
// 80x25, so the size newSim set is restored here and the stale 80-wide cells
// are wiped before the first full-size frame is awaited.
func roomRunAtSize(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, frame *core.Node) {
	t.Helper()
	startRun(t, app)
	uiEval(t, app, func() bool {
		sim.SetSize(roomTestW, roomTestH)
		sim.Clear()
		sim.Show()
		app.RequestRender()
		return true
	})
	waitForUI(t, app, "frame laid out at 120x30", func() bool {
		return frame.Bounds.W == roomTestW && frame.Bounds.H == roomTestH
	})
}

// newRoomView builds the Room screen, applies snap, mounts the frame as the
// shown screen (Screens.Show) and runs the app loop at 120x30.
func newRoomView(t *testing.T, snap RoomSnapshot) (*RoomView, *opentui.App, tcell.SimulationScreen, *roomCallbacks) {
	t.Helper()
	cb := &roomCallbacks{}
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:          app,
		OnSay:        func(text string) { cb.record("say", text) },
		OnOpenAgent:  func(name string) { cb.record("open", name) },
		OnCloseAgent: func(name string) { cb.record("close", name) },
		OnCatchUp:    func() { cb.mu.Lock(); cb.catchUp++; cb.mu.Unlock() },
	})
	v.Update(snap)
	NewScreens(app).Show(v.Frame())
	roomRunAtSize(t, app, sim, v.Frame())
	return v, app, sim, cb
}

// roomStripped is the screen text without blanks: the simulation screen reports
// the trailing cell of every wide glyph as a blank, so a zh label only matches
// blank-free ("需 要 权 限").
func roomStripped(t *testing.T, app *opentui.App, sim tcell.SimulationScreen) string {
	t.Helper()
	return strings.ReplaceAll(uiText(t, app, sim), " ", "")
}

// roomRowContaining returns the index of the screen line whose blank-free text
// contains want (compared blank-free), or -1.
func roomRowContaining(text, want string) int {
	want = strings.ReplaceAll(want, " ", "")
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(strings.ReplaceAll(line, " ", ""), want) {
			return i
		}
	}
	return -1
}

// roomWantAll fails for every want missing from got (both compared blank-free).
func roomWantAll(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if w := strings.ReplaceAll(want, " ", ""); !strings.Contains(got, w) {
			t.Errorf("room screen missing %q", want)
		}
	}
}

// roomCellColor returns the rune and foreground colour of the cell at (x, y).
func roomCellColor(sim tcell.SimulationScreen, x, y int) (rune, tcell.Color) {
	r, _, style, _ := sim.GetContent(x, y)
	fg, _, _ := style.Decompose()
	return r, fg
}

func TestRoomViewRendersStreamAgentsAndHeader(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomTestSnapshot())
	text := waitText(t, app, sim, "AGENTS")
	roomWantAll(t, strings.ReplaceAll(text, " ", ""),
		// Header: title, counts, right-aligned key hint.
		"Room · 3 agents", "◆ 1 working", "① 2 unread", "⚠ 1 approvals",
		"enter 打开面板 · x 关闭 · c 补进度 · Alt+B board",
		// Stream: "name_role  text" (the host reads as "host").
		"room_host  welcome to the room",
		"human  @alpha please check the build",
		"alpha_dev  on it, running go test now",
		"beta_dev  @human can you review my PR?",
		// Sidebar blocks: status line with badges, tool, workspace · model.
		"● working 0:12  alpha", "① 2", "go test ./...", "/ws/alpha · glm-5.3",
		"○ idle  room · host", "⚠ 1", "last task", "/ws/host · glm-5.3",
		"○ idle  beta", "/ws/beta · glm-5.3",
		// Status bar: guard meter and the hint.
		"guard ▮▮▮▮▯▯ 4/6", "Alt+R 切换 · Alt+B board",
	)

	// The Room host block comes first even though the roster lists it second.
	host, alpha := roomRowContaining(text, "room · host"), roomRowContaining(text, "/ws/alpha")
	if host < 0 || alpha < 0 || host >= alpha {
		t.Fatalf("room host block must come first: host row %d, alpha row %d:\n%s", host, alpha, text)
	}
	// Newest message last.
	welcome, beta := roomRowContaining(text, "welcome to the room"), roomRowContaining(text, "can you review my PR?")
	if welcome < 0 || beta < welcome {
		t.Fatalf("stream must render oldest first: welcome row %d, beta row %d:\n%s", welcome, beta, text)
	}

	// The default selection is the host block: accent left border, while the
	// other blocks carry the plain rule.
	if got := uiEval(t, app, func() string { return v.SelectedAgent() }); got != "room" {
		t.Fatalf("SelectedAgent = %q, want room", got)
	}
	if r, fg := roomCellColor(sim, roomSidebarInX, host); r != '▌' || fg != tcell.PaletteColor(75) {
		t.Fatalf("selected block border = %q fg %v, want ▌ in the accent colour", r, fg)
	}
	if r, fg := roomCellColor(sim, roomSidebarInX, alpha); r != '▌' || fg == tcell.PaletteColor(75) {
		t.Fatalf("unselected block border = %q fg %v, want ▌ in the plain border colour", r, fg)
	}
	// An @mentioned message renders its text in the warning colour.
	line := strings.Split(text, "\n")[beta]
	if r, fg := roomCellColor(sim, strings.Index(line, "@human"), beta); r != '@' || fg != tcell.PaletteColor(220) {
		t.Fatalf("mentioned text cell = %q fg %v, want @ in the warning colour", r, fg)
	}
}

func TestRoomViewComposerSubmitsAndClears(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomTestSnapshot())
	waitText(t, app, sim, "AGENTS")
	// The composer holds the focus by default and shows its placeholder.
	waitForUI(t, app, "composer focused by default", func() bool { return app.Focused() == v.composer.Node })
	roomWantAll(t, roomStripped(t, app, sim), "发到 Room（@agent 点名，不 @ 交给 room 主持人）…")

	sim.InjectKeyBytes([]byte("hello @alpha please review"))
	waitText(t, app, sim, "hello @alpha please review")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "OnSay received the text", func() bool { return cb.has("say", "hello @alpha please review") })
	if got := uiEval(t, app, func() string { return v.composer.Value() }); got != "" {
		t.Fatalf("composer not cleared after submit: %q", got)
	}
	waitNoText(t, app, sim, "hello @alpha please review")
}

func TestRoomViewAgentsListKeys(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomTestSnapshot())
	text := waitText(t, app, sim, "AGENTS")

	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab focuses the agents list", func() bool { return app.Focused() == v.agents })
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "▼ moves to alpha", func() bool { return v.SelectedAgent() == "alpha" })
	sim.InjectKey(tcell.KeyUp, 0, 0)
	waitForUI(t, app, "▲ moves back to the room host", func() bool { return v.SelectedAgent() == "room" })
	sim.InjectKeyBytes([]byte("j"))
	waitForUI(t, app, "j moves down", func() bool { return v.SelectedAgent() == "alpha" })
	sim.InjectKeyBytes([]byte("k"))
	waitForUI(t, app, "k moves up", func() bool { return v.SelectedAgent() == "room" })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "enter opens the selected agent", func() bool { return cb.has("open", "room") })
	sim.InjectKeyBytes([]byte("x"))
	waitForUI(t, app, "x closes the selected agent", func() bool { return cb.has("close", "room") })
	sim.InjectKeyBytes([]byte("c"))
	waitForUI(t, app, "c asks for a catch-up", func() bool { return cb.catchUps() == 1 })

	// Any other typed key goes to the composer and moves the focus there.
	sim.InjectKeyBytes([]byte("h"))
	waitForUI(t, app, "other keys reach the composer", func() bool {
		return app.Focused() == v.composer.Node && v.composer.Value() == "h"
	})
	// Tab toggles back to the list; Shift+Tab returns to the composer.
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab focuses the agents list again", func() bool { return app.Focused() == v.agents })
	sim.InjectKey(tcell.KeyBacktab, 0, 0)
	waitForUI(t, app, "Shift+Tab returns to the composer", func() bool { return app.Focused() == v.composer.Node })

	// Clicking a block selects and opens it.
	y := roomRowContaining(text, "/ws/beta") - 2
	if y < 0 {
		t.Fatalf("beta block not rendered:\n%s", text)
	}
	clickCell(t, sim, roomSidebarInX+8, y)
	waitForUI(t, app, "click opens the clicked agent", func() bool {
		return cb.has("open", "beta") && v.SelectedAgent() == "beta"
	})
}

func TestRoomViewUpdateReplacesRowsAndKeepsSelection(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomTestSnapshot())
	waitText(t, app, sim, "on it, running go test now")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "agents list focused", func() bool { return app.Focused() == v.agents })
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "alpha selected", func() bool { return v.SelectedAgent() == "alpha" })

	// A new snapshot: other messages, alpha now listed after beta, guard full.
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{From: "beta", Text: "brand new message", Kind: peers.KindPost},
		{From: "alpha", Text: "second new line", Kind: peers.KindPost},
	}
	snap.Agents = []AgentRow{snap.Agents[2], snap.Agents[0], snap.Agents[1]}
	snap.GuardStreak = 6
	uiEval(t, app, func() bool { v.Update(snap); return true })

	text := waitNoText(t, app, sim, "on it, running go test now")
	roomWantAll(t, strings.ReplaceAll(text, " ", ""), "brand new message", "second new line", "guard ▮▮▮▮▮▮ 6/6")
	host, beta, alpha := roomRowContaining(text, "room · host"), roomRowContaining(text, "/ws/beta"), roomRowContaining(text, "/ws/alpha")
	if host < 0 || beta < 0 || alpha < 0 || !(host < beta && beta < alpha) {
		t.Fatalf("blocks must be host, beta, alpha; got rows %d %d %d:\n%s", host, beta, alpha, text)
	}
	// The selection stays on the same name at its new position.
	if got := uiEval(t, app, func() string { return v.SelectedAgent() }); got != "alpha" {
		t.Fatalf("SelectedAgent = %q after Update, want alpha kept by name", got)
	}
	if r, _ := roomCellColor(sim, roomSidebarInX, alpha); r != '▌' {
		t.Fatalf("moved selection must keep its border, got %q", r)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "enter opens the kept selection", func() bool { return cb.has("open", "alpha") })

	// When the selected agent is gone the selection falls back to the first block.
	snap.Agents = []AgentRow{{Name: "beta", Role: "dev", Status: peers.StatusIdle, Workspace: "/ws/beta"}}
	snap.Messages = nil
	uiEval(t, app, func() bool { v.Update(snap); return true })
	waitForUI(t, app, "selection falls back to the first block", func() bool { return v.SelectedAgent() == "beta" })
	text = waitNoText(t, app, sim, "brand new message")
	roomWantAll(t, strings.ReplaceAll(text, " ", ""), "AGENTS", "/ws/beta")
}

func TestRoomViewGuardTrippedShowsHumanInputNeeded(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomTestSnapshot())
	waitText(t, app, sim, "guard ▮▮▮▮▯▯ 4/6")

	snap := roomTestSnapshot()
	snap.GuardTripped = true
	uiEval(t, app, func() bool { v.Update(snap); return true })

	text := waitText(t, app, sim, "/continue")
	y := roomRowContaining(text, "guard:")
	if y < 0 {
		t.Fatalf("tripped notice not rendered:\n%s", text)
	}
	// The notice replaces the meter: no "streak/limit" counts remain on the
	// status line, and the zh text is there (blank-free; the simulation screen
	// may echo a stale glyph in a wide char's trailing cell after a redraw).
	line := strings.ReplaceAll(strings.Split(text, "\n")[y], " ", "")
	for _, want := range []string{"guard:", "/continue"} {
		if !strings.Contains(line, want) {
			t.Errorf("status line %q missing %q", line, want)
		}
	}
	// The zh words are compared Han-only (the hint's "切换" follows on the same
	// line): the simulation screen may echo a stale glyph in a wide char's
	// trailing cell after a redraw.
	var zh strings.Builder
	for _, r := range line {
		if unicode.Is(unicode.Han, r) {
			zh.WriteRune(r)
		}
	}
	if got := zh.String(); !strings.HasPrefix(got, "需要人类输入") {
		t.Errorf("status line %q: zh text %q, want it to start with 需要人类输入", line, got)
	}
	if strings.Contains(line, "4/6") || strings.Contains(line, "▮▮") {
		t.Fatalf("the guard bar must give way to the tripped notice: %q", line)
	}
	// The notice renders in the warning colour.
	if r, fg := roomCellColor(sim, 1, y); r != 'g' || fg != tcell.PaletteColor(220) {
		t.Fatalf("tripped notice cell = %q fg %v, want g in the warning colour", r, fg)
	}
}

// TestRoomViewFrameIsOneUnparentedRoot pins the host contract: Frame is a
// single root node sized to the screen with the Shell's background fill.
func TestRoomViewFrameIsOneUnparentedRoot(t *testing.T) {
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	th := DefaultTheme()
	v := NewRoomView(RoomViewOptions{App: app, Theme: &th, OnSay: func(string) {}})
	frame := v.Frame()
	if frame.ParentNode != nil {
		t.Fatal("Frame must be unparented so Screens can mount it")
	}
	if frame.Style.Direction != core.Column || frame.Style.Width != core.Percent(100) || frame.Style.Height != core.Percent(100) {
		t.Fatal("Frame must be a column filling the screen")
	}
	if got := v.SelectedAgent(); got != "" {
		t.Fatalf("SelectedAgent before any Update = %q, want empty", got)
	}
	if app.Focused() != v.composer.Node {
		t.Fatal("construction must focus the composer")
	}
	NewScreens(app).Show(frame)
	roomRunAtSize(t, app, sim, frame)
	// A blank Room: title, empty AGENTS sidebar, placeholder, guard 0/0.
	roomWantAll(t, roomStripped(t, app, sim), "Room · 0 agents", "AGENTS", "guard 0/0")
}

// TestRoomViewMentionCompletion pins Tab completion of the @mention being
// typed: agents first, then "human"/"all"; Shift+Tab cycles back; with no
// partial mention Tab still toggles composer and agents list.
func TestRoomViewMentionCompletion(t *testing.T) {
	v, app, sim, _ := newRoomView(t, roomTestSnapshot())
	value := func() string {
		done := make(chan string, 1)
		app.Post(func() { done <- v.composer.Value() })
		return <-done
	}
	// Keys are processed on the loop one by one: wait for each result.
	waitValue := func(step, want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if got := value(); got == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: composer = %q, want %q", step, value(), want)
	}
	uiEval(t, app, func() bool { v.Focus(); return true })
	sim.InjectKeyBytes([]byte("@al"))
	waitValue("typed", "@al")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("Tab", "@alpha")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("second Tab", "@all")
	sim.InjectKey(tcell.KeyTab, 0, tcell.ModShift)
	waitValue("Shift+Tab", "@alpha")
	// A new prefix restarts the cycle at its first match.
	app.Post(func() { v.composer.SetValue("please @be") })
	waitValue("new prefix", "please @be")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitValue("beta", "please @beta")
	// No partial mention: Tab leaves the composer for the agents list.
	app.Post(func() { v.composer.SetValue("no mention here") })
	waitValue("plain text", "no mention here")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		focused := make(chan bool, 1)
		app.Post(func() { focused <- app.Focused() == v.agents })
		if <-focused {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Tab without a mention must focus the agents list")
}
