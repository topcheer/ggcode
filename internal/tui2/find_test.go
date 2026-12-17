package tui2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestFindInTranscriptJumpsHighlightsAndNavigates(t *testing.T) {
	msgs := make([]Message, 0, 30)
	for i := 0; i < 30; i++ {
		msgs = append(msgs, Message{Role: "assistant", Text: fmt.Sprintf("filler line %02d with enough words to wrap onto a couple of transcript lines for scrolling", i)})
	}
	msgs[2] = Message{Role: "user", Text: "needle first occurrence in the question"}
	msgs[20] = Message{Role: "assistant", Text: "this answer mentions Needle second occurrence"}
	sim := newSim(t, 100, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "find", Backend: &fakeBackend{}, Messages: msgs})
	startRun(t, app)
	initialOffset := uiEval(t, app, func() int { return sh.list.Offset() })
	if initialOffset <= 0 {
		t.Fatalf("expected initial transcript scrolled to bottom, offset=%d", initialOffset)
	}

	sim.InjectKey(tcell.KeyCtrlF, 0, 0)
	waitText(t, app, sim, "Find in transcript")
	sim.InjectKeyBytes([]byte("needle"))
	waitForUI(t, app, "two transcript matches", func() bool { return len(sh.findHits) == 2 })
	text := waitText(t, app, sim, "2 matches")
	if !strings.Contains(text, "ASSISTANT") || !strings.Contains(text, "needle") {
		t.Fatalf("find results missing role/snippet:\n%s", text)
	}
	// Results are newest-first: index 20 then 2. Down selects the older hit.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "second match selected", func() bool {
		return sh.findSel != nil && sh.findSel.SelectedIndex() == 1
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Find in transcript")
	waitForUI(t, app, "older match highlighted and scrolled into view", func() bool {
		return sh.entries[2].Highlighted && !sh.entries[20].Highlighted && sh.list.Offset() < initialOffset
	})
	waitText(t, app, sim, "Match 2/2")
	waitForUI(t, app, "composer focus restored after find", func() bool {
		return app.Focused() == sh.composer.Node
	})

	// Re-opening and jumping to the newest hit moves the highlight again.
	sim.InjectKey(tcell.KeyCtrlF, 0, 0)
	waitText(t, app, sim, "Find in transcript")
	sim.InjectKeyBytes([]byte("NEEDLE"))
	waitForUI(t, app, "case-insensitive matches", func() bool { return len(sh.findHits) == 2 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "newest match highlighted, old one cleared", func() bool {
		return sh.entries[20].Highlighted && !sh.entries[2].Highlighted
	})
}

func TestFindInTranscriptNoMatchesAndPaletteEntry(t *testing.T) {
	sim := newSim(t, 100, 26)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "find", Backend: &fakeBackend{}, Messages: []Message{
		{Role: "user", Text: "hello world"},
		{Role: "assistant", Text: "general kenobi"},
	}})
	startRun(t, app)
	waitText(t, app, sim, "general kenobi")

	// Open Find through the command palette.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKeyBytes([]byte("find in transcript"))
	waitText(t, app, sim, "Find in transcript")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "find dialog opened and focused via palette", func() bool {
		return sh.findOpen && sh.findIn != nil && app.Focused() == sh.findIn.Node
	})
	waitText(t, app, sim, "Type to search")
	sim.InjectKeyBytes([]byte("does-not-exist"))
	waitText(t, app, sim, "No matches")
	if hits := uiEval(t, app, func() int { return len(sh.findHits) }); hits != 0 {
		t.Fatalf("expected zero hits, got %d", hits)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0) // harmless on empty result list
	if !uiEval(t, app, func() bool { return sh.findOpen }) {
		t.Fatal("empty-result Enter should not close the search modal")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Find in transcript")
	waitForUI(t, app, "composer focus after closing empty search", func() bool {
		return app.Focused() == sh.composer.Node
	})
}
