package tui2

import (
	"fmt"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSessionPickerSearchPreviewAndPinRenameActions(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var pins []string
	var renames []string
	opts := Options{
		App: app, SessionName: "Active", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Active", Detail: "demo · just now", Preview: "preview alpha"},
			{ID: "s2", Title: "Deploy notes", Detail: "demo · 1h ago", Preview: "deploy notes beta"},
		},
		ActiveSessionID: "s1",
		OnSessionPin: func(id string, pinned bool) error {
			mu.Lock()
			pins = append(pins, fmt.Sprintf("%s=%v", id, pinned))
			mu.Unlock()
			return nil
		},
		OnSessionRename: func(id, title string) error {
			mu.Lock()
			renames = append(renames, id+"="+title)
			mu.Unlock()
			return nil
		},
	}
	sh := New(opts)
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/sessions")
	waitText(t, app, sim, "Sessions (2)")
	waitText(t, app, sim, "preview: preview alpha")

	// Filter by preview content and select the second session.
	sim.InjectKeyBytes([]byte("beta"))
	waitForUI(t, app, "filter sessions by preview", func() bool {
		return sh.sessionsPanel != nil && len(sh.sessionsPanel.sel.Items) == 1
	})
	waitText(t, app, sim, "Deploy notes")
	waitText(t, app, sim, "preview: deploy notes beta")

	// Click Pin in the footer without switching sessions.
	clickText(t, sim, app, "Pin")
	waitForUI(t, app, "pin selected session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(pins) != 1 || pins[0] != "s2=true" {
			return false
		}
		for _, s := range sh.sessions {
			if s.ID == "s2" {
				return s.Pinned
			}
		}
		return false
	})
	if sh.activeSess != "s1" {
		t.Fatalf("pin should not switch active session, got %s", sh.activeSess)
	}

	// Click Rename, edit prefilled title, and verify callback id/title.
	clickText(t, sim, app, "Rename")
	waitText(t, app, sim, "Rename session")
	sim.InjectKeyBytes([]byte(" v2"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "rename selected session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(renames) == 1 && renames[0] == "s2=Deploy notes v2"
	})
	if got := uiEval(t, app, func() string {
		for _, s := range sh.sessions {
			if s.ID == "s2" {
				return s.Title
			}
		}
		return ""
	}); got != "Deploy notes v2" {
		t.Fatalf("renamed session title = %q", got)
	}
}
