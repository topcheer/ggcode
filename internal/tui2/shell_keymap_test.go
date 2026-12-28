package tui2

import (
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// TestShellKeymapGatedWhenHidden pins the fleet rule for shared chords: the
// keymap is application-wide and every panel binds the same keys, so a shell
// that is not the screen on display must not act on them (Shift+Tab once
// flipped a hidden agent's permission mode). App-level chords (the Room
// toggle) stay live on every shell.
func TestShellKeymapGatedWhenHidden(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	t.Cleanup(func() { app.Quit() })
	visible := false
	board, room := 0, 0
	sh := New(Options{App: app, SessionName: "hidden", Backend: &fakeBackend{}, NoFocus: true,
		IsVisible: func() bool { return visible },
		OnBoard:   func() bool { board++; return true },
		OnRoomToggle: func() bool {
			room++
			return true
		},
	})
	km := app.Keymap()
	// Hidden: the Board branch of Alt+B is app-level (the Room and the Board
	// hint it while this shell is hidden), like the Room toggle.
	if !km.Dispatch("bookmark.toggle") {
		t.Fatalf("the keymap must still know the chord")
	}
	if board != 1 {
		t.Fatalf("Alt+B must open the Board from a hidden shell, board calls = %d", board)
	}
	if !km.Dispatch("fleet.room_toggle") || room != 1 {
		t.Fatalf("the Room toggle is app-level: it must fire on a hidden shell (room = %d)", room)
	}
	// Shown: the same chord acts.
	visible = true
	km.Dispatch("bookmark.toggle")
	if board != 2 {
		t.Fatalf("a visible shell acts on its chords, board calls = %d", board)
	}
	_ = sh
}

// Without a fleet the bookmark is the shell's own action: a hidden shell must
// not bookmark, a shown one does (the keymap is application-wide).
func TestShellBookmarkGatedWhenHidden(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	t.Cleanup(func() { app.Quit() })
	visible := false
	sh := New(Options{App: app, SessionName: "bookmark", Backend: &fakeBackend{}, NoFocus: true,
		IsVisible: func() bool { return visible },
		OnBoard:   func() bool { return false },
	})
	sh.entries = []*Entry{{Kind: EntryAssistant, Text: "an answer"}}
	km := app.Keymap()
	km.Dispatch("bookmark.toggle")
	if sh.entries[0].Bookmarked {
		t.Fatal("a hidden shell must not bookmark")
	}
	visible = true
	km.Dispatch("bookmark.toggle")
	if !sh.entries[0].Bookmarked {
		t.Fatal("a visible shell bookmarks on Alt+B")
	}
}

// TestShellComposerText exposes the draft the landing rule checks.
func TestShellComposerText(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	t.Cleanup(func() { app.Quit() })
	sh := New(Options{App: app, SessionName: "draft", Backend: &fakeBackend{}, NoFocus: true})
	if got := sh.ComposerText(); got != "" {
		t.Fatalf("a fresh composer is empty, got %q", got)
	}
	sh.composer.SetValue("half-typed")
	if got := sh.ComposerText(); got != "half-typed" {
		t.Fatalf("ComposerText = %q, want the draft", got)
	}
	if sh.DialogOpen() {
		t.Fatal("no dialog is open on a fresh shell")
	}
}
