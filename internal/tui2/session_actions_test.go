package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func openPaletteCommand(t *testing.T, sim tcell.SimulationScreen, app *opentui.App, query string) {
	t.Helper()
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKeyBytes([]byte(query))
	waitText(t, app, sim, query)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
}

func TestRenameSessionDialogValidationAndPersistenceCallback(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var calls []string
	sh := New(Options{
		App: app, SessionName: "Old title", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Old title", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "s2", Title: "Second session", Detail: "demo", UpdatedAt: time.Now()},
		},
		ActiveSessionID: "s1",
		OnSessionRename: func(id, title string) error {
			mu.Lock()
			calls = append(calls, id+"="+title)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Old title")

	openPaletteCommand(t, sim, app, "rename current session")
	waitText(t, app, sim, "Rename session")
	waitForUI(t, app, "rename dialog focused with current title", func() bool {
		return sh.renameOpen && sh.renameIn != nil && app.Focused() == sh.renameIn.Node &&
			sh.renameIn.Value() == "Old title"
	})
	// Empty title is rejected and keeps the dialog open.
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitText(t, app, sim, "Title cannot be empty")
	waitForUI(t, app, "rename dialog stays open after empty submit", func() bool {
		return sh.renameOpen && sh.renameIn != nil && sh.renameIn.Value() == ""
	})
	mu.Lock()
	if len(calls) != 0 {
		t.Fatalf("callback called for empty title: %v", calls)
	}
	mu.Unlock()

	sim.InjectKeyBytes([]byte("Fresh title"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Rename session")
	waitForUI(t, app, "rename applied to UI and callback", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 1 && calls[0] == "s1=Fresh title" && !sh.renameOpen &&
			sh.activeSession().Title == "Fresh title" && sh.headerTitle.Value == "Fresh title"
	})
	waitText(t, app, sim, "Renamed session to Fresh title")
	if got := uiEval(t, app, func() string { return sh.sessions[1].Title }); got != "Second session" {
		t.Fatalf("non-active session changed: %q", got)
	}
	waitForUI(t, app, "composer focus restored after rename", func() bool {
		return app.Focused() == sh.composer.Node
	})
}

func TestDeleteSessionConfirmCancelKeyboardAndCallback(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var deleted []string
	sh := New(Options{
		App: app, SessionName: "Danger zone", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "Danger zone", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "s2", Title: "Keep me", Detail: "demo", UpdatedAt: time.Now()},
		},
		ActiveSessionID: "s1",
		OnSessionDelete: func(id string) error {
			mu.Lock()
			deleted = append(deleted, id)
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Danger zone")

	openPaletteCommand(t, sim, app, "delete current session")
	text := waitText(t, app, sim, "Delete session")
	if !strings.Contains(text, "This permanently removes") {
		t.Fatalf("delete confirmation missing warning:\n%s", text)
	}
	waitForUI(t, app, "delete dialog open", func() bool { return sh.deleteSess != nil })
	// Esc cancels without invoking the callback.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Delete session")
	waitForUI(t, app, "delete dialog closed on esc", func() bool { return sh.deleteSess == nil })
	mu.Lock()
	if len(deleted) != 0 {
		t.Fatalf("callback called after esc: %v", deleted)
	}
	mu.Unlock()

	// Reopen and press y to confirm.
	openPaletteCommand(t, sim, app, "delete current session")
	waitText(t, app, sim, "Delete session")
	waitForUI(t, app, "delete dialog reopened", func() bool { return sh.deleteSess != nil })
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	waitForUI(t, app, "delete confirmed via y", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(deleted) == 1 && deleted[0] == "s1" && sh.deleteSess == nil
	})
	waitNoText(t, app, sim, "Delete session")
	waitForUI(t, app, "composer focus after delete", func() bool {
		return app.Focused() == sh.composer.Node
	})
}

func TestDeleteSessionLocalFallbackMouseAndLastSession(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "Local one", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "l1", Title: "Local one", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "l2", Title: "Local two", Detail: "demo", UpdatedAt: time.Now()},
		},
		ActiveSessionID: "l1",
	})
	startRun(t, app)
	waitText(t, app, sim, "Local one")

	openPaletteCommand(t, sim, app, "delete current session")
	text := waitText(t, app, sim, "Delete session")
	// Click the Delete button in the footer row that also holds Cancel.
	lines := strings.Split(text, "\n")
	btnY := -1
	for i, line := range lines {
		if strings.Contains(line, "Cancel") && strings.Contains(line, "Delete") {
			btnY = i
			if x := strings.Index(line, "Delete"); x >= 0 {
				clickCell(t, sim, x+2, i)
			}
			break
		}
	}
	if btnY < 0 {
		t.Fatalf("delete footer buttons missing:\n%s", text)
	}
	waitForUI(t, app, "local fallback switches to remaining session", func() bool {
		return sh.deleteSess == nil && len(sh.sessions) == 1 && sh.activeSess == "l2" &&
			sh.activeSession().Title == "Local two"
	})
	waitText(t, app, sim, "Local two")
	waitText(t, app, sim, "Deleted session Local one")

	// Deleting the only session creates a fresh local session.
	openPaletteCommand(t, sim, app, "delete current session")
	waitText(t, app, sim, "Delete session")
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	waitForUI(t, app, "last session replaced by fresh local session", func() bool {
		return sh.deleteSess == nil && len(sh.sessions) == 1 && sh.activeSess == "local-1" &&
			sh.activeSession().Title == "New session"
	})
	if entries := uiEval(t, app, func() int { return len(sh.entries) }); entries != 0 {
		t.Fatalf("transcript not cleared after deleting last session: %d entries", entries)
	}
}

func TestSessionPinUnpinPaletteAndSlash(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var calls []string
	sh := New(Options{
		App: app, SessionName: "Pinny", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "p1", Title: "Pinny", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "p2", Title: "Other", Detail: "demo", UpdatedAt: time.Now()},
		},
		ActiveSessionID: "p1",
		OnSessionPin: func(id string, pinned bool) error {
			mu.Lock()
			calls = append(calls, fmt.Sprintf("%s=%v", id, pinned))
			mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Pinny")

	openPaletteCommand(t, sim, app, "pin current session")
	waitForUI(t, app, "palette pins active session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 1 && calls[0] == "p1=true" &&
			sh.activeSession().Pinned && sh.sessions[0].Pinned
	})
	waitText(t, app, sim, "★ Pinny")
	waitText(t, app, sim, "Session pinned")

	openPaletteCommand(t, sim, app, "unpin current session")
	waitForUI(t, app, "palette unpins active session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 2 && calls[1] == "p1=false" &&
			!sh.activeSession().Pinned && !sh.sessions[0].Pinned
	})
	waitNoText(t, app, sim, "★ Pinny")
	waitText(t, app, sim, "Session unpinned")

	typeAndEnter(sim, "/pin")
	waitForUI(t, app, "/pin pins active session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 3 && calls[2] == "p1=true" && sh.activeSession().Pinned
	})
	waitForUI(t, app, "composer focused after /pin", func() bool {
		return app.Focused() == sh.composer.Node
	})
	typeAndEnter(sim, "/unpin")
	waitForUI(t, app, "/unpin unpins active session", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 4 && calls[3] == "p1=false" && !sh.activeSession().Pinned
	})
}
