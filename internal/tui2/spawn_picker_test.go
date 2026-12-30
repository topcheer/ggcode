package tui2

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSpawnSessionPickerListsSearchesAndPicks(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, Backend: &fakeBackend{info: SessionInfo{Model: "m"}}, ActiveSessionID: "s1",
		Sessions: []SessionSummary{{ID: "s1", Title: "current"}}})
	startRun(t, app)
	var mu sync.Mutex
	var picked []string
	onPick := func(id string) { mu.Lock(); picked = append(picked, id); mu.Unlock() }
	pickedLen := func() int { mu.Lock(); defer mu.Unlock(); return len(picked) }
	pickedAt := func(i int) string { mu.Lock(); defer mu.Unlock(); return picked[i] }
	panelOpen := func() bool {
		done := make(chan bool, 1)
		app.Post(func() { done <- sh.sessionsPanel != nil })
		return <-done
	}
	// Panels are opened on the UI thread, as the fleet host does (app.Post).
	app.Post(func() {
		sh.OpenSpawnSessionPicker(SpawnSessionPickerOptions{
			Role:      "reviewer",
			Workspace: "/work/repo",
			Sessions: []SessionSummary{
				{ID: "a-1", Title: "fix login bug", Preview: "the login flow drops the token", Detail: "3d"},
				{ID: "a-2", Title: "write docs", Detail: "1w"},
			},
			OnPick: onPick,
		})
	})
	// The home sidebar also shows "+ New session": wait for the picker's title.
	text := waitText(t, app, sim, "load a session")
	for _, want := range []string{"fix login bug", "write docs", "reviewer"} {
		if !strings.Contains(text, want) {
			t.Fatalf("picker must list %q:\n%s", want, text)
		}
	}
	// Keyword search narrows to the matching session.
	sim.InjectKeyBytes([]byte("login"))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		text = uiText(t, app, sim)
		if !strings.Contains(text, "write docs") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(text, "write docs") || !strings.Contains(text, "fix login bug") {
		t.Fatalf("filter must hide non-matching sessions:\n%s", text)
	}
	// Enter on the filtered list picks the session (the first row after
	// "New session").
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { return pickedLen() == 1 })
	if pickedAt(0) != "a-1" {
		t.Fatalf("picked %q, want a-1", pickedAt(0))
	}
	// Esc closes without a pick.
	app.Post(func() {
		sh.OpenSpawnSessionPicker(SpawnSessionPickerOptions{Role: "x", Workspace: "/w",
			Sessions: []SessionSummary{{ID: "b", Title: "only"}}, OnPick: onPick})
	})
	waitText(t, app, sim, "load a session")
	sim.InjectKey(tcell.KeyEscape, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { return !panelOpen() })
	if pickedLen() != 1 {
		t.Fatalf("esc must not pick, got %v", picked)
	}
}

// waitForPick polls cond until it holds or the deadline passes.
func waitForPick(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", d)
}
