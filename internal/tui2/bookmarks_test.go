package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestBookmarkToggleAndHeader(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.entries = []*Entry{
		{Kind: EntryUser, Text: "question", Done: true},
		{Kind: EntryAssistant, Text: "answer", Done: true},
	}
	sh.toggleBookmarkLatest()
	if !sh.entries[1].Bookmarked {
		t.Fatal("latest assistant response was not bookmarked")
	}
	if got := sh.entryHeader(sh.entries[1]); !strings.Contains(got, "★") {
		t.Fatalf("header = %q, want bookmark marker", got)
	}
	sh.toggleBookmarkLatest()
	if sh.entries[1].Bookmarked {
		t.Fatal("bookmark was not removed on second toggle")
	}
}

func TestBookmarkSlashAndPanelJump(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:         app,
		SessionName: "bookmarks",
		Backend:     &fakeBackend{},
		Messages: []Message{
			{Role: "user", Text: "explain bookmarks"},
			{Role: "assistant", Text: "a saved answer"},
			{Role: "user", Text: "another question"},
			{Role: "assistant", Text: "the newest answer"},
		},
	})
	startRun(t, app)

	typeAndEnter(sim, "/bookmark")
	waitForUI(t, app, "latest response bookmarked", func() bool {
		return len(sh.entries) > 0 && sh.entries[len(sh.entries)-1].Bookmarked
	})

	typeAndEnter(sim, "/bookmarks")
	waitText(t, app, sim, "Bookmarks")
	waitText(t, app, sim, "Saved responses")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "bookmark panel closes after jump", func() bool { return sh.liveTopLayer() == nil })
}

func TestBookmarkNote(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.entries = []*Entry{
		{Kind: EntryUser, Text: "question", Done: true},
		{Kind: EntryAssistant, Text: "answer", Done: true},
	}
	sh.bookmarkLatest("important detail")
	if !sh.entries[1].Bookmarked || sh.entries[1].BookmarkNote != "important detail" {
		t.Fatalf("bookmark note not saved: %+v", sh.entries[1])
	}
	if header := sh.entryHeader(sh.entries[1]); !strings.Contains(header, "important detail") {
		t.Fatalf("bookmark note not shown in header: %q", header)
	}
	sh.toggleBookmarkLatest()
	if sh.entries[1].Bookmarked || sh.entries[1].BookmarkNote != "" {
		t.Fatalf("bookmark note not cleared: %+v", sh.entries[1])
	}
}
