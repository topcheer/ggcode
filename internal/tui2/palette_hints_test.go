package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func newPaletteHintShell(t *testing.T) *Shell {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	return New(Options{App: app, SessionName: "palette", Backend: &fakeBackend{}})
}

func paletteItemByID(sh *Shell, id string) (string, bool) {
	for _, item := range sh.paletteSel.Items {
		if item.ID == id {
			return item.Description, true
		}
	}
	return "", false
}

func TestPaletteShowsShortcutHints(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.OpenPalette()
	desc, ok := paletteItemByID(sh, "session.new")
	if !ok {
		t.Fatal("session.new missing from palette")
	}
	if !strings.Contains(desc, "ctrl+n") {
		t.Fatalf("session.new description %q does not show ctrl+n", desc)
	}
	desc, ok = paletteItemByID(sh, "find.open")
	if !ok {
		t.Fatal("find.open missing from palette")
	}
	if !strings.Contains(desc, "ctrl+f") {
		t.Fatalf("find.open description %q does not show ctrl+f", desc)
	}
}

func TestPaletteRecentActionsFloatToTop(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.OpenPalette()
	sh.recordPaletteRecent("chat.clear")
	sh.filterPalette("")
	if len(sh.paletteSel.Items) == 0 {
		t.Fatal("palette has no items")
	}
	first := sh.paletteSel.Items[0]
	if first.ID != "chat.clear" {
		t.Fatalf("first palette item = %q, want recent chat.clear", first.ID)
	}
	if !strings.Contains(first.Description, "Recent") {
		t.Fatalf("recent item description %q lacks Recent marker", first.Description)
	}
	if !strings.Contains(first.Description, "ctrl+l") {
		t.Fatalf("recent item description %q lacks ctrl+l hint", first.Description)
	}
}

func TestPaletteRunRecordsRecent(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.OpenPalette()
	sh.runPalette("chat.clear")
	if len(sh.paletteRecent) == 0 || sh.paletteRecent[0] != "chat.clear" {
		t.Fatalf("paletteRecent = %v, want chat.clear first", sh.paletteRecent)
	}
}

func TestPaletteRecentListIsBoundedAndDeduplicated(t *testing.T) {
	sh := newPaletteHintShell(t)
	for _, id := range []string{"a", "b", "c", "a", "d", "e", "f"} {
		sh.recordPaletteRecent(id)
	}
	if len(sh.paletteRecent) != paletteRecentLimit {
		t.Fatalf("recent length = %d, want %d", len(sh.paletteRecent), paletteRecentLimit)
	}
	if sh.paletteRecent[0] != "f" {
		t.Fatalf("most recent = %q, want f", sh.paletteRecent[0])
	}
	seen := map[string]bool{}
	for _, id := range sh.paletteRecent {
		if seen[id] {
			t.Fatalf("duplicate recent id %q in %v", id, sh.paletteRecent)
		}
		seen[id] = true
	}
}
