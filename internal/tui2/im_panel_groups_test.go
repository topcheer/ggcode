package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

func imGroupTestShell(wd string) *Shell {
	return &Shell{
		opts: Options{
			IMProvider: func() []IMAdapterInfo {
				return []IMAdapterInfo{
					{Name: "tg-here", Platform: "telegram", Workspace: wd, Enabled: true, Healthy: true, Bound: true, Status: "healthy", OwnerSession: "sess-live"},
					{Name: "slack-there", Platform: "slack", Workspace: "/ws/beta", Enabled: true, Status: "bound", OwnerSession: "abc123def4567890", OwnerActive: true},
					{Name: "lark-there", Platform: "lark", Workspace: "/Users/x/ggai/other-ws", Enabled: true, Status: "bound"},
					{Name: "discord-open", Platform: "discord", Enabled: true},
				}
			},
			IMConfigProvider: func() []IMAdapterConfigInfo {
				return []IMAdapterConfigInfo{
					{Name: "zzz-config-only", Platform: "slack", Workspace: "/ws/beta", Enabled: true},
					{Name: "discord-open", Platform: "discord", Enabled: true},
				}
			},
		},
		backend: &fakeBackend{info: SessionInfo{WorkingDir: wd}},
	}
}

func TestIMPanelGroupsAdaptersByWorkspace(t *testing.T) {
	wd := "/ws/alpha"
	sh := imGroupTestShell(wd)

	infos := sh.imWorkspaceInfos()
	got := make([]string, 0, len(infos))
	for _, info := range infos {
		got = append(got, info.Name)
	}
	// Bound here first, then configured-but-unbound adapters, then adapters
	// bound in other workspaces; a config-only entry of another workspace is
	// not ours. An adapter that is merely configured is NOT this workspace's.
	want := []string{"tg-here", "discord-open", "lark-there", "slack-there"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("infos = %v, want %v", got, want)
	}
	sh.imInfos = infos

	items := sh.imPanelItems("")
	wantIDs := []string{"im.section.current", "tg-here", "im.section.unbound", "discord-open", "im.section.other", "lark-there", "slack-there"}
	if len(items) != len(wantIDs) {
		t.Fatalf("items = %+v", items)
	}
	for i, id := range wantIDs {
		if items[i].ID != id {
			t.Fatalf("item %d = %q, want %q", i, items[i].ID, id)
		}
		if imIsSectionHeader(id) != items[i].Disabled {
			t.Fatalf("item %q disabled=%v, headers must be the only disabled rows", id, items[i].Disabled)
		}
	}
	if !strings.Contains(items[0].Label, "This workspace (1)") {
		t.Fatalf("current header = %q", items[0].Label)
	}
	if !strings.Contains(items[2].Label, "Not bound (1)") {
		t.Fatalf("unbound header = %q", items[2].Label)
	}
	if !strings.Contains(items[4].Label, "Other workspaces (2)") {
		t.Fatalf("other header = %q", items[4].Label)
	}
	if sh.imVisibleAdapters != 4 {
		t.Fatalf("visible adapters = %d, want 4 (headers are not adapters)", sh.imVisibleAdapters)
	}

	// A row bound elsewhere names the owning workspace and whether its agent is live.
	slack := items[6]
	if !strings.HasPrefix(slack.Label, "\u25cf slack-there") {
		t.Fatalf("live foreign row label = %q, want the active dot", slack.Label)
	}
	if desc := slack.Description; !strings.Contains(desc, "/ws/beta") || !strings.Contains(desc, "agent active") || !strings.Contains(desc, "slack") {
		t.Fatalf("foreign row description = %q, want platform, workspace and agent state", desc)
	}
	lark := items[5]
	if !strings.HasPrefix(lark.Label, "\u25cb lark-there") {
		t.Fatalf("idle foreign row label = %q, want the idle dot", lark.Label)
	}
	if desc := lark.Description; !strings.Contains(desc, "\u2026/ggai/other-ws") || !strings.Contains(desc, "agent idle") {
		t.Fatalf("foreign row description = %q, want the shortened workspace and idle state", desc)
	}
	// Rows of this workspace keep their health dot and status summary.
	here := items[1]
	if !strings.HasPrefix(here.Label, "\u25cf tg-here") || !strings.Contains(here.Description, "connected") {
		t.Fatalf("own row = %+v", here)
	}

	// Filtering keeps the grouping; the hint counts adapters, not headers.
	if got := sh.imPanelItems("slack"); len(got) != 2 || got[0].ID != "im.section.other" || got[1].ID != "slack-there" {
		t.Fatalf("filtered items = %+v", got)
	}
	if sh.imVisibleAdapters != 1 {
		t.Fatalf("visible adapters after filter = %d, want 1", sh.imVisibleAdapters)
	}
	if got := sh.imPanelItems("zzz"); len(got) != 0 || sh.imVisibleAdapters != 0 {
		t.Fatalf("unrelated config entries must not be listed: %+v", got)
	}

	// Chinese UI strings exist for the new labels.
	sh.language = "zh"
	for _, text := range []string{"This workspace", "Other workspaces", "agent active", "agent idle", "Owner session"} {
		if sh.trUI(text) == text {
			t.Fatalf("zh translation missing for %q", text)
		}
	}
	// Without a known active workspace nothing counts as foreign, but a
	// configured-only adapter is still "not bound", never "this workspace's".
	if imSectionOf(IMAdapterInfo{Workspace: "/ws/beta"}, "") != imSectionHere || imSectionOf(IMAdapterInfo{Workspace: "/ws/beta"}, "  ") != imSectionHere {
		t.Fatal("an adapter must not be grouped as foreign when the active workspace is unknown")
	}
	if imSectionOf(IMAdapterInfo{Name: "configured-only"}, "/ws/alpha") != imSectionUnbound {
		t.Fatal("a configured adapter with no workspace must be listed as not bound")
	}
}

func TestIMPanelHeaderRowsAreNotSelectable(t *testing.T) {
	wd := "/ws/alpha"
	sh := imGroupTestShell(wd)
	sh.imInfos = sh.imWorkspaceInfos()

	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh.opts.App = app
	sh.opts.Backend = &fakeBackend{info: SessionInfo{WorkingDir: wd}}
	sh = New(sh.opts)
	startRun(t, app)
	uiEval(t, app, func() bool { sh.OpenIM(); return true })
	waitForUI(t, app, "im panel", func() bool {
		return sh.imPanel != nil && sh.imPanel.sel != nil && len(sh.imPanel.sel.Items) == 7 &&
			sh.imPanel.sel.Items[1].ID == "tg-here" && sh.imPanel.sel.Items[3].ID == "discord-open" &&
			sh.imPanel.sel.Items[5].ID == "lark-there" && sh.imPanel.sel.Items[6].ID == "slack-there"
	})

	// The selection opens on the first adapter, not on the header above it.
	if idx := uiEval(t, app, func() int { return sh.imPanel.sel.SelectedIndex() }); idx != 1 {
		t.Fatalf("initial selection = %d, want the first adapter (index 1)", idx)
	}
	// SetSelected on a header row snaps to the nearest adapter.
	uiEval(t, app, func() bool {
		pl := sh.imPanel
		for i, item := range pl.sel.Items {
			if !imIsSectionHeader(item.ID) {
				continue
			}
			pl.sel.SetSelected(i)
			if idx := pl.sel.SelectedIndex(); idx == i {
				t.Errorf("index %d (%q) became selectable", i, item.ID)
			}
		}
		return true
	})

	// The real key path steps over the headers: Home lands on the first
	// adapter, Down crosses the second header without stopping on it.
	sim.InjectKey(tcell.KeyHome, ' ', 0)
	waitForUI(t, app, "Home skips the header", func() bool { return sh.imPanel.sel.SelectedIndex() == 1 })
	sim.InjectKey(tcell.KeyDown, ' ', 0)
	waitForUI(t, app, "Down skips the unbound header", func() bool { return sh.imPanel.sel.SelectedIndex() == 3 })
	sim.InjectKey(tcell.KeyDown, ' ', 0)
	waitForUI(t, app, "Down skips the other-workspaces header", func() bool { return sh.imPanel.sel.SelectedIndex() == 5 })
	sim.InjectKey(tcell.KeyUp, ' ', 0)
	waitForUI(t, app, "Up skips it again", func() bool { return sh.imPanel.sel.SelectedIndex() == 3 })
	sim.InjectKey(tcell.KeyEnd, ' ', 0)
	waitForUI(t, app, "End lands on the last adapter", func() bool { return sh.imPanel.sel.SelectedIndex() == 6 })
}

// imPaneRows reports the rows the list pane has room for below its filter and
// the rows the Select currently renders.
type paneRows struct{ avail, rows int }

func imPaneRows(pl *listPanelState) paneRows {
	pane := pl.sel.Node.ParentNode
	if pane == nil {
		return paneRows{}
	}
	avail := pane.Bounds.Y + pane.Bounds.H - (pl.filter.Node.Bounds.Y + pl.filter.Node.Bounds.H)
	return paneRows{avail: avail, rows: len(pl.sel.Node.ChildNodes)}
}

// The list must fill the pane: the Select renders as many rows as the pane has
// room for, and keeps doing so after a terminal resize.
func TestIMPanelListFillsPane(t *testing.T) {
	sim := newSim(t, 120, 50)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	infos := make([]IMAdapterInfo, 0, 60)
	for i := 0; i < 60; i++ {
		infos = append(infos, IMAdapterInfo{Name: fmt.Sprintf("adapter-%02d", i), Platform: "telegram", Enabled: true, Healthy: true, Status: "healthy"})
	}
	sh := New(Options{
		App:        app,
		Backend:    &fakeBackend{info: SessionInfo{WorkingDir: "/ws/alpha"}},
		IMProvider: func() []IMAdapterInfo { return infos },
	})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.OpenIM(); return true })

	filled := func() bool {
		pl := sh.imPanel
		if pl == nil || pl.sel == nil || pl.filter == nil {
			return false
		}
		r := imPaneRows(pl)
		return r.avail >= 3 && r.rows == r.avail && r.rows == pl.listRows
	}
	waitForUI(t, app, "im list fills the pane", filled)
	tall := uiEval(t, app, func() paneRows { return imPaneRows(sh.imPanel) })
	if tall.rows != tall.avail || tall.rows < 8 {
		t.Fatalf("list shows %d rows for a %d-row pane (60 adapters available)", tall.rows, tall.avail)
	}

	// Select the last adapter, then shrink the terminal: fewer rows, the
	// selection stays where it was.
	uiEval(t, app, func() bool { sh.imPanel.sel.SetSelected(len(sh.imPanel.sel.Items) - 1); return true })
	last := uiEval(t, app, func() int { return sh.imPanel.sel.SelectedIndex() })
	sim.SetSize(120, 20)
	waitForUI(t, app, "im list follows the resize", func() bool {
		pl := sh.imPanel
		r := imPaneRows(pl)
		return r.avail >= 3 && r.avail < tall.avail && r.rows == r.avail
	})
	short := uiEval(t, app, func() paneRows { return imPaneRows(sh.imPanel) })
	if short.rows != short.avail || short.rows >= tall.rows {
		t.Fatalf("after resize %d rows in a %d-row pane (was %d)", short.rows, short.avail, tall.rows)
	}
	if idx := uiEval(t, app, func() int { return sh.imPanel.sel.SelectedIndex() }); idx != last {
		t.Fatalf("selection moved from %d to %d on resize", last, idx)
	}
}

// fitListHeight measures the space below the filter and re-windows the Select;
// it is a no-op before the first layout and when nothing changed.
func TestListPanelFitHeightMeasuresPaneBelowFilter(t *testing.T) {
	items := make([]widgets.SelectItem, 0, 40)
	for i := 0; i < 40; i++ {
		items = append(items, widgets.SelectItem{ID: fmt.Sprintf("item-%d", i), Label: fmt.Sprintf("item %d", i)})
	}
	sel := widgets.NewSelect("sel", widgets.SelectOptions{Items: items, MaxVisible: 18})
	pane := core.NewNode("pane")
	pane.AddChild(sel.Node)
	filter := widgets.NewInput("filter", widgets.InputOptions{})
	pane.AddChild(filter.Node)
	p := &listPanelState{sel: sel, filter: filter, listRows: 18}

	// Not laid out yet: nothing to measure.
	p.fitListHeight()
	if len(sel.Node.ChildNodes) != 18 {
		t.Fatalf("rows = %d before layout, want the construction budget", len(sel.Node.ChildNodes))
	}

	// Title above, filter, then the list down to the pane's bottom edge.
	pane.Bounds = core.Rect{X: 2, Y: 4, W: 40, H: 24}
	filter.Node.Bounds = core.Rect{X: 2, Y: 6, W: 40, H: 1}
	p.fitListHeight() // 4+24-7 = 21
	if p.listRows != 21 || len(sel.Node.ChildNodes) != 21 {
		t.Fatalf("rows = %d (budget %d), want 21", len(sel.Node.ChildNodes), p.listRows)
	}
	rows := append([]*core.Node(nil), sel.Node.ChildNodes...)
	p.fitListHeight()
	if len(sel.Node.ChildNodes) != len(rows) || sel.Node.ChildNodes[0] != rows[0] {
		t.Fatal("an unchanged pane must not rebuild the rows")
	}

	// Taller pane, then a short one: the list follows and stays bounded by the item count.
	pane.Bounds.H = 50 // 4+50-7 = 47 > 40 items -> every item
	p.fitListHeight()
	if len(sel.Node.ChildNodes) != 40 {
		t.Fatalf("rows = %d, want all 40 items", len(sel.Node.ChildNodes))
	}
	pane.Bounds.H = 10 // 7 rows
	p.fitListHeight()
	if p.listRows != 7 || len(sel.Node.ChildNodes) != 7 {
		t.Fatalf("rows = %d (budget %d), want 7", len(sel.Node.ChildNodes), p.listRows)
	}
	pane.Bounds.H = 3 // less than 3 rows of room: keep the last budget
	p.fitListHeight()
	if p.listRows != 7 {
		t.Fatalf("budget = %d, want it kept at 7", p.listRows)
	}
}

func TestIMShortWorkspace(t *testing.T) {
	cases := map[string]string{
		"":                             "",
		"/ws/beta":                     "/ws/beta",
		"/Users/x/ggai/other-ws":       "…/ggai/other-ws",
		`C:\proj`:                      `C:\proj`,
		`C:\Users\x\proj`:              "…/x/proj",
		`C:\Users\x\ggai\deep\project`: "…/deep/project",
		"/Volumes/new/ggai/ggcode":     "…/ggai/ggcode",
	}
	for in, want := range cases {
		if got := imShortWorkspace(in); got != want {
			t.Fatalf("imShortWorkspace(%q) = %q, want %q", in, got, want)
		}
	}
}

var _ = widgets.SelectItem{}
