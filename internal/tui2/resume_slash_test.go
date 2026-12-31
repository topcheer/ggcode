package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// Audit finding: /resume used to drop its argument. "/resume <id prefix>" or
// "/resume <title text>" switches straight to the one session it names, several
// matches open the picker pre-filtered to the text, and no match says so
// without opening anything.
func TestResumeArgumentSwitchesFiltersOrRefuses(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var selected []string
	sh := New(Options{
		App: app, SessionName: "resume-arg", Backend: &fakeBackend{},
		ActiveSessionID: "s-current",
		Sessions: []SessionSummary{
			{ID: "s-current", Title: "current work"},
			{ID: "abc123", Title: "Seat parity"},
			{ID: "abc999", Title: "other thing"},
			{ID: "zzz11", Title: "PARITY checks"},
		},
		OnSessionSelect: func(id string) error {
			mu.Lock()
			selected = append(selected, id)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	selections := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), selected...)
	}

	// An id prefix with one match switches straight to it.
	typeAndEnter(sim, "/resume abc9")
	waitForUI(t, app, "switched by id prefix", func() bool { return sh.activeSess == "abc999" })
	if got := selections(); len(got) != 1 || got[0] != "abc999" {
		t.Fatalf("selections = %v, want [abc999]", got)
	}
	if sh.sessionsPanel != nil {
		t.Fatal("a single match must not open the picker")
	}

	// A title substring, case-insensitive, switches too.
	typeAndEnter(sim, "/resume checks")
	waitForUI(t, app, "switched by title", func() bool { return sh.activeSess == "zzz11" })
	if got := selections(); len(got) != 2 || got[1] != "zzz11" {
		t.Fatalf("selections = %v, want [abc999 zzz11]", got)
	}

	// The active session (zzz11 since the last switch) is named again: nothing
	// to switch, and it says so.
	typeAndEnter(sim, "/resume checks")
	waitText(t, app, sim, "Already on PARITY checks")
	if got := selections(); len(got) != 2 {
		t.Fatalf("naming the active session must not switch: %v", got)
	}

	// Several matches: the picker opens pre-filtered to the text.
	typeAndEnter(sim, "/resume ABC")
	waitForUI(t, app, "picker open for several matches", func() bool { return sh.sessionsPanel != nil })
	waitText(t, app, sim, "Seat parity")
	waitNoText(t, app, sim, "PARITY checks")
	screen := uiText(t, app, sim)
	if !strings.Contains(screen, "abc") {
		t.Fatalf("the picker must show the argument in its filter box; screen:\n%s", screen)
	}
	if !strings.Contains(screen, "other thing") || !strings.Contains(screen, "2/4 sessions") {
		t.Fatalf("both abc sessions must be listed out of the 4 known; screen:\n%s", screen)
	}
	// The status line sits under the modal: read it from the shell.
	if got := uiEval(t, app, func() string { return sh.statusRaw }); got != "2 sessions match ABC" {
		t.Fatalf("status = %q, want the match count", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "picker closed", func() bool { return sh.sessionsPanel == nil })
	if got := selections(); len(got) != 2 {
		t.Fatalf("opening the picker must not switch: %v", got)
	}

	// No match: said in the status line, nothing opened, nothing switched.
	typeAndEnter(sim, "/resume nothing-like-this")
	waitText(t, app, sim, "No session matches nothing-like-this")
	if sh.sessionsPanel != nil || sh.activeSess != "zzz11" {
		t.Fatalf("no match opened the picker (%v) or switched (%s)", sh.sessionsPanel != nil, sh.activeSess)
	}

	// A bare /resume still opens the picker unfiltered.
	typeAndEnter(sim, "/resume")
	waitForUI(t, app, "bare /resume opens the picker", func() bool { return sh.sessionsPanel != nil })
	waitText(t, app, sim, "PARITY checks")
}
