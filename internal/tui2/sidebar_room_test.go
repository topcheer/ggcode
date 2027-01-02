package tui2

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Pins for the sidebar Room block and the collapsible sidebar lists (owner
// report 2027-01-02): the fleet summary, the inbox badge and the agents strip
// left the status bar for the right sidebar, so the context meter keeps its
// room; the Room block lists the working seats with click targets; the
// SubAgents section and the Room's AGENTS list collapse to their essential
// rows by default and remember the human's choice.

// roomHooks records the Room block's click targets.
type roomHooks struct {
	agents    []string
	room      []bool // firstUnread per call
	approvals int
}

func newRoomShell(t *testing.T, w, h int, hooks *roomHooks) (*Shell, *opentui.App, tcell.SimulationScreen) {
	t.Helper()
	sim := newSim(t, w, h)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:         app,
		SessionName: "room-block",
		Backend:     &fakeBackend{},
		CronProvider: func() []CronInfo {
			return []CronInfo{{ID: "job-1", CronExpr: "0 9 * * *", Prompt: "daily"}}
		},
		OnShowAgent:     func(name string) { hooks.agents = append(hooks.agents, name) },
		OnShowRoom:      func(firstUnread bool) { hooks.room = append(hooks.room, firstUnread) },
		OnShowApprovals: func() { hooks.approvals++ },
	})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// tcell's Init resets a simulation screen to 80x25: apply the size the
	// test asked for and wait for the layout.
	resizeSim(t, sim, w, h)
	waitForUI(t, app, fmt.Sprintf("laid out at %dx%d", w, h), func() bool {
		return app.Root().Bounds.W == w && app.Root().Bounds.H == h
	})
	return sh, app, sim
}

// setFleetRoom pushes the fleet on the UI thread, as the host's roster refresh
// does (SetFleetRoom is UI-thread confined).
func setFleetRoom(t *testing.T, app *opentui.App, sh *Shell, room FleetRoom) {
	t.Helper()
	uiEval(t, app, func() bool { sh.SetFleetRoom(room); return true })
}

// colOf is the screen column of want in line, counted in cells (runes): the
// sidebar rows carry wide glyphs, so a byte index would overshoot.
func colOf(line, want string) int {
	runes, w := []rune(line), []rune(want)
	for i := 0; i+len(w) <= len(runes); i++ {
		if string(runes[i:i+len(w)]) == string(w) {
			return i
		}
	}
	return -1
}

// statusBarScreenText is the status bar row as rendered on screen.
func statusBarScreenText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell) string {
	t.Helper()
	text := uiText(t, app, sim)
	type box struct{ x, right, y int }
	b := uiEval(t, app, func() box {
		return box{sh.statusBar.Bounds.X, sh.statusBar.Bounds.Right(), sh.statusBar.Bounds.Y}
	})
	lines := strings.Split(text, "\n")
	if b.y < 0 || b.y >= len(lines) {
		t.Fatalf("status bar row %d outside the screen (%d rows):\n%s", b.y, len(lines), text)
	}
	runes := []rune(lines[b.y])
	if b.x > len(runes) {
		return ""
	}
	return string(runes[min(max(b.x, 0), len(runes)):min(max(b.right, 0), len(runes))])
}

// TestStatusBarDropsFleetBadgeAndNotices: a seat's status bar carries neither
// the fleet badge nor the inbox badge nor the agents strip - the context meter
// keeps its full width - while the right sidebar's Room block shows the fleet.
func TestStatusBarDropsFleetBadgeAndNotices(t *testing.T) {
	hooks := &roomHooks{}
	sh, app, sim := newRoomShell(t, 120, 30, hooks)
	bar := statusBarScreenText(t, app, sim, sh)
	if !strings.Contains(bar, "ctx") {
		t.Fatalf("status bar must keep the context meter: %q", bar)
	}
	if !uiEval(t, app, func() bool { return sh.modeText.Node.Bounds.W > 0 }) {
		t.Fatal("the mode control must stay on the bar")
	}
	if got := uiEval(t, app, func() int { return sh.meter.Node.Bounds.W }); got != statusMeterFullWidth {
		t.Fatalf("meter width = %d, want %d", got, statusMeterFullWidth)
	}
	if uiEval(t, app, func() bool { return sh.sidebarRoom.node.Visible }) {
		t.Fatal("Room block visible without a fleet")
	}

	// The fleet, this seat's subagents and a waiting cron result.
	setFleetRoom(t, app, sh, FleetRoom{Agents: 3, Working: []FleetSeat{{Name: "alpha_dev", Tool: "go test"}}, Unread: 129, Approvals: 1})
	sh.HandleAgentUpdate(AgentUpdate{ID: "s-1", Name: "one", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	sh.HandleAgentUpdate(AgentUpdate{ID: "s-2", Name: "two", Kind: "subagent", Status: "done", Done: true})
	uiEval(t, app, func() bool {
		sh.inboxAddNow(InboxItem{ID: "cron:job-1:1", Kind: InboxCronResult, Title: "job-1 failed", Detail: "exit 1"})
		return true
	})
	waitText(t, app, sim, "Room · ◆ 1 working")
	waitText(t, app, sim, "1 pending (cron_result)")

	// The bar: the activity text, the mode and model controls and the meter -
	// none of the notices (the fleet badge's phrases, the inbox badge's count,
	// the agents strip).
	bar = statusBarScreenText(t, app, sim, sh)
	for _, unwanted := range []string{"◆ 1 working", "unread", "Alt+R Room", "pending (", "◆ 2 agents", "working ·"} {
		if strings.Contains(bar, unwanted) {
			t.Fatalf("status bar still carries %q: %q", unwanted, bar)
		}
	}
	for _, want := range []string{"ctx"} {
		if !strings.Contains(bar, want) {
			t.Fatalf("status bar missing %q: %q", want, bar)
		}
	}
	if !uiEval(t, app, func() bool { return sh.modeText.Node.Bounds.W > 0 }) {
		t.Fatal("the mode control must stay on the bar with a fleet")
	}
	if got := uiEval(t, app, func() int { return sh.meter.Node.Bounds.W }); got != statusMeterFullWidth {
		t.Fatalf("meter width with a fleet = %d, want %d (the notices must not squeeze it)", got, statusMeterFullWidth)
	}
	// The sidebar carries them instead.
	text := uiText(t, app, sim)
	roomWantAll(t, strings.ReplaceAll(text, " ", ""), "Room · ◆ 1 working", "alpha_dev", "go test", "Unread", "129", "Approvals", "SUBAGENTS 1/2")
	// Alt+R stays bound: the keymap chord reaches the host hook.
	toggled := 0
	sh.opts.OnRoomToggle = func() bool { toggled++; return true }
	sim.InjectKey(tcell.KeyRune, 'r', tcell.ModAlt)
	waitForUI(t, app, "Alt+R reaches the host", func() bool { return toggled == 1 })
}

// TestSidebarRoomBlockRowsAndClickTargets: the Room block lists the working
// seats by name and tool, the unread and approvals counters, and this seat's
// subagent / cron notices; every row's action reaches the host hook it names,
// by a click or by Enter.
func TestSidebarRoomBlockRowsAndClickTargets(t *testing.T) {
	hooks := &roomHooks{}
	// Tall enough for the expanded eight-seat list plus the notice rows.
	sh, app, sim := newRoomShell(t, 120, 50, hooks)
	setFleetRoom(t, app, sh, FleetRoom{
		Agents:    3,
		Working:   []FleetSeat{{Name: "alpha_dev", Tool: "go test"}, {Name: "beta_dev"}},
		Unread:    129,
		Approvals: 1,
	})
	sh.HandleAgentUpdate(AgentUpdate{ID: "s-1", Name: "one", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	uiEval(t, app, func() bool {
		sh.inboxAddNow(InboxItem{ID: "cron:job-1:1", Kind: InboxCronResult, Title: "job-1 failed", Detail: "exit 1"})
		return true
	})
	waitText(t, app, sim, "Room · ◆ 2 working")
	waitText(t, app, sim, "▸ alpha_dev · go test")
	waitText(t, app, sim, "Unread 129")
	waitText(t, app, sim, "Approvals 1")
	waitText(t, app, sim, "Subagents 1 running")
	waitText(t, app, sim, "Cron 1 due")
	assertSidebarSectionsDoNotOverlap(t, app, sh)
	// The block sits above the SubAgents section.
	if got := uiEval(t, app, func() bool {
		return sh.sidebarRoom.node.Bounds.Bottom() <= sh.agentSidebar.node.Bounds.Y && sh.agentSidebar.node.Bounds.Bottom() <= sh.sidebarDash.Bounds.Y
	}); !got {
		t.Fatal("Room block must sit above the SubAgents section, which sits above the dashboard")
	}

	// A click on a working seat's row opens that seat's panel.
	text := uiText(t, app, sim)
	y := rowContaining(text, "▸ alpha_dev")
	if y < 0 {
		t.Fatalf("alpha row missing:\n%s", text)
	}
	clickCell(t, sim, colOf(strings.Split(text, "\n")[y], "alpha_dev")+1, y)
	waitForUI(t, app, "seat row click reaches the host", func() bool { return len(hooks.agents) == 1 && hooks.agents[0] == "alpha_dev" })

	// Every row's action: the header opens the Room, the Unread row the Room at
	// its first unread, the Approvals row the approval queue, the notices their
	// panels.
	uiEval(t, app, func() bool {
		hooks.agents, hooks.room = nil, nil
		for _, row := range sh.sidebarRoomRows() {
			if row.action != nil {
				row.action()
			}
		}
		return true
	})
	if got := strings.Join(hooks.agents, ","); got != "alpha_dev,beta_dev" {
		t.Fatalf("seat rows opened %q, want alpha_dev,beta_dev", got)
	}
	if got := fmt.Sprint(hooks.room); got != "[false true]" {
		t.Fatalf("room rows asked for firstUnread %s, want [false true]", got)
	}
	if hooks.approvals != 1 {
		t.Fatalf("approvals row reached the host %d times, want 1", hooks.approvals)
	}
	// Enter on the selected row (the keyboard path) runs the same action.
	uiEval(t, app, func() bool {
		hooks.agents = nil
		sh.sidebarRoom.sel = 1
		sh.sidebarRoom.key(sh, sh.sidebarRoom.node, &core.KeyEvent{Key: core.KeyEnter})
		return true
	})
	if len(hooks.agents) != 1 || hooks.agents[0] != "alpha_dev" {
		t.Fatalf("Enter on the first seat row opened %v, want alpha_dev", hooks.agents)
	}
	// The notice rows open their panels.
	uiEval(t, app, func() bool {
		for _, row := range sh.sidebarRoomRows() {
			for _, sd := range row.segments {
				if sd.Text == "Subagents" && row.action != nil {
					row.action()
				}
			}
		}
		return true
	})
	waitForUI(t, app, "subagents row opens the subagents panel", func() bool { return sh.subagentsPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "subagents panel closed", func() bool { return sh.subagentsPanel == nil })
	uiEval(t, app, func() bool {
		for _, row := range sh.sidebarRoomRows() {
			for _, sd := range row.segments {
				if sd.Text == "Cron" && row.action != nil {
					row.action()
				}
			}
		}
		return true
	})
	waitForUI(t, app, "cron row opens the cron panel", func() bool { return sh.cronPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cron panel closed", func() bool { return sh.cronPanel == nil })

	// More than five working seats fold into "+N more working", which expands
	// the list; the choice survives a roster refresh and "− fewer" collapses it.
	working := make([]FleetSeat, 0, 8)
	for i := 0; i < 8; i++ {
		working = append(working, FleetSeat{Name: fmt.Sprintf("seat-%d", i), Tool: "bash"})
	}
	setFleetRoom(t, app, sh, FleetRoom{Agents: 9, Working: working, Unread: 3})
	waitText(t, app, sim, "Room · ◆ 8 working")
	waitText(t, app, sim, "+3 more working")
	waitNoText(t, app, sim, "seat-7")
	text = uiText(t, app, sim)
	y = rowContaining(text, "+3 more working")
	if y < 0 {
		t.Fatalf("+3 more working row missing:\n%s", text)
	}
	clickCell(t, sim, colOf(strings.Split(text, "\n")[y], "+3")+1, y)
	waitText(t, app, sim, "seat-7")
	waitText(t, app, sim, "− fewer")
	if !uiEval(t, app, func() bool { return sh.fleetRoomExpanded }) {
		t.Fatal("the working list must be expanded after the +N more click")
	}
	setFleetRoom(t, app, sh, FleetRoom{Agents: 9, Working: working, Unread: 4})
	waitText(t, app, sim, "seat-7")
	if !uiEval(t, app, func() bool { return sh.fleetRoomExpanded }) {
		t.Fatal("the expanded choice must survive a roster refresh")
	}
	text = uiText(t, app, sim)
	y = rowContaining(text, "− fewer")
	clickCell(t, sim, colOf(strings.Split(text, "\n")[y], "−")+1, y)
	waitNoText(t, app, sim, "seat-7")
	waitText(t, app, sim, "+3 more working")
	if uiEval(t, app, func() bool { return sh.fleetRoomExpanded }) {
		t.Fatal("the working list must be collapsed after the − fewer click")
	}

	// The zero fleet hides the block (a seat that runs alone).
	setFleetRoom(t, app, sh, FleetRoom{})
	waitForUI(t, app, "Room block hidden without a fleet", func() bool { return !sh.sidebarRoom.node.Visible })
	if got := uiEval(t, app, func() int {
		for _, row := range sh.sidebarDashboardRows() {
			if strings.HasPrefix(dashRowText(row), "Room") {
				return 1
			}
		}
		return 0
	}); got != 0 {
		t.Fatal("no Room row may remain without a fleet")
	}
}

// agentSidebarLists reports whether the SubAgents section's drawn rows carry
// the agent id (the activity status may name it too, so the screen text is no
// proof). UI thread only.
func agentSidebarLists(sh *Shell, id string) bool {
	for _, r := range sh.agentSidebar.visibleRows(sh.agentSidebar.node.Bounds.H) {
		if r.agentID == id {
			return true
		}
	}
	return false
}

// TestSidebarSubAgentsSectionCollapsesByDefault: with more agents than fit
// inline the section starts collapsed - "▸ SUBAGENTS 1/14" and the active rows
// only, the rest behind "+N more" - expands on the header, "+N more", Enter or
// Space, remembers the choice across refreshes, and collapses again.
func TestSidebarSubAgentsSectionCollapsesByDefault(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "agents-collapse", Backend: &fakeBackend{}})
	sh.elapsedTickInterval = 20 * time.Millisecond
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sh.HandleAgentUpdate(AgentUpdate{ID: "a-1", Name: "explorer", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	for i := 2; i <= 14; i++ {
		sh.HandleAgentUpdate(AgentUpdate{ID: fmt.Sprintf("a-%d", i), Name: fmt.Sprintf("agent-%d", i), Kind: "subagent", Status: "done", Done: true})
	}
	waitText(t, app, sim, "▸ SUBAGENTS 1/14")
	waitText(t, app, sim, "explorer")
	waitText(t, app, sim, "+13 more")
	if uiEval(t, app, func() bool { return agentSidebarLists(sh, "a-14") }) {
		t.Fatal("a finished agent must be behind +N more while collapsed")
	}
	if got := uiEval(t, app, func() int { return sh.agentSidebar.node.Bounds.H }); got != 3 {
		t.Fatalf("collapsed section height = %d, want 3 (header + the active row + more)", got)
	}

	// The header toggles: expanded shows every agent under "▾".
	text := uiText(t, app, sim)
	yh := rowContaining(text, "▸ SUBAGENTS")
	clickCell(t, sim, colOf(strings.Split(text, "\n")[yh], "SUBAGENTS")+1, yh)
	waitText(t, app, sim, "▾ SUBAGENTS 1/14")
	waitText(t, app, sim, "agent-14")
	if !uiEval(t, app, func() bool { return sh.agentSidebar.expanded }) {
		t.Fatal("the header click must expand the section")
	}
	// The choice survives a refresh (every agent update rebuilds the rows).
	uiEval(t, app, func() bool { sh.refreshAgentPanels(); return true })
	waitText(t, app, sim, "agent-14")
	// Space (the keyboard toggle) collapses it again; Enter on the header row
	// expands it.
	uiEval(t, app, func() bool {
		sh.agentSidebar.key(sh, sh.agentSidebar.node, &core.KeyEvent{Key: core.KeyRune, Rune: ' '})
		return true
	})
	waitText(t, app, sim, "▸ SUBAGENTS 1/14")
	waitForUI(t, app, "the finished agents fold away again", func() bool { return !agentSidebarLists(sh, "a-14") })
	uiEval(t, app, func() bool {
		sh.agentSidebar.sel = 0
		sh.agentSidebar.key(sh, sh.agentSidebar.node, &core.KeyEvent{Key: core.KeyEnter})
		return true
	})
	waitText(t, app, sim, "▾ SUBAGENTS 1/14")
	// "+N more" (a budget fold once expanded) opens the full list.
	uiEval(t, app, func() bool { sh.agentSidebar.openRow(sh, agentSidebarRow{more: 3}); return true })
	waitText(t, app, sim, "Agents & teams")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Agents & teams")

	// Collapsed again: "+N more" expands.
	uiEval(t, app, func() bool { sh.ToggleSidebarAgents(); return true })
	waitText(t, app, sim, "▸ SUBAGENTS 1/14")
	text = uiText(t, app, sim)
	ym := rowContaining(text, "+13 more")
	clickCell(t, sim, colOf(strings.Split(text, "\n")[ym], "+13")+1, ym)
	waitText(t, app, sim, "▾ SUBAGENTS 1/14")
	waitText(t, app, sim, "agent-14")

	// Six or fewer agents never collapse: the plain header opens the list.
	sh.ResetAgents()
	sh.HandleAgentUpdate(AgentUpdate{ID: "b-1", Name: "solo", Kind: "subagent", Status: "working"})
	waitText(t, app, sim, "SUBAGENTS 1/1")
	waitNoText(t, app, sim, "▸ SUBAGENTS")
}

// TestSidebarRoomBlockNarrowWidthHasNoOverflow: at 80 columns the Room block,
// the SubAgents section and the status bar controls all stay inside the
// terminal - nothing overflows, the sections do not overlap, and the long
// seat names truncate instead of pushing the layout.
func TestSidebarRoomBlockNarrowWidthHasNoOverflow(t *testing.T) {
	hooks := &roomHooks{}
	sh, app, sim := newRoomShell(t, 80, 24, hooks)
	setFleetRoom(t, app, sh, FleetRoom{
		Agents:    4,
		Working:   []FleetSeat{{Name: "a-very-long-seat-name_developer_agent", Tool: "run_command"}},
		Unread:    129,
		Approvals: 1,
	})
	sh.HandleAgentUpdate(AgentUpdate{ID: "s-1", Name: "one", Kind: "subagent", Status: "working", CurrentTool: "read_file"})
	waitText(t, app, sim, "Room · ◆ 1 working")
	waitForUI(t, app, "layout applied", func() bool { return sh.sidebarRoom.node.Visible && sh.sidebarRoom.node.Bounds.W > 0 })
	assertSidebarSectionsDoNotOverlap(t, app, sh)
	if got := uiEval(t, app, func() string {
		var bad []string
		for _, n := range []*core.Node{sh.sidebarRoom.node, sh.agentSidebar.node, sh.sidebarDash, sh.statusBar, sh.meter.Node, sh.modeText.Node, sh.modelText.Node} {
			if n.Visible && n.Bounds.Right() > 80 {
				bad = append(bad, fmt.Sprintf("%s right=%d", n.ID, n.Bounds.Right()))
			}
		}
		return strings.Join(bad, "; ")
	}); got != "" {
		t.Fatalf("nodes overflow the 80-column terminal: %s", got)
	}
	// The truncated seat name still opens the right panel.
	text := uiText(t, app, sim)
	y := rowContaining(text, "▸ a-very-long")
	if y < 0 {
		t.Fatalf("seat row missing:\n%s", text)
	}
	clickCell(t, sim, colOf(strings.Split(text, "\n")[y], "a-very")+1, y)
	waitForUI(t, app, "seat row click at 80 cols reaches the host", func() bool {
		return len(hooks.agents) == 1 && hooks.agents[0] == "a-very-long-seat-name_developer_agent"
	})
}
