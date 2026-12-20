package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func sidebarColumns(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		r := []rune(line)
		if len(r) > sidebarWidth {
			r = r[len(r)-sidebarWidth:]
		}
		b.WriteString(string(r))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestSidebarVirtualListScrollsAndKeepsActiveVisible(t *testing.T) {
	sessions := make([]SessionSummary, 0, 12)
	for i := 0; i < 12; i++ {
		sessions = append(sessions, SessionSummary{
			ID:     fmt.Sprintf("s%02d", i),
			Title:  fmt.Sprintf("Session %02d", i),
			Detail: "demo",
		})
	}
	sim := newSim(t, 100, 20)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Session 11", Backend: &fakeBackend{},
		Sessions: sessions, ActiveSessionID: "s11",
	})
	startRun(t, app)
	text := waitText(t, app, sim, "History ▾")
	if strings.Contains(text, "Session 11") {
		t.Fatalf("history sessions should sit behind the trigger; screen:\n%s", text)
	}
	// The scrollable viewport serves the filter results now: every session
	// matches "session", so the full list renders inline starting at the
	// top (filter semantics). Scroll the virtual list to the end so the active
	// (last) session is visible.
	uiEval(t, app, func() bool {
		sh.filterSidebarSessions("session")
		sh.sidebarList.ScrollToIndex(len(sessions) - 1)
		return true
	})
	text = waitText(t, app, sim, "Session 11")
	left := sidebarColumns(text)
	if !strings.Contains(left, "Session 11") {
		t.Fatalf("active session not visible in sidebar:\n%s", text)
	}
	if strings.Contains(left, "Session 00") {
		t.Fatalf("expected scrolled sidebar to hide the first session:\n%s", text)
	}
	if off := uiEval(t, app, func() int { return sh.sidebarList.Offset() }); off <= 0 {
		t.Fatalf("sidebar offset = %d, want > 0", off)
	}

	// Wheel up over the right sidebar scrolls toward the first session.
	sidebarX := uiEval(t, app, func() int { return sh.sidebarWrap.Bounds.X + 10 })
	for i := 0; i < 6; i++ {
		sim.InjectMouse(sidebarX, 8, tcell.WheelUp, 0)
	}
	waitForUI(t, app, "sidebar scrolled to top", func() bool {
		return sh.sidebarList.Offset() == 0
	})
	text = waitText(t, app, sim, "Session 00")
	left = sidebarColumns(text)
	if !strings.Contains(left, "Session 00") || strings.Contains(left, "Session 11") {
		t.Fatalf("expected top of sidebar to hide last session:\n%s", text)
	}

	// Clicking a visible row still switches sessions.
	y := rowContaining(text, "Session 00")
	if y < 0 {
		t.Fatalf("Session 00 row missing:\n%s", text)
	}
	clickCell(t, sim, sidebarX, y)
	waitForUI(t, app, "sidebar click selects first session", func() bool {
		return sh.activeSess == "s00"
	})
	waitText(t, app, sim, "Switched to Session 00")
}

func TestSidebarNewSessionRowClick(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Only", Backend: &fakeBackend{},
		Sessions:        []SessionSummary{{ID: "s1", Title: "Only", Detail: "demo"}},
		ActiveSessionID: "s1",
	})
	startRun(t, app)
	text := waitText(t, app, sim, "+ New session")
	y := rowContaining(text, "+ New session")
	if y < 0 {
		t.Fatalf("new session row missing:\n%s", text)
	}
	clickCell(t, sim, uiEval(t, app, func() int { return sh.sidebarWrap.Bounds.X + 10 }), y)
	waitForUI(t, app, "clicking + New session creates a session", func() bool {
		return len(sh.sessions) == 2 && sh.activeSess == "local-1" &&
			sh.activeSession().Title == "New session 1"
	})
	waitText(t, app, sim, "New session 1")
}
