package tui2

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/util"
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
	replies []roomReply
	opened  []string
	closed  []string
	catchUp int
}

// roomReply is one threaded answer the view handed OnReply.
type roomReply struct {
	text      string
	inReplyTo int64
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

func (c *roomCallbacks) recordReply(text string, inReplyTo int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replies = append(c.replies, roomReply{text, inReplyTo})
}

// replies_ is a copy of the threaded answers recorded so far.
func (c *roomCallbacks) repliesSoFar() []roomReply {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]roomReply(nil), c.replies...)
}

func (c *roomCallbacks) catchUps() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.catchUp
}

// says is how many texts OnSay received.
func (c *roomCallbacks) says() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.said)
}

// The Room screen is designed for 120x30.
const (
	roomTestW      = 120
	roomTestH      = 30
	roomSidebarX   = roomTestW - roomSidebarWidth // first column of the AGENTS sidebar
	roomSidebarInX = roomSidebarX + 1             // its inner (padded) column: block borders
)

// roomRunAtSize runs the app loop and makes the simulation screen 120x30.
func roomRunAtSize(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, frame *core.Node) {
	t.Helper()
	roomRunAtSizeWH(t, app, sim, frame, roomTestW, roomTestH)
}

// roomRunAtSizeWH runs the app loop and makes the simulation screen w x h:
// tcell's Init() (called by App.Run) resets a simulation screen to 80x25, so
// the size newSim set is restored here and the stale cells are wiped before
// the first full-size frame is awaited.
func roomRunAtSizeWH(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, frame *core.Node, w, h int) {
	t.Helper()
	startRun(t, app)
	uiEval(t, app, func() bool {
		sim.SetSize(w, h)
		sim.Clear()
		sim.Show()
		app.RequestRender()
		return true
	})
	waitForUI(t, app, fmt.Sprintf("frame laid out at %dx%d", w, h), func() bool {
		return frame.Bounds.W == w && frame.Bounds.H == h
	})
}

// newRoomView builds the Room screen, applies snap, mounts the frame as the
// shown screen (Screens.Show) and runs the app loop at 120x30.
func newRoomView(t *testing.T, snap RoomSnapshot) (*RoomView, *opentui.App, tcell.SimulationScreen, *roomCallbacks) {
	t.Helper()
	return newRoomViewAt(t, snap, roomTestW, roomTestH)
}

// newRoomViewAt is newRoomView at an arbitrary terminal size.
func newRoomViewAt(t *testing.T, snap RoomSnapshot, w, h int) (*RoomView, *opentui.App, tcell.SimulationScreen, *roomCallbacks) {
	t.Helper()
	cb := &roomCallbacks{}
	sim := newSim(t, w, h)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:          app,
		Tr:           func(text string) string { return trUILang("zh", text) },
		OnSay:        func(text string) { cb.record("say", text) },
		OnReply:      func(text string, inReplyTo int64) { cb.recordReply(text, inReplyTo) },
		OnOpenAgent:  func(name string) { cb.record("open", name) },
		OnCloseAgent: func(name string) { cb.record("close", name) },
		OnCatchUp:    func() { cb.mu.Lock(); cb.catchUp++; cb.mu.Unlock() },
	})
	v.Update(snap)
	NewScreens(app).Show(v.Frame())
	roomRunAtSizeWH(t, app, sim, v.Frame(), w, h)
	return v, app, sim, cb
}

// roomStripped is the screen text without blanks: the simulation screen reports
// the trailing cell of every wide glyph as a blank, so a zh label only matches
// blank-free ("需 要 权 限").
func roomStripped(t *testing.T, app *opentui.App, sim tcell.SimulationScreen) string {
	t.Helper()
	return strings.ReplaceAll(uiText(t, app, sim), " ", "")
}

// roomWaitText waits until want shows on the screen (compared blank-free, so a
// zh label with wide glyphs matches) on two identical consecutive captures
// (the simulation screen can be read mid-blit) and returns the screen text.
func roomWaitText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, want string) string {
	t.Helper()
	want = strings.ReplaceAll(want, " ", "")
	deadline := time.Now().Add(3 * time.Second)
	var last, prev string
	for time.Now().Before(deadline) {
		last = uiText(t, app, sim)
		if last == prev && strings.Contains(strings.ReplaceAll(last, " ", ""), want) {
			return last
		}
		prev = last
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; screen:\n%s", want, last)
	return last
}

// roomWaitNoText waits until want is gone from the screen (blank-free) on two
// identical consecutive captures.
func roomWaitNoText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, unwanted string) string {
	t.Helper()
	unwanted = strings.ReplaceAll(unwanted, " ", "")
	deadline := time.Now().Add(3 * time.Second)
	var last, prev string
	for time.Now().Before(deadline) {
		last = uiText(t, app, sim)
		if last == prev && !strings.Contains(strings.ReplaceAll(last, " ", ""), unwanted) {
			return last
		}
		prev = last
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q to disappear; screen:\n%s", unwanted, last)
	return last
}

// roomWaitCellFg waits until the cell at (x, y) holds the rune in the colour.
func roomWaitCellFg(t *testing.T, sim tcell.SimulationScreen, x, y int, want rune, fg tcell.Color, desc string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r, c := roomCellColor(sim, x, y); r == want && c == fg {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	r, c := roomCellColor(sim, x, y)
	t.Fatalf("%s: cell (%d,%d) = %q fg %v, want %q fg %v", desc, x, y, r, c, want, fg)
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
		// Header: title, counts, right-aligned short key hint.
		"Room · 3 个代理", "◆ 1 工作中", "① 2 未读", "⚠ 1 待审批",
		"Tab 选 agent · enter 打开 · Alt+B board",
		// Stream: "name_role  text" (the host reads as "host").
		"room_host  welcome to the room",
		"human  @alpha please check the build",
		"alpha_dev  on it, running go test now",
		"beta_dev  @human can you review my PR?",
		// Sidebar blocks: status line with badges, tool, then the directory
		// name - no path, no model (owner report 2026-12-29).
		"● 工作中 0:12  alpha", "① 2", "go test ./...", "alpha", "host", "beta",
		// Status bar: guard meter and the full key hint.
		"guard ▮▮▮▮▯▯ 4/6", "Tab 选 agent · enter 打开 · x 关闭 · c 进度 · Alt+B board · Ctrl+P 命令 · Shift+Enter 换行",
	)

	// The Room host block comes first even though the roster lists it second.
	host, alpha := roomRowContaining(text, "room · host"), roomRowContaining(text, "● 工作中 0:12  alpha")
	if host < 0 || alpha < 0 || host >= alpha {
		t.Fatalf("room host block must come first: host row %d, alpha row %d:\n%s", host, alpha, text)
	}
	// Newest message last.
	welcome, beta := roomRowContaining(text, "welcome to the room"), roomRowContaining(text, "can you review my PR?")
	if welcome < 0 || beta < welcome {
		t.Fatalf("stream must render oldest first: welcome row %d, beta row %d:\n%s", welcome, beta, text)
	}
	// The header keeps the hint and the counts on one line at 120 cols.
	if head := strings.Split(text, "\n")[0]; !strings.Contains(head, "Alt+B board") || strings.Contains(head, "…") {
		t.Fatalf("header at 120 cols must show the counts and the hint: %q", head)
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
	// No mention strip while the composer is empty: the rule sits right above
	// the prompt.
	if prompt := roomRowContaining(text, "❯"); prompt != roomRowContaining(text, strings.Repeat("─", 20))+1 {
		t.Fatalf("the composer rule must sit right above the prompt:\n%s", text)
	}
}

// TestRoomViewHeaderKeepsCountsAt80Cols pins the header priority: the counts
// win, the hint is dropped when narrow, so "⚠ 1 approvals" is never the part
// that gets truncated.
func TestRoomViewHeaderKeepsCountsAt80Cols(t *testing.T) {
	v, app, sim, _ := newRoomViewAt(t, roomTestSnapshot(), 80, 25)
	text := waitText(t, app, sim, "AGENTS")
	head := strings.ReplaceAll(strings.Split(text, "\n")[0], " ", "")
	roomWantAll(t, head, "Room·3个代理", "◆1工作中", "①2未读", "⚠1待审批")
	if strings.Contains(head, "Alt+B") || strings.Contains(head, "…") {
		t.Fatalf("at 80 cols the hint must give way to the full counts: %q", head)
	}
	// The sidebar takes 35% of the width at this size (28 cells).
	if got := uiEval(t, app, func() int { return v.agents.Bounds.W }); got != 28 {
		t.Fatalf("sidebar width at 80 cols = %d, want 28", got)
	}
	// Wider, both fit again (and the sidebar gets its full 35%).
	v2, app2, sim2, _ := newRoomViewAt(t, roomTestSnapshot(), 100, 25)
	text2 := waitText(t, app2, sim2, "AGENTS")
	head2 := strings.ReplaceAll(strings.Split(text2, "\n")[0], " ", "")
	roomWantAll(t, head2, "⚠1待审批", "enter打开·Alt+Bboard")
	if strings.Contains(head2, "…") {
		t.Fatalf("at 100 cols nothing should truncate: %q", head2)
	}
	if got := uiEval(t, app2, func() int { return v2.agents.Bounds.W }); got != 35 {
		t.Fatalf("sidebar width at 100 cols = %d, want 35", got)
	}
}

// TestRoomViewSidebarWidthClamps pins the AGENTS column to 35% of the width
// clamped to [24, 40], so a 60-col terminal keeps a readable stream.
func TestRoomViewSidebarWidthClamps(t *testing.T) {
	for w, want := range map[int]int{40: 24, 60: 24, 80: 28, 100: 35, 120: 40, 200: 40} {
		if got := roomSidebarWidthFor(w); got != want {
			t.Errorf("roomSidebarWidthFor(%d) = %d, want %d", w, got, want)
		}
	}
	v, app, sim, _ := newRoomViewAt(t, roomTestSnapshot(), 60, 25)
	waitText(t, app, sim, "AGENTS")
	widths := uiEval(t, app, func() [2]int { return [2]int{v.agents.Bounds.W, v.stream.Node.Bounds.W} })
	if widths != [2]int{24, 36} {
		t.Fatalf("at 60 cols sidebar/stream widths = %v, want [24 36]", widths)
	}
	// The stream keeps 36 columns and the sidebar still reads (long names
	// truncate, the workspace line fits).
	roomWantAll(t, roomStripped(t, app, sim), "AGENTS", "host", "guard▮▮▮▮▯▯4/6", "welcome to the room")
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
	// x arms first; the second x closes.
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 room")
	sim.InjectKeyBytes([]byte("x"))
	waitForUI(t, app, "second x closes the selected agent", func() bool { return cb.has("close", "room") })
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
	y := roomRowContaining(text, "○ 空闲  beta")
	if y < 0 {
		t.Fatalf("beta block not rendered:\n%s", text)
	}
	clickCell(t, sim, roomSidebarInX+8, y)
	waitForUI(t, app, "click opens the clicked agent", func() bool {
		return cb.has("open", "beta") && v.SelectedAgent() == "beta"
	})
}

// TestRoomViewCloseArmsThenCloses pins the two-step close: the first x only
// shows the notice, any other key disarms, the second x on the same agent
// within the window closes it.
func TestRoomViewCloseArmsThenCloses(t *testing.T) {
	// The "Closed alpha" notice outlives the disarm; shorten it so the final
	// strip-height check sees the disarm alone.
	old := roomCloseDoneTTL
	roomCloseDoneTTL = 200 * time.Millisecond
	t.Cleanup(func() { roomCloseDoneTTL = old })
	v, app, sim, cb := newRoomView(t, roomTestSnapshot())
	waitText(t, app, sim, "AGENTS")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "agents list focused", func() bool { return app.Focused() == v.agents })

	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 room")
	if cb.has("close", "room") {
		t.Fatal("the first x must only arm the close")
	}
	// Any other key disarms: j moves the selection and drops the notice.
	sim.InjectKeyBytes([]byte("j"))
	waitForUI(t, app, "j moves to alpha and disarms", func() bool { return v.SelectedAgent() == "alpha" && v.armedName == "" })
	roomWaitNoText(t, app, sim, "再按")
	// x on the new selection arms afresh (it must not close alpha at once)...
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 alpha")
	sim.InjectKeyBytes([]byte("x"))
	waitForUI(t, app, "the second x closes alpha", func() bool { return cb.has("close", "alpha") })
	roomWaitNoText(t, app, sim, "再按")
	if cb.has("close", "room") {
		t.Fatal("room was never confirmed: it must not be closed")
	}
	// Typing in the composer also cancels a pending close (the list still
	// holds the focus, so x arms alpha again first).
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 alpha")
	sim.InjectKeyBytes([]byte("h"))
	waitForUI(t, app, "typing in the composer disarms", func() bool { return v.armedName == "" && v.composer.Value() == "h" })
	waitForUI(t, app, "the closed notice expired", func() bool { return v.closedName == "" })
	if got := uiEval(t, app, func() int { return v.stripH }); got != 0 {
		t.Fatalf("strip height after disarm = %d, want 0", got)
	}
}

// TestRoomViewCloseArmExpires pins the timeout: an armed close that is not
// confirmed within roomCloseArmTTL disarms itself, so a later x arms again
// instead of closing.
func TestRoomViewCloseArmExpires(t *testing.T) {
	old := roomCloseArmTTL
	roomCloseArmTTL = 300 * time.Millisecond
	t.Cleanup(func() { roomCloseArmTTL = old })
	v, app, sim, cb := newRoomView(t, roomTestSnapshot())
	waitText(t, app, sim, "AGENTS")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "agents list focused", func() bool { return app.Focused() == v.agents })
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 room")
	roomWaitNoText(t, app, sim, "再按")
	waitForUI(t, app, "the arm expired", func() bool { return v.armedName == "" })
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 room")
	if cb.has("close", "room") {
		t.Fatal("an x after the timeout must arm again, not close")
	}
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
	host, beta, alpha := roomRowContaining(text, "room · host"), roomRowContaining(text, "○ 空闲  beta"), roomRowContaining(text, "● 工作中 0:12  alpha")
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
	roomWantAll(t, strings.ReplaceAll(text, " ", ""), "AGENTS", "beta")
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
	// The strip sits between the main row and the composer, hidden by default.
	if v.strip.ParentNode != frame || v.strip.Style.Height != core.Px(0) {
		t.Fatalf("mention strip must be a hidden child of the frame: parent %v height %v", v.strip.ParentNode, v.strip.Style.Height)
	}
	NewScreens(app).Show(frame)
	roomRunAtSize(t, app, sim, frame)
	// A blank Room: title, empty AGENTS sidebar, placeholder. No guard meter:
	// the snapshot's GuardLimit is 0, the guard off (its default).
	roomWantAll(t, roomStripped(t, app, sim), "Room · 0 agents", "AGENTS")
	if roomStripped(t, app, sim) != "" && strings.Contains(roomStripped(t, app, sim), "guard") {
		t.Fatalf("the guard meter must not show with the guard off: %q", roomStripped(t, app, sim))
	}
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

// roomMentionSnapshot adds a "reviewer" agent so "@re" lists two matches:
// the Room host ("room") first, then reviewer.
func roomMentionSnapshot() RoomSnapshot {
	snap := roomTestSnapshot()
	snap.Agents = []AgentRow{snap.Agents[0], snap.Agents[1], {Name: "reviewer", Role: "dev", Status: peers.StatusIdle, Workspace: "/ws/reviewer"}, snap.Agents[2]}
	return snap
}

// TestRoomViewMentionStrip pins the visible @mention completion: the strip
// above the composer lists the matches with the selected one highlighted,
// ▲/▼ move the highlight, Enter completes (with a trailing space) instead of
// submitting, Esc closes the strip, Tab keeps cycling.
func TestRoomViewMentionStrip(t *testing.T) {
	v, app, sim, cb := newRoomView(t, roomMentionSnapshot())
	waitText(t, app, sim, "AGENTS")
	// Nothing is shown for plain text.
	sim.InjectKeyBytes([]byte("hey "))
	roomWaitText(t, app, sim, "hey")
	if text := uiText(t, app, sim); roomRowContaining(text, "Tab 切换") >= 0 {
		t.Fatalf("no mention strip for plain text:\n%s", text)
	}

	// "@re" matches reviewer (room does not): the strip lists it right above
	// the composer rule with the key hint, highlighted in the accent colour.
	sim.InjectKeyBytes([]byte("@re"))
	text := roomWaitText(t, app, sim, "Tab 切换 · Enter 补全 · Esc 关闭")
	strip, prompt := roomRowContaining(text, "Tab 切换"), roomRowContaining(text, "❯")
	if strip < 0 || prompt < 0 || strip != prompt-2 {
		t.Fatalf("the mention strip must sit right above the composer rule: strip row %d, prompt row %d:\n%s", strip, prompt, text)
	}
	line := strings.Split(text, "\n")[strip]
	roomWantAll(t, line, "@reviewer")
	if strings.Contains(line, "@room") || strings.Contains(line, "@alpha") {
		t.Fatalf("@re must list reviewer only: %q", line)
	}
	roomWaitCellFg(t, sim, strings.Index(line, "@reviewer"), strip, '@', tcell.PaletteColor(75), "the only match is highlighted")
	// Enter completes the highlighted mention with a trailing space instead
	// of submitting, and the strip goes away.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "Enter completes the mention", func() bool { return v.composer.Value() == "hey @reviewer " })
	if n := cb.says(); n != 0 {
		t.Fatalf("Enter completed a mention but OnSay fired %d time(s)", n)
	}
	roomWaitNoText(t, app, sim, "Tab 切换")

	// A bare "@" lists every candidate with the first one highlighted; ▼/▲
	// move the highlight (and write the name into the composer).
	sim.InjectKeyBytes([]byte("@"))
	text = roomWaitText(t, app, sim, "Tab 切换")
	line = strings.Split(text, "\n")[strip]
	roomWantAll(t, line, "@room", "@alpha", "@reviewer", "@beta", "@human", "@all")
	roomWaitCellFg(t, sim, strings.Index(line, "@room"), strip, '@', tcell.PaletteColor(75), "first candidate highlighted")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "▼ moves to alpha", func() bool { return v.composer.Value() == "hey @reviewer @alpha" })
	roomWaitCellFg(t, sim, strings.Index(line, "@alpha"), strip, '@', tcell.PaletteColor(75), "alpha highlighted after ▼")
	if r, fg := roomCellColor(sim, strings.Index(line, "@room"), strip); r != '@' || fg == tcell.PaletteColor(75) {
		t.Fatalf("room must lose the highlight after ▼: %q fg %v", r, fg)
	}
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "▼ moves to reviewer", func() bool { return v.composer.Value() == "hey @reviewer @reviewer" })
	sim.InjectKey(tcell.KeyUp, 0, 0)
	waitForUI(t, app, "▲ moves back to alpha", func() bool { return v.composer.Value() == "hey @reviewer @alpha" })

	// Esc closes the strip and keeps the text; Tab on the unchanged text
	// leaves the composer instead of completing.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	roomWaitNoText(t, app, sim, "Tab 切换")
	if got := uiEval(t, app, func() string { return v.composer.Value() }); got != "hey @reviewer @alpha" {
		t.Fatalf("Esc must keep the typed text, composer = %q", got)
	}
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab on a dismissed mention focuses the list", func() bool { return app.Focused() == v.agents })
	// Any edit reopens it: backspacing leaves "@alph", a fresh query.
	sim.InjectKey(tcell.KeyBacktab, 0, 0)
	waitForUI(t, app, "back to the composer", func() bool { return app.Focused() == v.composer.Node })
	sim.InjectKey(tcell.KeyBackspace, 0, 0)
	roomWaitText(t, app, sim, "Tab 切换")
	// Tab writes the highlighted match; with a single match it stays there
	// (TestRoomViewMentionCompletion pins the cycle through siblings).
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab completes the reopened query", func() bool { return v.composer.Value() == "hey @reviewer @alpha" })
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab on a single match keeps it", func() bool { return v.composer.Value() == "hey @reviewer @alpha" })
	// Enter on the completed mention still completes (trailing space)...
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "Enter completes the cycled mention", func() bool { return v.composer.Value() == "hey @reviewer @alpha " })
	// ...and the next Enter, with no mention open, submits the text.
	roomWaitNoText(t, app, sim, "Tab 切换")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "Enter submits the completed text", func() bool { return cb.has("say", "hey @reviewer @alpha") })
}

// TestRoomViewMentionCandidates pins the pure helpers: the "@" must sit at a
// word start and end the text; the candidates are the agents (host first),
// then "human" and "all", prefix-matched case-insensitively.
func TestRoomViewMentionCandidates(t *testing.T) {
	for text, want := range map[string]int{"@al": 0, "hi @AL": 3, "hi @": 3, "mail@example.com": -1, "@a b": -1, "a@b": -1, "@a\n": -1, "": -1} {
		if at, ok := roomMentionAt(text); ok != (want >= 0) || (ok && at != want) {
			t.Errorf("roomMentionAt(%q) = %d,%v; want at %d", text, at, ok, want)
		}
	}
	v := &RoomView{agentsRows: []AgentRow{{Name: "room", IsRoom: true}, {Name: "alpha"}, {Name: "beta"}}}
	got := v.mentionCandidates("")
	if strings.Join(got, ",") != "room,alpha,beta,human,all" {
		t.Errorf("candidates for an empty prefix = %v", got)
	}
	if got := v.mentionCandidates("AL"); strings.Join(got, ",") != "alpha,all" {
		t.Errorf("candidates for AL = %v (prefix match must be case-insensitive)", got)
	}
	if got := v.mentionCandidates("zzz"); len(got) != 0 {
		t.Errorf("candidates for zzz = %v, want none", got)
	}
}

// Owner report 2027-01-01: the "@" completion only hit name prefixes, so
// "lanchat" found neither "ggcode-lanchat" nor "lan-chat-from-..." unless typed
// from the first letter. Any substring or subsequence now hits,
// case-insensitively, ranked prefix > substring > subsequence and in roster
// order within a rank; the prefix behaviour above is unchanged.
func TestRoomViewMentionFuzzyRanking(t *testing.T) {
	v := &RoomView{agentsRows: []AgentRow{
		{Name: "room", IsRoom: true},
		{Name: "lan-chat-from-burrow_dev_agent-i"},
		{Name: "ggcode-lanchat"},
		{Name: "lan-chat-from-turbopanda_develop"},
		{Name: "vc_dev_agent"},
		{Name: "dev-vc"},
		{Name: "lvc"},
	}}
	// The substring match outranks the two subsequence matches; the ties
	// keep the roster order.
	if got := v.mentionCandidates("lanchat"); strings.Join(got, ",") != "ggcode-lanchat,lan-chat-from-burrow_dev_agent-i,lan-chat-from-turbopanda_develop" {
		t.Errorf("lanchat = %v", got)
	}
	// Prefix, then substring, then subsequence - whatever the roster order.
	if got := v.mentionCandidates("VC"); strings.Join(got, ",") != "vc_dev_agent,dev-vc,lvc" {
		t.Errorf("VC = %v (prefix, substring, subsequence)", got)
	}
	// Separator characters are literal: "-" and "_" match only as typed.
	if got := v.mentionCandidates("n-ch"); strings.Join(got, ",") != "lan-chat-from-burrow_dev_agent-i,lan-chat-from-turbopanda_develop" {
		t.Errorf("n-ch = %v", got)
	}
	if got := v.mentionCandidates("v_d"); strings.Join(got, ",") != "vc_dev_agent" {
		t.Errorf("v_d = %v (a subsequence across the underscore)", got)
	}
	w := &RoomView{agentsRows: []AgentRow{{Name: "windows&linux"}}}
	if got := w.mentionCandidates("&LI"); strings.Join(got, ",") != "windows&linux" {
		t.Errorf("&LI = %v (an ampersand is an ordinary character)", got)
	}
	// Typing on narrows a list built for a shorter text by the same rule and
	// keeps the highlight among the survivors.
	kept, idx := narrowMentionMatches([]string{"ggcode-lanchat", "lan-chat-from-burrow_dev_agent-i", "lan-chat-from-turbopanda_develop"}, "turbopanda", 0)
	if strings.Join(kept, ",") != "lan-chat-from-turbopanda_develop" || idx != 0 {
		t.Errorf("narrowed = %v at %d (a dropped highlight lands on the first survivor)", kept, idx)
	}
	kept, idx = narrowMentionMatches([]string{"vc_dev_agent", "dev-vc", "lvc"}, "vc", 2)
	if strings.Join(kept, ",") != "vc_dev_agent,dev-vc,lvc" || idx != 2 {
		t.Errorf("a still-matching highlight must keep its place: %v at %d", kept, idx)
	}
}

// TestRoomViewWorkingRowShowsThinking pins the sidebar's second line: a
// working agent without a current tool reads "thinking…", an idle one keeps
// the last-task placeholder, and the host's elapsed clock renders as given.
func TestRoomViewWorkingRowShowsThinking(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Agents[0].Tool = ""
	snap.Agents[0].Elapsed = "12:34"
	_, app, sim, _ := newRoomView(t, snap)
	text := waitText(t, app, sim, "AGENTS")
	alpha := roomRowContaining(text, "工作中 12:34  alpha")
	host := roomRowContaining(text, "room · host")
	if alpha < 1 || host < 1 {
		t.Fatalf("agent blocks not rendered:\n%s", text)
	}
	if line := strings.ReplaceAll(strings.Split(text, "\n")[alpha+1], " ", ""); !strings.Contains(line, "thinking…") || strings.Contains(line, "lasttask") {
		t.Fatalf("a working agent without a tool must show thinking…, got %q", line)
	}
	if line := strings.ReplaceAll(strings.Split(text, "\n")[host-1], " ", ""); strings.Contains(line, "thinking") {
		t.Fatalf("an idle agent has no thinking placeholder, got %q", line)
	}
	roomWantAll(t, strings.ReplaceAll(text, " ", ""), "● 工作中 12:34  alpha")
}

// TestRoomViewPageKeysScrollStream pins PgUp/PgDn on the stream once it has
// more rows than fit: PgUp pages toward the oldest rows, PgDn back down.
func TestRoomViewPageKeysScrollStream(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = make([]RoomRow, 40)
	for i := range snap.Messages {
		snap.Messages[i] = RoomRow{From: "room", Text: fmt.Sprintf("line %02d", i), Kind: peers.KindNotice}
	}
	v, app, sim, _ := newRoomView(t, snap)
	text := waitText(t, app, sim, "line 39")
	if roomRowContaining(text, "line 00") >= 0 {
		t.Fatalf("the oldest rows must be scrolled out at the bottom:\n%s", text)
	}
	first := uiEval(t, app, func() int {
		idx := v.stream.VisibleIndices()
		if len(idx) == 0 {
			return -1
		}
		return idx[0]
	})
	if first <= 0 {
		t.Fatalf("stream must start at the bottom with a 40-row history, first visible = %d", first)
	}
	sim.InjectKey(tcell.KeyPgUp, 0, 0)
	waitForUI(t, app, "PgUp scrolls the stream up", func() bool {
		idx := v.stream.VisibleIndices()
		return len(idx) > 0 && idx[0] < first
	})
	text = roomWaitText(t, app, sim, "line 00")
	if roomRowContaining(text, "line 39") >= 0 {
		t.Fatalf("PgUp must leave the newest rows out of view:\n%s", text)
	}
	sim.InjectKey(tcell.KeyPgDn, 0, 0)
	roomWaitText(t, app, sim, "line 39")
	if roomRowContaining(uiText(t, app, sim), "line 00") >= 0 {
		t.Fatalf("PgDn must scroll back toward the newest rows")
	}
	// The composer keeps the focus and the typed text throughout.
	if got := uiEval(t, app, func() bool { return app.Focused() == v.composer.Node }); !got {
		t.Fatal("paging the stream must not move the focus")
	}
}

// TestRoomViewReplyThreading pins reply rows: "↳ " before the text when
// InReplyTo is set, the raw "[reply_to=N]" token stripped from the rendering
// while the model text keeps it.
func TestRoomViewReplyThreading(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = []RoomRow{
		{From: "human", Text: "please check the build,\nthen the tests", Kind: peers.KindPost},
		{From: "alpha", Text: "[reply_to=1] on it,\nrunning go test now", Kind: peers.KindPost, InReplyTo: 1},
		{From: "beta", Text: "[reply_to=1] plain token, no threading field", Kind: peers.KindPost},
		{From: "room", Text: "not a reply", Kind: peers.KindNotice},
	}
	v, app, sim, _ := newRoomView(t, snap)
	text := waitText(t, app, sim, "AGENTS")
	got := strings.ReplaceAll(text, " ", "")
	// A seat row renders as markdown (room_view_markdown.go): its reply keeps
	// the ↳ arrow, and the single newline inside the paragraph is joined the
	// way the transcript renders it. A newline inside the human's plain row
	// still breaks the line: the second line starts at the text column (room
	// view audit 2026-12-28: rows wrap instead of being cut to one line).
	roomWantAll(t, got,
		"alpha_dev↳onit,runninggotestnow",
		"beta_dev↳plaintoken,nothreadingfield",
		"humanpleasecheckthebuild,",
		"thenthetests",
		"room_hostnotareply",
	)
	if strings.Contains(got, "reply_to") {
		t.Fatalf("the raw reply token must not render:\n%s", text)
	}
	y := roomRowContaining(text, "↳ on it,")
	line := strings.Split(text, "\n")[y]
	if r, _ := roomCellColor(sim, strings.Index(line, "↳"), y); r != '↳' {
		t.Fatalf("reply row must start with ↳, got %q:\n%s", r, text)
	}
	if !strings.Contains(roomStreamLine(t, v, app, text, y), "↳ on it, running go test now") {
		t.Fatalf("the seat's reply paragraph must render joined on its row:\n%s", text)
	}
	lines := strings.Split(text, "\n")
	h := roomRowContaining(text, "please check the build,")
	if h < 0 || h+1 >= len(lines) {
		t.Fatalf("the human's two-line row must continue on the next row:\n%s", text)
	}
	trimmed := strings.TrimLeft(lines[h+1], " ")
	if !strings.HasPrefix(trimmed, "then the tests") || len(trimmed) == len(lines[h+1]) {
		t.Fatalf("the continuation line must sit at the text column:\n%s", text)
	}
	// The model text is untouched.
	if v.snap.Messages[1].Text != "[reply_to=1] on it,\nrunning go test now" {
		t.Fatalf("Update must keep the message text verbatim, got %q", v.snap.Messages[1].Text)
	}
	// The pure helpers: arrow from InReplyTo, from the token, never for a plain
	// row; and a seat row's markdown text keeps the arrow off a block's first
	// line (a reply that opens with a list or a fence still opens as written).
	for _, tc := range []struct {
		row  RoomRow
		want string
	}{
		{RoomRow{Text: "plain"}, "plain"},
		{RoomRow{Text: "plain", InReplyTo: 7}, "↳ plain"},
		{RoomRow{Text: "a [reply_to=3]  b"}, "↳ a b"},
		{RoomRow{Text: "[reply_to=3] x", InReplyTo: 3}, "↳ x"},
	} {
		if got := messageText(tc.row); got != tc.want {
			t.Errorf("messageText(%q) = %q, want %q", tc.row.Text, got, tc.want)
		}
	}
	for _, tc := range []struct {
		text    string
		inReply int64
		want    string
	}{
		{"plain", 0, "plain"},
		{"on it,\nrunning", 1, "↳ on it,\nrunning"},
		{"- a\n- b", 1, "↳\n- a\n- b"},
		{"```go\nx()\n```", 1, "↳\n```go\nx()\n```"},
	} {
		row := RoomRow{Text: tc.text, InReplyTo: tc.inReply}
		if got := roomMarkdownText(row); got != tc.want {
			t.Errorf("roomMarkdownText(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// TestRoomViewTrLocalizesStrings pins RoomViewOptions.Tr: every fixed string
// the view draws (placeholder, hints, the status words, the thinking
// placeholder, the arm notice) goes through it, and nil keeps the English keys.
func TestRoomViewTrLocalizesStrings(t *testing.T) {
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	seen := map[string]bool{}
	v := NewRoomView(RoomViewOptions{
		App: app,
		Tr: func(s string) string {
			seen[s] = true
			return "«" + s + "»"
		},
		OnSay: func(string) {},
	})
	snap := roomTestSnapshot()
	snap.Agents[0].Tool = "" // alpha working: the thinking placeholder shows
	v.Update(snap)
	NewScreens(app).Show(v.Frame())
	roomRunAtSize(t, app, sim, v.Frame())
	text := roomStripped(t, app, sim)
	roomWantAll(t, text,
		"«PosttotheRoom(@agentnamesone;otherwisetheroomhosttakesit)…»",
		"«Tabagent·enteropen·Alt+Bboard»",
		"«Tabagent·enteropen·xclose·ccatchup",
		"«thinking…»",
		"«working»0:12alpha",
		"«idle»«room·host»",
		// The header counts are composed per counter, each through Tr.
		"«·3agents»«·◆1working»«·①2unread»«·⚠1approvals»",
	)
	for _, key := range []string{roomComposerPlaceholder, roomHeaderHint, roomStatusHint, roomThinkingPlaceholder, roomBackToBottomLabel,
		" · %d agents", " · ◆ %d working", " · ① %d unread", " · ⚠ %d approvals"} {
		if !seen[key] {
			t.Errorf("fixed string %q never went through Tr", key)
		}
	}
	if !seen["working"] || !seen["idle"] {
		t.Errorf("the status words must go through Tr too: seen=%v", seen)
	}
	// The strip strings too: the mention hint and the close-arm notice.
	sim.InjectKeyBytes([]byte("@al"))
	roomWaitText(t, app, sim, "«Tab switch · Enter complete · Esc close»")
	roomWantAll(t, roomStripped(t, app, sim), "@alpha", "@all")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	roomWaitNoText(t, app, sim, "Tab switch")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "agents list focused", func() bool { return app.Focused() == v.agents })
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "«Press x again to close room»")
	if got := v.trf(roomCloseArmNotice, "room"); got != "«Press x again to close room»" {
		t.Fatalf("trf = %q", got)
	}
	// nil Tr keeps the English keys.
	bare := NewRoomView(RoomViewOptions{})
	if bare.tr(roomHeaderHint) != roomHeaderHint {
		t.Fatal("a nil Tr must be the identity")
	}
}

// TestRoomViewEnglishRenderHasNoCJK pins the owner's i18n question
// (2026-12-29): with the "en" catalog the Room screen carries no Chinese;
// every fixed string is an English key the other catalogs translate.
func TestRoomViewEnglishRenderHasNoCJK(t *testing.T) {
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:   app,
		Tr:    func(text string) string { return trUILang("en", text) },
		OnSay: func(string) {},
	})
	v.Update(roomTestSnapshot())
	NewScreens(app).Show(v.Frame())
	roomRunAtSize(t, app, sim, v.Frame())
	text := roomStripped(t, app, sim)
	if i := strings.IndexFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }); i >= 0 {
		t.Fatalf("Chinese on the English Room screen at %d: %q", i, text[max(0, i-40):min(len(text), i+40)])
	}
	roomWantAll(t, text,
		"PosttotheRoom(@agentnamesone",
		"Tabagent·enteropen·Alt+Bboard",
		"·3agents·◆1working·①2unread·⚠1approvals",
		"●working0:12alpha",
	)
}

// TestRoomViewZhCatalogMatchesTheOldScreen pins that the zh catalog carries
// the strings the Room showed before the keys turned English: the zh user
// sees no change from the i18n work.
func TestRoomViewZhCatalogMatchesTheOldScreen(t *testing.T) {
	for key, want := range map[string]string{
		roomComposerPlaceholder: "发到 Room（@agent 点名，不 @ 交给 room 主持人）…",
		roomHeaderHint:          "Tab 选 agent · enter 打开 · Alt+B board",
		roomMentionHint:         "Tab 切换 · Enter 补全 · Esc 关闭",
		roomCloseArmNotice:      "再按 x 关闭 %s",
		roomGuardTrippedText:    "guard: 需要人类输入 — /continue",
		roomBackToBottomLabel:   "↓ 回到底部",
		" · %d agents":          " · %d 个代理",
		" · ◆ %d working":       " · ◆ %d 工作中",
		" · ① %d unread":        " · ① %d 未读",
		" · ⚠ %d approvals":     " · ⚠ %d 待审批",
	} {
		if got := trUILang("zh", key); got != want {
			t.Errorf("zh(%q) = %q, want %q", key, got, want)
		}
	}
}

// TestRoomViewUnavailableRowShowsReason pins that a failed or unavailable
// agent says why (the human must see why a restore failed), and that an idle
// agent without a tool has no placeholder line.
func TestRoomViewUnavailableRowShowsReason(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = nil
	snap.Agents = []AgentRow{
		{Name: "room", Role: "room", Status: peers.StatusIdle, Workspace: "/ws/host", IsRoom: true},
		{Name: "test", Role: "main", Status: peers.StatusUnavailable, Reason: "session \"x\" not found", Workspace: "/ws/host/.ggcode/worktrees/test"},
		{Name: "beta", Role: "main", Status: peers.StatusIdle, Workspace: "/ws/beta"},
	}
	_, app, sim, _ := newRoomView(t, snap)
	text := waitText(t, app, sim, "AGENTS")
	// tcell pads each wide cell, so the zh word only matches unspaced.
	for _, want := range []string{"不可用", "test", "session\"x\"notfound"} {
		if !strings.Contains(strings.ReplaceAll(text, " ", ""), want) {
			t.Fatalf("the unavailable row must show %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "last task") {
		t.Fatalf("no placeholder line for an idle agent without a tool:\n%s", text)
	}
}

// An agent's third line is the directory's name only - the path and the
// model are gone (owner report 2026-12-29: the row read
// "./.ggcode/worktrees/dev · default mo…" on a 29-agent list).
func TestRoomAgentsRowShowsTheDirectoryNameOnly(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Agents = []AgentRow{{Name: "dev", Role: "main", Status: peers.StatusIdle, Model: "default model", Workspace: "./.ggcode/worktrees/dev"}}
	_, app, sim, _ := newRoomView(t, snap)
	text := waitText(t, app, sim, "AGENTS")
	row := roomRowContaining(text, "○ 空闲  dev")
	if row < 0 {
		t.Fatalf("dev block not rendered:\n%s", text)
	}
	line := strings.Split(text, "\n")[row+2]
	line = strings.TrimSpace(line[strings.LastIndex(line, "▌")+len("▌"):])
	if line != "dev" {
		t.Fatalf("third line must be the directory name only, got %q:\n%s", line, text)
	}
	if strings.Contains(text, "worktrees") || strings.Contains(text, "default model") {
		t.Fatalf("no path and no model on the workspace line:\n%s", text)
	}
	// The directory name carries its own colour (the path colour), unlike
	// the status line above it (owner report 2026-12-29: "workspace的字体用不同的颜色显示").
	// The cell right after the sidebar's "▌" on the workspace line.
	w, _ := sim.Size()
	x := strings.LastIndex(strings.Split(text, "\n")[row+2], "▌") + 1
	if x <= 0 || x >= w {
		t.Fatalf("no sidebar cell on the workspace line:\n%s", text)
	}
	_, _, wsStyle, _ := sim.GetContent(x, row+2)
	fg, _, _ := wsStyle.Decompose()
	nameRow := strings.Split(text, "\n")[row]
	nx := strings.LastIndex(nameRow, "▌") + 1
	_, _, nameStyle, _ := sim.GetContent(nx, row)
	nameFg, _, _ := nameStyle.Decompose()
	if fg == tcell.ColorDefault || fg == nameFg {
		t.Fatalf("the workspace line must have a colour of its own: fg=%v (status line fg=%v)\n%s", fg, nameFg, text)
	}
	home := util.HomeDir()
	for ws, want := range map[string]string{"": "", home: "~", home + "/": "~", "./.ggcode/worktrees/dev": "dev", "/Volumes/new/ggai/ggcode": "ggcode", "/Volumes/new/ggai/ggcode/.ggcode/worktrees/peer-agents-spec": "peer-agents-spec", " ": ""} {
		if ws == "" && home == "" {
			continue
		}
		if got := workspaceName(ws); got != want {
			t.Fatalf("workspaceName(%q) = %q, want %q", ws, got, want)
		}
	}
	if wd, err := os.Getwd(); err == nil && workspaceName(".") != filepath.Base(wd) || workspaceName("./") != filepath.Base(wd) {
		t.Fatalf("workspaceName(\".\") = %q, want the process directory %q", workspaceName("."), filepath.Base(wd))
	}
	if home != "" && workspaceName(home) != "~" {
		t.Fatalf("workspaceName(home %q) = %q, want ~", home, workspaceName(home))
	}
}

// A long name is never cut while the status word could go: the glyph and the
// clock already say working (screen audit 2026-12-29, primary area).
func TestRoomAgentsRowKeepsTheNameOverTheStatusWord(t *testing.T) {
	snap := roomTestSnapshot()
	// 19 columns: it fits in the 36-column block only without the status
	// word (with it the name had 15).
	snap.Agents = []AgentRow{{Name: "frontend-reviewer-2", Role: "main", Status: peers.StatusWorking, Elapsed: "12:34", Unread: 3, Model: "glm-5.3", Workspace: "."}}
	_, app, sim, _ := newRoomView(t, snap)
	text := waitText(t, app, sim, "AGENTS")
	row := roomRowContaining(text, "frontend-reviewer-2")
	if row < 0 {
		t.Fatalf("the full name must render:\n%s", text)
	}
	line := strings.Split(text, "\n")[row]
	// tcell pads wide cells, so the zh status word is matched unspaced.
	if flat := strings.ReplaceAll(line, " ", ""); strings.Contains(flat, "工作中") || !strings.Contains(line, "12:34") || !strings.Contains(line, "①3") {
		t.Fatalf("status word must go before the name, clock and badge stay: %q", strings.TrimSpace(line))
	}
	// A name that fits keeps the status word (the common case).
	snap.Agents = []AgentRow{{Name: "dev", Role: "main", Status: peers.StatusWorking, Elapsed: "0:12", Model: "glm-5.3", Workspace: "."}}
	_, app, sim, _ = newRoomView(t, snap)
	text = waitText(t, app, sim, "AGENTS")
	row = roomRowContaining(text, "0:12")
	if row < 0 {
		t.Fatalf("a short name keeps its status word:\n%s", text)
	}
	if flat := strings.ReplaceAll(strings.Split(text, "\n")[row], " ", ""); !strings.Contains(flat, "工作中0:12dev") {
		t.Fatalf("a short name keeps its status word: %q", flat)
	}
}

// The + at the right end of the AGENTS title row and Alt+N open the
// add-agents picker (the owner's "the user only clicks" entry).
func TestRoomViewPlusAndAltNOpenAddAgents(t *testing.T) {
	var mu sync.Mutex
	opened := 0
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewRoomView(RoomViewOptions{
		App:         app,
		Tr:          func(text string) string { return trUILang("en", text) },
		OnAddAgents: func() { mu.Lock(); opened++; mu.Unlock() },
	})
	v.Update(roomTestSnapshot())
	NewScreens(app).Show(v.Frame())
	roomRunAtSizeWH(t, app, sim, v.Frame(), 120, 30)
	waitText(t, app, sim, "AGENTS")
	// The + sits at the title row's right end inside the AGENTS column.
	plus := uiEval(t, app, func() core.Rect {
		inner := v.agents.Bounds.Inset(v.agents.Style.Padding)
		return core.Rect{X: inner.Right() - 1, Y: inner.Y, W: 1, H: 1}
	})
	x, y := plus.X, plus.Y
	if got := uiText(t, app, sim); !strings.Contains(strings.Split(got, "\n")[y], "+") {
		t.Fatalf("the AGENTS title row must carry the +:\n%s", got)
	}
	clickCell(t, sim, x, y)
	waitForPick(t, 3*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return opened == 1 })
	sim.InjectKey(tcell.KeyRune, 'n', tcell.ModAlt)
	waitForPick(t, 3*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return opened == 2 })
	// Without the hook there is no + to click: the Room of a host that
	// does not wire the picker looks as before.
	v2, app2, sim2 := func() (*RoomView, *opentui.App, tcell.SimulationScreen) {
		sim2 := newSim(t, 120, 30)
		app2 := opentui.New(opentui.Options{Screen: sim2, Mouse: true})
		v2 := NewRoomView(RoomViewOptions{App: app2})
		v2.Update(roomTestSnapshot())
		NewScreens(app2).Show(v2.Frame())
		roomRunAtSizeWH(t, app2, sim2, v2.Frame(), 120, 30)
		return v2, app2, sim2
	}()
	_ = v2
	waitText(t, app2, sim2, "AGENTS")
	if row := strings.Split(uiText(t, app2, sim2), "\n")[y]; strings.Contains(row, "+") {
		t.Fatalf("without the hook the title row must not offer the +: %q", row)
	}
}

// Owner report 2026-12-29 (31 agents): the AGENTS list could not be scrolled
// with the mouse and its blocks were packed without a gap ("根本看不清哪个
// 是哪个"). The wheel scrolls the list, a thumb marks the window, a blank line
// separates agents, and a moved selection still scrolls into view.
func TestRoomViewAgentsListScrollsAndSeparatesBlocks(t *testing.T) {
	snap := roomTestSnapshot()
	agents := []AgentRow{{Name: "room", Role: peers.RoleRoom, Status: peers.StatusIdle, Workspace: "/ws/host", IsRoom: true}}
	for i := 1; i <= 30; i++ {
		agents = append(agents, AgentRow{Name: fmt.Sprintf("dev-%02d", i), Role: "dev", Status: peers.StatusIdle, Workspace: fmt.Sprintf("/ws/dev-%02d", i)})
	}
	snap.Agents = agents
	v, app, sim, _ := newRoomViewAt(t, snap, roomTestW, roomTestH)
	// A roster this large collapses to its essential rows by default (owner
	// report 2027-01-02); this pin describes the expanded list.
	uiEval(t, app, func() bool { v.SetAgentsExpanded(true); return true })
	text := waitText(t, app, sim, "dev-01")
	for _, gone := range []string{"dev-08", "dev-20", "dev-30"} {
		if roomRowContaining(text, gone) >= 0 {
			t.Fatalf("%s must be below the fold:\n%s", gone, text)
		}
	}
	// Three text lines and a blank gap between two agents.
	y1, y2 := roomRowContaining(text, "○ 空闲  dev-01"), roomRowContaining(text, "○ 空闲  dev-02")
	if y1 < 0 || y2 != y1+4 {
		t.Fatalf("blocks must be three lines and a gap: %d -> %d\n%s", y1, y2, text)
	}
	if gap := strings.Split(text, "\n")[y1+3]; strings.Contains(gap[roomSidebarX:], "▌") || strings.ContainsAny(gap[roomSidebarX:], "●○") {
		t.Fatalf("the line between two agents must be blank in the sidebar: %q\n%s", gap, text)
	}

	// The wheel scrolls the list without moving the selection; the thumb shows.
	selBefore := roomWindowOf(t, app, v).sel
	x, y := roomSidebarInX+8, roomRowContaining(text, "○ 空闲  dev-03")
	sim.InjectMouse(x, y, tcell.WheelDown, 0)
	text = waitText(t, app, sim, "dev-07")
	if roomRowContaining(text, "room · host") >= 0 {
		t.Fatalf("one wheel notch must move the window down:\n%s", text)
	}
	if !strings.Contains(text, "┃") {
		t.Fatalf("the thumb must mark the window:\n%s", text)
	}
	if w := roomWindowOf(t, app, v); w.sel != selBefore || w.top != 2 {
		t.Fatalf("the wheel must not move the selection: sel=%q top=%d", w.sel, w.top)
	}
	sim.InjectMouse(x, y, tcell.WheelUp, 0)
	text = waitText(t, app, sim, "room · host")
	if w := roomWindowOf(t, app, v); w.top != 0 {
		t.Fatalf("wheel up must return to the top: top=%d", w.top)
	}

	// A moved selection still scrolls into view after the wheel.
	sim.InjectMouse(x, y, tcell.WheelDown, 0)
	waitForUI(t, app, "window scrolled", func() bool { return v.top == 2 })
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab focuses the agents list", func() bool { return app.Focused() == v.agents })
	time.Sleep(150 * time.Millisecond) // the focus change settles before the keys
	for i := 0; i < 20; i++ {
		sim.InjectKey(tcell.KeyDown, 0, 0)
		time.Sleep(5 * time.Millisecond)
	}
	// The room host is selected to start with: twenty Downs land on dev-20.
	waitForUI(t, app, "selection moved down", func() bool { return v.SelectedAgent() == "dev-20" })
	text = uiText(t, app, sim)
	if roomRowContaining(text, "○ 空闲  dev-20") < 0 {
		t.Fatalf("dev-20 must be in view after the selection moved to it:\n%s", text)
	}
	if w := roomWindowOf(t, app, v); roomRowContaining(text, "room · host") >= 0 || w.top <= 2 {
		t.Fatalf("the window must follow the selection: top=%d\n%s", w.top, text)
	}
}

// roomWindow is the AGENTS list's window state, read on the UI thread: the
// renderer writes it (agentWindow), so the test goroutine must not touch it.
type roomWindow struct {
	sel, topName, nextName string
	top, vis               int
	// selIdx is the selected block's index into the drawn rows (-1 hidden).
	selIdx int
}

func roomWindowOf(t *testing.T, app *opentui.App, v *RoomView) roomWindow {
	t.Helper()
	return uiEval(t, app, func() roomWindow {
		w := roomWindow{sel: v.SelectedAgent(), top: v.top, vis: v.agentsVis, selIdx: roomRowIndex(v.agentsRows, v.SelectedAgent())}
		if v.top >= 0 && v.top < len(v.agentsRows) {
			w.topName = v.agentsRows[v.top].Name
		}
		if v.top+1 < len(v.agentsRows) {
			w.nextName = v.agentsRows[v.top+1].Name
		}
		return w
	})
}

// roomApplySnapshot applies a snapshot on the UI thread, as the host does
// (roomUpdate in room_back_to_bottom_test.go also waits for stream rows, which
// the window pins' snapshots do not carry).
func roomApplySnapshot(t *testing.T, app *opentui.App, v *RoomView, snap RoomSnapshot) {
	t.Helper()
	uiEval(t, app, func() bool { v.Update(snap); return true })
}

// Owner report 2027-01-01 (30+ seats working): every roster refresh scrolled
// the AGENTS list back to the top, so the list could not be scrolled and the
// keyboard selection was sent back with it. The window is pinned to the block
// at its top edge across refreshes: a status change keeps the same block on
// top, a seat inserted above it does not displace it, the seat's neighbour
// takes the pin when it leaves, and a selection in view stays in view.
func TestRoomViewAgentsWindowPinnedAcrossRefreshes(t *testing.T) {
	snap := roomTestSnapshot()
	agents := []AgentRow{{Name: "room", Role: peers.RoleRoom, Status: peers.StatusIdle, Workspace: "/ws/host", IsRoom: true}}
	for i := 1; i <= 30; i++ {
		agents = append(agents, AgentRow{Name: fmt.Sprintf("dev-%02d", i), Role: "dev", Status: peers.StatusIdle, Workspace: fmt.Sprintf("/ws/dev-%02d", i)})
	}
	snap.Agents = agents
	v, app, sim, _ := newRoomViewAt(t, snap, roomTestW, roomTestH)
	// Expanded: the window pin is the full roster's (the collapsed list shows
	// only the essential rows, pinned by TestRoomViewAgentsListCollapses).
	uiEval(t, app, func() bool { v.SetAgentsExpanded(true); return true })
	text := waitText(t, app, sim, "dev-01")
	x, y := roomSidebarInX+8, roomRowContaining(text, "○ 空闲  dev-03")
	sim.InjectMouse(x, y, tcell.WheelDown, 0)
	waitForUI(t, app, "window scrolled", func() bool { return v.top == 2 })
	w := roomWindowOf(t, app, v)
	topName, sel := w.topName, w.sel
	if topName == "room" || w.top == 0 {
		t.Fatalf("the test needs a scrolled window: top=%d %q", w.top, topName)
	}

	// N status-only refreshes keep the pinned block on top and the selection.
	for n := 0; n < 5; n++ {
		refreshed := snap
		refreshed.Agents = append([]AgentRow(nil), agents...)
		for i := range refreshed.Agents {
			if i%2 == n%2 {
				refreshed.Agents[i].Status = peers.StatusWorking
			} else {
				refreshed.Agents[i].Status = peers.StatusIdle
			}
		}
		roomApplySnapshot(t, app, v, refreshed)
		if w := roomWindowOf(t, app, v); w.topName != topName || w.sel != sel {
			t.Fatalf("refresh %d moved the window: top=%d %q (want %q), sel=%q (want %q)", n, w.top, w.topName, topName, w.sel, sel)
		}
	}

	// A seat joined above the pin: the same seat stays on top (its index moved).
	joined := append([]AgentRow(nil), agents...)
	joined = append(joined[:1], append([]AgentRow{{Name: "newcomer", Role: "dev", Status: peers.StatusIdle, Workspace: "/ws/new"}}, joined[1:]...)...)
	roomApplySnapshot(t, app, v, func() RoomSnapshot { s := snap; s.Agents = joined; return s }())
	if w := roomWindowOf(t, app, v); w.topName != topName || w.top != 3 {
		t.Fatalf("a seat joining above the pin must not displace it: top=%d %q (want %q at 3)", w.top, w.topName, topName)
	}

	// The pinned seat left: its neighbour (the next block in the old list)
	// takes the pin; the window does not jump back to the top.
	next := roomWindowOf(t, app, v).nextName
	left := make([]AgentRow, 0, len(joined)-1)
	for _, a := range joined {
		if a.Name != topName {
			left = append(left, a)
		}
	}
	roomApplySnapshot(t, app, v, func() RoomSnapshot { s := snap; s.Agents = left; return s }())
	if w := roomWindowOf(t, app, v); w.top == 0 || w.topName != next {
		t.Fatalf("the neighbour must take the pin: top=%d %q (want %q)", w.top, w.topName, next)
	}

	// A keyboard-moved selection stays put and in view across a refresh.
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab focuses the agents list", func() bool { return app.Focused() == v.agents })
	time.Sleep(150 * time.Millisecond)
	for i := 0; i < 6; i++ {
		sim.InjectKey(tcell.KeyDown, 0, 0)
		time.Sleep(5 * time.Millisecond)
	}
	waitForUI(t, app, "selection moved", func() bool { return v.SelectedAgent() != "room" })
	w = roomWindowOf(t, app, v)
	sel, topName = w.sel, w.topName
	statusChanged := snap
	statusChanged.Agents = append([]AgentRow(nil), left...)
	for i := range statusChanged.Agents {
		statusChanged.Agents[i].Status = peers.StatusWorking
	}
	roomApplySnapshot(t, app, v, statusChanged)
	w = roomWindowOf(t, app, v)
	if w.sel != sel || w.topName != topName {
		t.Fatalf("a refresh must not move a keyboard selection: sel=%q (want %q), top block %q (want %q)", w.sel, sel, w.topName, topName)
	}
	if w.selIdx < w.top || w.selIdx >= w.top+max(w.vis, 1) {
		t.Fatalf("the selection must stay in view: sel index %d, window %d..%d", w.selIdx, w.top, w.top+max(w.vis, 1))
	}
}

// A zero counter is not shown: the header carries the agent count and only
// the counters that are not zero (owner report 2026-12-31: "◆ 1 working ·
// ① 0 unread · ⚠ 0 approvals" on every seat header was noise).
func TestRoomHeaderSummaryHidesZeroCounters(t *testing.T) {
	v := &RoomView{}
	v.snap = RoomSnapshot{Agents: make([]AgentRow, 3), Working: 1}
	if got := v.headerSummary(); got != " · 3 agents · ◆ 1 working" {
		t.Fatalf("zero unread/approvals must not be shown: %q", got)
	}
	v.snap = RoomSnapshot{Agents: make([]AgentRow, 2), Unread: 4, Approvals: 1}
	if got := v.headerSummary(); got != " · 2 agents · ① 4 unread · ⚠ 1 approvals" {
		t.Fatalf("non-zero counters are shown in order: %q", got)
	}
}

// Owner report 2027-01-02: a 14-seat Room listed every block, idle ones
// included, and left no room for the stream. Above roomAgentsCollapseBelow the
// AGENTS list starts collapsed - "▸ AGENTS 14 · ◆ 5 working", the host, the
// working seats and the seats that need attention, then "+N more"; the title
// row, Space and "+N more" expand it, the title row and Space collapse it
// again, and the choice survives a roster refresh.
func TestRoomViewAgentsListCollapses(t *testing.T) {
	snap := roomTestSnapshot()
	snap.Messages = nil
	agents := []AgentRow{{Name: "room", Role: peers.RoleRoom, Status: peers.StatusIdle, Workspace: "/ws/host", IsRoom: true}}
	for i := 1; i <= 3; i++ {
		agents = append(agents, AgentRow{Name: fmt.Sprintf("dev-%02d", i), Role: "dev", Status: peers.StatusWorking, Tool: "bash", Workspace: "/ws/dev"})
	}
	for i := 4; i <= 13; i++ {
		agents = append(agents, AgentRow{Name: fmt.Sprintf("dev-%02d", i), Role: "dev", Status: peers.StatusIdle, Workspace: "/ws/dev"})
	}
	// A seat with a pending approval stays visible while collapsed.
	agents[13].Approvals = 1
	snap.Agents = agents
	snap.Working = 3
	v, app, sim, _ := newRoomViewAt(t, snap, roomTestW, roomTestH)
	text := roomWaitText(t, app, sim, "▸ AGENTS 14 · ◆ 3 工作中")
	roomWantAll(t, roomStripped(t, app, sim), "room·host", "●工作中  dev-01", "dev-03", "dev-13", "⚠1", "+9更多")
	for _, gone := range []string{"dev-04", "dev-12"} {
		if roomRowContaining(text, gone) >= 0 {
			t.Fatalf("%s is idle and must be behind +N more while collapsed:\n%s", gone, text)
		}
	}
	if got := uiEval(t, app, func() int { return v.hiddenAgents() }); got != 9 {
		t.Fatalf("hidden agents = %d, want 9", got)
	}

	// A click on the title row (left of the +) expands the list.
	text = uiText(t, app, sim)
	yt := roomRowContaining(text, "▸ AGENTS 14")
	if yt < 0 {
		t.Fatalf("title row missing:\n%s", text)
	}
	clickCell(t, sim, roomSidebarInX+2, yt)
	roomWaitText(t, app, sim, "▾ AGENTS 14")
	roomWaitText(t, app, sim, "dev-04")
	if !uiEval(t, app, func() bool { return v.agentsExpanded }) {
		t.Fatal("the title click must expand the list")
	}
	// The choice survives a roster refresh.
	refreshed := snap
	refreshed.Agents = append([]AgentRow(nil), agents...)
	refreshed.Agents[1].Tool = "go test"
	roomApplySnapshot(t, app, v, refreshed)
	roomWaitText(t, app, sim, "go test")
	roomWaitText(t, app, sim, "dev-04")

	// Space toggles while the list holds the focus; the title collapses too.
	// (The title click may already have given the list the focus.)
	if !uiEval(t, app, func() bool { return app.Focused() == v.agents }) {
		sim.InjectKey(tcell.KeyTab, 0, 0)
	}
	waitForUI(t, app, "the agents list holds the focus", func() bool { return app.Focused() == v.agents })
	time.Sleep(150 * time.Millisecond)
	sim.InjectKeyBytes([]byte(" "))
	roomWaitText(t, app, sim, "▸ AGENTS 14")
	waitForUI(t, app, "Space collapsed the list", func() bool { return v.hiddenAgents() == 9 })
	sim.InjectKeyBytes([]byte(" "))
	roomWaitText(t, app, sim, "▾ AGENTS 14")
	text = uiText(t, app, sim)
	clickCell(t, sim, roomSidebarInX+2, roomRowContaining(text, "▾ AGENTS 14"))
	roomWaitText(t, app, sim, "▸ AGENTS 14")

	// "+N more" expands the collapsed list.
	text = uiText(t, app, sim)
	ym := roomRowContaining(text, "+9 更多")
	if ym < 0 {
		t.Fatalf("+9 more row missing:\n%s", text)
	}
	clickCell(t, sim, roomSidebarInX+2, ym)
	roomWaitText(t, app, sim, "▾ AGENTS 14")
	roomWaitText(t, app, sim, "dev-04")

	// A working seat that goes idle stays listed once expanded, and a roster
	// too short to collapse shows every block with the plain title.
	roomApplySnapshot(t, app, v, func() RoomSnapshot { s := snap; s.Agents = agents[:4]; return s }())
	roomWaitText(t, app, sim, "AGENTS 4")
	roomWaitNoText(t, app, sim, "▾")
	roomWaitText(t, app, sim, "dev-03")
}

// The empty-session guide names Room mode (owner report 2026-12-31: nothing
// on the welcome block said it exists).
func TestWelcomeHintsNameRoomMode(t *testing.T) {
	sim := newSim(t, 84, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "new", Backend: &fakeBackend{}, Language: "en"})
	found := false
	for _, l := range sh.welcomeLines(120) {
		if strings.HasPrefix(l.text, "/room turns on a Room of agents") {
			found = true
		}
	}
	if !found {
		t.Fatal("the welcome block must carry the /room hint")
	}
	// Narrow panes fall back to the compact form, never dropping the hint.
	found = false
	for _, l := range sh.welcomeLines(60) {
		if strings.HasPrefix(l.text, "/room") {
			found = true
		}
	}
	if !found {
		t.Fatal("the /room hint must survive a narrow pane")
	}
}

// With the guard off (limit 0, the default) the status bar shows no meter.
func TestRoomGuardMeterHiddenWhenOff(t *testing.T) {
	v := &RoomView{snap: RoomSnapshot{GuardStreak: 0, GuardLimit: 0}}
	if got := v.guardText(); got != "" {
		t.Fatalf("guardText with the guard off = %q", got)
	}
	v.snap = RoomSnapshot{GuardStreak: 4, GuardLimit: 6}
	if got := v.guardText(); got != "guard ▮▮▮▮▯▯ 4/6" {
		t.Fatalf("guardText with the guard on = %q", got)
	}
}
