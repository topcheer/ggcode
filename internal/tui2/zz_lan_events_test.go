package tui2

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// Receipt and presence lines go to the LAN chat panel's Events section, not
// the transcript; opening the panel clears the unread count like the legacy
// TUI did.
func TestLANChatEventsShownInPanelAndPanelClearsUnread(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "unread counted", func() bool { return sh.lanChatUnread == 1 })
	sh.InboundLANChatEvent("[LAN Chat] alice is online (from 10.0.0.5)")
	sh.InboundLANChatEvent("  [completed] abcd1234 from alice")
	waitForUI(t, app, "events recorded", func() bool { return len(sh.lanChatEvents) == 2 })
	for _, e := range sh.entries {
		if strings.Contains(e.Text, "is online") || strings.Contains(e.Text, "[completed]") {
			t.Fatalf("event leaked into the transcript: %q", e.Text)
		}
	}

	// Panels push a route and touch render state: open it on the UI goroutine
	// like panel_keyboard_test.go does (review of #6187).
	uiEval(t, app, func() bool { sh.OpenLanChat(); return true })
	waitForUI(t, app, "panel open", func() bool { return sh.lanChatPanel != nil })
	if sh.lanChatUnread != 0 {
		t.Fatalf("unread after opening the panel = %d, want 0", sh.lanChatUnread)
	}
	waitText(t, app, sim, "Events (newest first)")
	waitText(t, app, sim, "[LAN Chat] alice is online (from")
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
