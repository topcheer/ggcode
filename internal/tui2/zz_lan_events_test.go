package tui2

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// Receipt and presence lines land in both places the legacy TUI had: the LAN
// chat panel's Events section and the main transcript as system rows (S4#34).
// They are never inbox items, and opening the panel still clears the unread
// count like the legacy TUI did.
func TestLANChatEventsInPanelAndTranscriptNotInbox(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "unread counted", func() bool { return sh.lanChatUnread == 1 })
	itemsBefore := uiEval(t, app, func() int { return len(sh.InboxItems()) })
	sh.InboundLANChatEvent("[LAN Chat] alice is online (from 10.0.0.5)")
	sh.InboundLANChatEvent("  [completed] abcd1234 from alice")
	waitForUI(t, app, "events recorded", func() bool { return len(sh.lanChatEvents) == 2 })
	waitForUI(t, app, "transcript rows added", func() bool {
		n := 0
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "is online") || strings.Contains(e.Text, "[completed]") {
				n++
			}
		}
		return n == 2
	})
	// Both rows are finished system rows, in order, with the panel's text.
	rows := uiEval(t, app, func() []Entry {
		var out []Entry
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "is online") || strings.Contains(e.Text, "[completed]") {
				out = append(out, *e)
			}
		}
		return out
	})
	if len(rows) != 2 || rows[0].Kind != EntrySystem || rows[1].Kind != EntrySystem || !rows[0].Done || !rows[1].Done {
		t.Fatalf("transcript rows = %+v, want two finished system rows", rows)
	}
	if rows[0].Text != "[LAN Chat] alice is online (from 10.0.0.5)" || rows[1].Text != "[completed] abcd1234 from alice" {
		t.Fatalf("transcript row texts = %q / %q (leading padding trimmed)", rows[0].Text, rows[1].Text)
	}
	if got := uiEval(t, app, func() int { return len(sh.InboxItems()) }); got != itemsBefore {
		t.Fatalf("inbox items after events = %d, want %d (receipts are not pending items)", got, itemsBefore)
	}
	if got := uiEval(t, app, func() int { return sh.lanChatUnread }); got != 1 {
		t.Fatalf("unread after events = %d, want unchanged 1", got)
	}

	// Panels push a route and touch render state: open it on the UI goroutine
	// like panel_keyboard_test.go does (review of #6187).
	uiEval(t, app, func() bool { sh.OpenLanChat(); return true })
	waitForUI(t, app, "panel open", func() bool { return sh.lanChatPanel != nil })
	if uiEval(t, app, func() int { return sh.lanChatUnread }) != 0 {
		t.Fatalf("unread after opening the panel = %d, want 0", sh.lanChatUnread)
	}
	waitText(t, app, sim, "Events (newest first)")
	waitText(t, app, sim, "[LAN Chat] alice is online (from")
}

// The panel's Events log stays capped while the transcript keeps every row.
func TestLANChatEventsPanelCappedTranscriptComplete(t *testing.T) {
	sh, app, _ := newLANInboxShell(t, &fakeLANInbox{})
	for i := 0; i < lanChatEventLimit+10; i++ {
		sh.InboundLANChatEvent(fmt.Sprintf("[LAN Chat] peer%d went offline", i))
	}
	waitForUI(t, app, "panel capped", func() bool { return len(sh.lanChatEvents) == lanChatEventLimit })
	got := uiEval(t, app, func() int {
		n := 0
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "went offline") {
				n++
			}
		}
		return n
	})
	if want := lanChatEventLimit + 10; got != want {
		t.Fatalf("transcript rows = %d, want %d", got, want)
	}
	// Newest-first panel: the oldest lines were dropped, the newest kept.
	first := uiEval(t, app, func() string { return sh.lanChatEvents[0] })
	last := uiEval(t, app, func() string { return sh.lanChatEvents[len(sh.lanChatEvents)-1] })
	if first == last || !strings.Contains(last, fmt.Sprintf("peer%d", lanChatEventLimit+9)) {
		t.Fatalf("panel ends = %q .. %q, want the newest kept", first, last)
	}
}

// A LAN event row never forces a scroll: the list keeps following while the
// view is at the bottom, and someone reading history is not yanked down.
func TestLANChatEventFollowsOnlyAtBottom(t *testing.T) {
	sh, app, _ := newLANInboxShell(t, &fakeLANInbox{})
	// Overflow the viewport on the UI thread.
	uiEval(t, app, func() bool {
		for i := 0; i < 40; i++ {
			s := fmt.Sprintf("line %d", i)
			sh.appendEntry(&Entry{Kind: EntrySystem, Text: s, Done: true}, true)
		}
		return true
	})
	waitForUI(t, app, "transcript overflows", func() bool { return sh.list.MaxOffset() > 0 })
	// Reading history: scrolled away from the bottom, a new row must not move
	// the view.
	uiEval(t, app, func() bool { sh.list.ScrollBy(-5); return true })
	before := uiEval(t, app, func() int { return sh.list.Offset() })
	maxBefore := uiEval(t, app, func() int { return sh.list.MaxOffset() })
	if before >= maxBefore {
		t.Fatalf("offset %d not scrolled away from the bottom (max %d)", before, maxBefore)
	}
	sh.InboundLANChatEvent("[LAN Chat] alice went offline")
	waitForUI(t, app, "row appended", func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "went offline") {
				return true
			}
		}
		return false
	})
	if after := uiEval(t, app, func() int { return sh.list.Offset() }); after != before {
		t.Fatalf("view moved from %d to %d on a new row while reading history", before, after)
	}
	// At the bottom: the view follows the new row.
	uiEval(t, app, func() bool { sh.list.ScrollToBottom(); return true })
	sh.InboundLANChatEvent("[LAN Chat] alice is online (from 10.0.0.5)")
	waitForUI(t, app, "second row appended", func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "is online") {
				return true
			}
		}
		return false
	})
	off, max := uiEval(t, app, func() int { return sh.list.Offset() }), uiEval(t, app, func() int { return sh.list.MaxOffset() })
	if off != max {
		t.Fatalf("view did not follow the new row at the bottom: offset %d, max %d", off, max)
	}
}

// The host's OnTurnStarted/OnTurnFinished hooks fire once per run with the
// outcome flags (LAN chat busy flag + completion receipts hang off them).
func TestOnTurnFinishedReportsOutcome(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if prompt == "fail" {
			return context.DeadlineExceeded
		}
		return nil
	}
	var started int
	var outcomes [][2]bool
	_ = New(Options{
		App: app, SessionName: "turn-finished", Backend: backend,
		OnTurnStart:    func() { started++ },
		OnTurnFinished: func(failed, canceled bool) { outcomes = append(outcomes, [2]bool{failed, canceled}) },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "fail")
	waitForUI(t, app, "first run finished", func() bool { return len(outcomes) == 1 })
	typeAndEnter(sim, "ok")
	waitForUI(t, app, "second run finished", func() bool { return len(outcomes) == 2 })
	if started != 2 {
		t.Fatalf("OnTurnStarted fired %d times, want 2", started)
	}
	if outcomes[0] != [2]bool{true, false} || outcomes[1] != [2]bool{false, false} {
		t.Fatalf("outcomes = %+v, want failed then ok", outcomes)
	}
}

// A host that composes a row from a template hands the template and its args
// to InboundLANChatEventf: the shell translates the template in its language
// (the zh catalog keys on the English wording) and fills it, so a zh shell
// renders zh receipt rows while the English shell renders the legacy text
// unchanged; an empty template records nothing (#6219 review). The presence
// rows (online / offline / rename) are no longer forwarded by the host and
// their catalog keys are gone: in a zh shell such a template now passes
// through in English, which pins the removal (owner decision, 2026-12-26).
func TestLANChatEventfTranslatesTheTemplate(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, _ := newLANInboxShell(t, inbox)
	sh.InboundLANChatEventf("  [delivered] %s from %s", "abcd1234", "alice")
	sh.InboundLANChatEventf("  [rejected] %s from %s: %s", "abcd1235", "bob", "busy")
	sh.InboundLANChatEventf("", "ignored")
	waitForUI(t, app, "en events recorded", func() bool { return len(sh.lanChatEvents) == 2 })
	events := uiEval(t, app, func() []string { return append([]string(nil), sh.lanChatEvents...) })
	if want := "[delivered] abcd1234 from alice|[rejected] abcd1235 from bob: busy"; strings.Join(events, "|") != want {
		t.Fatalf("en events = %q, want %q", events, want)
	}
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
	sh.InboundLANChatEventf("  [delivered] %s from %s", "abcd1234", "alice")
	sh.InboundLANChatEventf("[LAN Chat] %s is now known as %s", "alice", "alice2")
	sh.InboundLANChatEventf("[LAN Chat] %s went offline", "bob")
	sh.InboundLANChatEventf("[LAN Chat] %s is online (from %s)%s", "carol", "10.0.0.5", "")
	waitForUI(t, app, "zh events recorded", func() bool { return len(sh.lanChatEvents) == 6 })
	events = uiEval(t, app, func() []string { return append([]string(nil), sh.lanChatEvents...) })
	if want := "[已送达] abcd1234 来自 alice|[LAN Chat] alice is now known as alice2|[LAN Chat] bob went offline|[LAN Chat] carol is online (from 10.0.0.5)"; strings.Join(events[2:], "|") != want {
		t.Fatalf("zh events = %q, want %q", events[2:], want)
	}
}
