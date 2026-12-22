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

func dropdownTestSessions(now time.Time, old int) []SessionSummary {
	sessions := []SessionSummary{{ID: "t1", Title: "Today One", UpdatedAt: now.Add(-time.Hour)}}
	for i := 1; i <= old; i++ {
		sessions = append(sessions, SessionSummary{
			ID:        fmt.Sprintf("h%d", i),
			Title:     fmt.Sprintf("Hist %d", i),
			Detail:    "old detail",
			UpdatedAt: now.Add(-time.Duration(48+24*i) * time.Hour),
		})
	}
	return sessions
}

// findNode locates the first node with the given ID under n.
func findNode(n *core.Node, id string) *core.Node {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, c := range n.ChildNodes {
		if found := findNode(c, id); found != nil {
			return found
		}
	}
	return nil
}

// openDropdownPanel returns the open dropdown's panel bounds (the layer root's
// only child) or false when no dropdown layer is open.
// topLayerHasID reports whether the live top layer's root carries idPrefix.
func topLayerHasID(sh *Shell, idPrefix string) bool {
	top := sh.liveTopLayer()
	return top != nil && strings.HasPrefix(top.Node.ID, idPrefix)
}

func openDropdownPanel(sh *Shell) (core.Rect, bool) {
	top := sh.liveTopLayer()
	if top == nil || len(top.Node.ChildNodes) == 0 {
		return core.Rect{}, false
	}
	return top.Node.ChildNodes[0].Bounds, true
}

func TestSidebarHistoryIsACollapsedDropdownTrigger(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Today One", Backend: &fakeBackend{},
		Sessions: dropdownTestSessions(time.Now(), 5), ActiveSessionID: "t1",
	})
	startRun(t, app)
	text := waitText(t, app, sim, "History ▾")
	// Only the trigger is inline; the rows live behind it.
	for _, hidden := range []string{"Hist 1", "Hist 5", "old detail"} {
		if strings.Contains(text, hidden) {
			t.Fatalf("%q should be behind the dropdown:\n%s", hidden, text)
		}
	}
	if len(sh.sidebarHistoryRows) != 1 || !sh.sidebarHistoryRows[0].Trigger {
		t.Fatalf("history rows = %+v, want one trigger", sh.sidebarHistoryRows)
	}
	if got := sh.sidebarList.Node.Style.Height.Value; got != 1 {
		t.Fatalf("history viewport height = %v, want 1 (trigger)", got)
	}
	if got := sh.sidebarHistorySessionCount(); got != 5 {
		t.Fatalf("history session count = %d, want 5", got)
	}

	// Clicking the trigger opens the dropdown anchored to it: left edges line
	// up, the panel starts on the trigger's bottom row, every session listed.
	y := rowContaining(text, "History ▾")
	x := strings.Index(strings.Split(text, "\n")[y], "History")
	clickCell(t, sim, x, y)
	waitForUI(t, app, "history dropdown open", func() bool { return sh.liveTopLayer() != nil })
	panel := uiEval(t, app, func() core.Rect {
		p, _ := openDropdownPanel(sh)
		return p
	})
	trigger := uiEval(t, app, func() core.Rect {
		return findNode(app.Root(), "tui2.sidebar.header.History").Bounds
	})
	if panel.X != trigger.X || panel.Y != trigger.Bottom() || panel.W != trigger.W {
		t.Fatalf("panel %+v not anchored under trigger %+v", panel, trigger)
	}
	text = waitText(t, app, sim, "Hist 5")
	for _, want := range []string{"Hist 1", "Hist 5", "old detail"} {
		if rowContaining(text, want) < 0 {
			t.Fatalf("dropdown row %q missing:\n%s", want, text)
		}
	}
	// Keyboard: the first row is highlighted (the active session is not in the
	// history); Down + Enter picks the second one and closes.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "dropdown pick switches session", func() bool { return sh.activeSess == "h2" })
	waitForUI(t, app, "dropdown closed after pick", func() bool { return sh.liveTopLayer() == nil })

	// Esc closes without switching.
	text = waitText(t, app, sim, "History ▾")
	y = rowContaining(text, "History ▾")
	clickCell(t, sim, x, y)
	waitForUI(t, app, "history dropdown reopened", func() bool { return sh.liveTopLayer() != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "esc closes dropdown", func() bool { return sh.liveTopLayer() == nil })
	if sh.activeSess != "h2" {
		t.Fatalf("esc changed the session: %q", sh.activeSess)
	}
}

func TestSidebarFilterKeepsHistoryInline(t *testing.T) {
	sh := New(Options{
		App:     opentui.New(opentui.Options{Screen: newSim(t, 100, 30), Mouse: true}),
		Backend: &fakeBackend{}, SessionName: "Today One",
		Sessions: dropdownTestSessions(time.Now(), 5), ActiveSessionID: "t1",
	})
	if !sh.sidebarHistoryCollapsed() {
		t.Fatal("history should be collapsed without a filter")
	}
	sh.sidebarFilterText = "hist 3"
	sh.rebuildSidebar()
	if sh.sidebarHistoryCollapsed() {
		t.Fatal("filtering should keep the history inline")
	}
	if len(sh.sidebarHistoryRows) != 2 || sh.sidebarHistoryRows[0].Trigger || sh.sidebarHistoryRows[1].Session.ID != "h3" {
		t.Fatalf("filtered history rows = %+v", sh.sidebarHistoryRows)
	}
	if got := sh.sidebarList.HeightFor(1, 26); got != 2 {
		t.Fatalf("inline filtered row height = %d, want 2", got)
	}
	sh.sidebarFilterText = ""
	sh.rebuildSidebar()
	if len(sh.sidebarHistoryRows) != 1 || !sh.sidebarHistoryRows[0].Trigger {
		t.Fatalf("clearing the filter should restore the trigger: %+v", sh.sidebarHistoryRows)
	}
}

func TestStatusModelDropdownSwitchesAndOpensPicker(t *testing.T) {
	sim := newSim(t, 110, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var switched []string
	fb := &fakeBackend{}
	sh := New(Options{
		App: app, SessionName: "m", Backend: fb, Vendor: "zai", Model: "m-a",
		ModelOptions: []ModelOption{
			{Vendor: "zai", Model: "m-a"},
			{Vendor: "zai", Model: "m-b"},
			{Vendor: "openai", Model: "gpt", KeyMissing: true},
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			switched = append(switched, vendor+"/"+model)
			// The host applies the switch; the backend then reports it.
			fb.mu.Lock()
			fb.info.Model = model
			fb.mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "m-a ▾")
	clickStatusSegment(t, app, sim, sh.modelText.Node)
	waitForUI(t, app, "model dropdown open", func() bool { return sh.liveTopLayer() != nil })
	panel := uiEval(t, app, func() core.Rect { p, _ := openDropdownPanel(sh); return p })
	trigger := uiEval(t, app, func() core.Rect { return sh.modelText.Node.Bounds })
	// Right-aligned to the status segment (clamped to the screen's left edge)
	// and flipped above it: the status bar is the screen's last row.
	if panel.Bottom() > trigger.Y || panel.X > trigger.X || panel.Right() < trigger.Right() {
		t.Fatalf("model panel %+v not aligned above trigger %+v", panel, trigger)
	}
	text := waitText(t, app, sim, "m-b")
	if rowContaining(text, "Search models") < 0 {
		t.Fatalf("picker entry missing:\n%s", text)
	}
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "model switched from dropdown", func() bool { return len(switched) == 1 })
	waitForUI(t, app, "model dropdown closed", func() bool { return sh.liveTopLayer() == nil })
	if switched[0] != "zai/m-b" {
		t.Fatalf("switched = %v", switched)
	}
	waitText(t, app, sim, "m-b ▾")

	// The last row opens the full picker dialog.
	waitText(t, app, sim, "m-b ▾")
	clickStatusSegment(t, app, sim, sh.modelText.Node)
	waitForUI(t, app, "model dropdown reopened", func() bool { return sh.liveTopLayer() != nil })
	sim.InjectKey(tcell.KeyEnd, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "full picker opened", func() bool { return sh.modelOpen })
}

func TestStatusModeDropdownSetsMode(t *testing.T) {
	sim := newSim(t, 110, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fb := &fakeBackend{info: SessionInfo{Mode: "supervised"}}
	sh := New(Options{App: app, SessionName: "m", Backend: fb, Vendor: "zai", Model: "m-a"})
	startRun(t, app)
	waitText(t, app, sim, "SUPERVISED")
	clickStatusSegment(t, app, sim, sh.modeText.Node)
	waitForUI(t, app, "mode dropdown open", func() bool { return sh.liveTopLayer() != nil })
	text := waitText(t, app, sim, "Bypass")
	if !strings.Contains(text, "current") {
		t.Fatalf("current mode not marked:\n%s", text)
	}
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "mode switched", func() bool {
		fb.mu.Lock()
		defer fb.mu.Unlock()
		return fb.info.Mode == "bypass" && sh.liveTopLayer() == nil
	})
	waitText(t, app, sim, "BYPASS")
}

// clickStatusSegment clicks a status-bar segment by its node bounds: wide
// spinner glyphs earlier in the row shift string indices away from cell columns.
func clickStatusSegment(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, node *core.Node) {
	t.Helper()
	x := uiEval(t, app, func() int { return node.Bounds.X + 1 })
	y := uiEval(t, app, func() int { return node.Bounds.Y })
	clickCell(t, sim, x, y)
}

func TestDropdownsNeverStackOnAnOpenLayer(t *testing.T) {
	app := opentui.New(opentui.Options{Screen: newSim(t, 100, 30), Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Today One", Backend: &fakeBackend{},
		Sessions: dropdownTestSessions(time.Now(), 3), ActiveSessionID: "t1",
	})
	sh.OpenSessions()
	if sh.liveTopLayer() == nil {
		t.Fatal("sessions panel should be open")
	}
	anchor := core.NewNode("anchor")
	if sh.openDropdown(nil, anchor) {
		t.Fatal("dropdown must not open over another layer")
	}
}

// The command palette is the keyboard path to the collapsed history.
func TestPaletteOpensSessionHistoryDropdown(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Today One", Backend: &fakeBackend{},
		Sessions: dropdownTestSessions(time.Now(), 3), ActiveSessionID: "t1",
	})
	startRun(t, app)
	openPaletteCommand(t, sim, app, "open session history")
	// Enter both picks the command and closes the palette; the palette layer
	// is still the top layer until the next frame, so wait for the history
	// dropdown by ID rather than for "some layer with a panel" (that raced
	// under GOMAXPROCS=1: the assertion then read the palette's panel).
	waitForUI(t, app, "history dropdown opened from the palette", func() bool {
		return topLayerHasID(sh, "tui2.sidebar.history.dropdown")
	})
	trigger := uiEval(t, app, func() core.Rect { return sh.sidebarHistoryTrigger.Bounds })
	panel := uiEval(t, app, func() core.Rect { p, _ := openDropdownPanel(sh); return p })
	if panel.Y != trigger.Bottom() || panel.X < trigger.X {
		t.Fatalf("panel %+v not anchored under the trigger %+v", panel, trigger)
	}
	waitText(t, app, sim, "Hist 3")
	// The active session is a Today session, so the first history row is
	// preselected; Enter switches to it and closes the dropdown.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "palette pick switched session", func() bool {
		return sh.activeSess == "h1" && sh.liveTopLayer() == nil
	})
}
