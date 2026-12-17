package tui2

import (
	"testing"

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
