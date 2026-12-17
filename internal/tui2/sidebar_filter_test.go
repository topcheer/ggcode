package tui2

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func newSidebarFilterShell(t *testing.T) (*Shell, tcell.SimulationScreen, *opentui.App) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:             app,
		SessionName:     "a",
		ActiveSessionID: "a",
		Backend:         &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "a", Title: "alpha", Detail: "opentui", Tags: []string{"image"}},
			{ID: "b", Title: "beta", Detail: "opentui"},
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "SESSIONS")
	return sh, sim, app
}

func TestSidebarFilterNarrowsSessionsAndClears(t *testing.T) {
	sh, sim, app := newSidebarFilterShell(t)

	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModAlt)
	waitForUI(t, app, "alt+f focuses sidebar filter", func() bool {
		return app.Focused() == sh.sidebarFilter.Node
	})

	sim.InjectKeyBytes([]byte("alp"))
	waitForUI(t, app, "filter narrows to alpha", func() bool {
		return sh.sidebarFilterText == "alp" && len(sh.sidebarSessions) == 1 &&
			sh.sidebarSessions[0].ID == "a" && !sh.sidebarEmpty.Node.Visible
	})

	sim.InjectKeyBytes([]byte("zzz"))
	waitForUI(t, app, "no-match state appears", func() bool {
		return sh.sidebarFilterText == "alpzzz" && len(sh.sidebarSessions) == 0 &&
			sh.sidebarEmpty.Node.Visible
	})

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "esc clears filter and refocuses composer", func() bool {
		return sh.sidebarFilterText == "" && len(sh.sidebarSessions) == 2 &&
			app.Focused() == sh.composer.Node
	})
}

func TestSidebarFilterEnterSelectsOnlyMatch(t *testing.T) {
	sh, sim, app := newSidebarFilterShell(t)

	sim.InjectKey(tcell.KeyRune, 'f', tcell.ModAlt)
	waitForUI(t, app, "filter focused", func() bool { return app.Focused() == sh.sidebarFilter.Node })
	sim.InjectKeyBytes([]byte("beta"))
	waitForUI(t, app, "beta only", func() bool {
		return len(sh.sidebarSessions) == 1 && sh.sidebarSessions[0].ID == "b"
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "enter switches and clears filter", func() bool {
		return sh.activeSess == "b" && sh.sidebarFilterText == "" &&
			app.Focused() == sh.composer.Node
	})
}

func TestSessionMatchesFilterTokens(t *testing.T) {
	sess := SessionSummary{
		Title:   "Image draft cleanup",
		Preview: "restore the thumbnail",
		Detail:  "opentui",
		Tags:    []string{"image", "ux"},
	}
	for _, q := range []string{"image", "DRAFT", "thumb ux", "image draft"} {
		if !sessionMatchesFilter(sess, q) {
			t.Fatalf("sessionMatchesFilter(%q) = false, want true", q)
		}
	}
	for _, q := range []string{"missing", "image missing"} {
		if sessionMatchesFilter(sess, q) {
			t.Fatalf("sessionMatchesFilter(%q) = true, want false", q)
		}
	}
}

func TestSidebarGroupsSessionsByRecency(t *testing.T) {
	now := time.Now()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:             app,
		SessionName:     "today",
		ActiveSessionID: "today",
		Backend:         &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "today", Title: "Today", UpdatedAt: now.Add(-2 * time.Hour)},
			{ID: "pinned", Title: "Pinned", Pinned: true, UpdatedAt: now.Add(-72 * time.Hour)},
			{ID: "week", Title: "Week", UpdatedAt: now.Add(-4 * 24 * time.Hour)},
			{ID: "old", Title: "Old", UpdatedAt: now.Add(-30 * 24 * time.Hour)},
		},
	})

	var headers []string
	sessionRows := 0
	for _, row := range sh.sidebarRows {
		if row.IsHeader {
			headers = append(headers, row.Header)
		} else {
			sessionRows++
		}
	}
	want := []string{"Pinned", "Today", "This week", "Earlier"}
	if len(headers) != len(want) {
		t.Fatalf("headers = %v, want %v", headers, want)
	}
	for i := range want {
		if headers[i] != want[i] {
			t.Fatalf("headers = %v, want %v", headers, want)
		}
	}
	if sessionRows != 4 {
		t.Fatalf("session rows = %d, want 4", sessionRows)
	}
	if got := sh.sidebarList.HeightFor(0, 26); got != 1 {
		t.Fatalf("header height = %d, want 1", got)
	}
	if got := sh.sidebarList.HeightFor(1, 26); got != 2 {
		t.Fatalf("session height = %d, want 2", got)
	}
}

func TestSidebarProjectGrouping(t *testing.T) {
	sh := newPaletteHintShell(t)
	now := time.Now()
	sessions := []SessionSummary{
		{ID: "a1", Title: "Alpha 1", Project: "alpha", UpdatedAt: now},
		{ID: "b1", Title: "Beta 1", Project: "beta", UpdatedAt: now.Add(-time.Hour)},
		{ID: "a2", Title: "Alpha 2", Project: "alpha", UpdatedAt: now.Add(-2 * time.Hour)},
	}
	sh.sidebarGrouping = "project"
	rows := sh.buildSidebarRows(sessions)
	var got []string
	for _, row := range rows {
		if row.IsHeader {
			got = append(got, "H:"+row.Header)
		} else {
			got = append(got, "S:"+row.Session.ID)
		}
	}
	want := []string{"H:Project: alpha", "S:a1", "S:a2", "H:Project: beta", "S:b1"}
	if len(got) != len(want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows[%d] = %q, want %q (all: %v)", i, got[i], want[i], got)
		}
	}

	// Full project paths show the shorter basename so narrow sidebars fit.
	pathRows := sh.buildSidebarRows([]SessionSummary{{ID: "p1", Title: "P", Project: "/tmp/work/opentui-tui2-shell"}})
	if len(pathRows) == 0 || pathRows[0].Header != "Project: opentui-tui2-shell" {
		t.Fatalf("path project header = %+v", pathRows)
	}

	// With no project metadata, project grouping falls back to recency groups.
	fallback := sh.buildSidebarRows([]SessionSummary{{ID: "x", Title: "X", UpdatedAt: now}})
	if len(fallback) == 0 || !fallback[0].IsHeader || fallback[0].Header == "Project: alpha" {
		t.Fatalf("fallback rows = %+v", fallback)
	}
}
