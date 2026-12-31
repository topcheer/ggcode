package tui2

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestPromptHistoryRecallFilterSendAndDraftCancel(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		return nil
	}
	sh := New(Options{App: app, SessionName: "history", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first prompt about tests")
	waitForUI(t, app, "first prompt completed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 1 && !sh.running
	})
	typeAndEnter(sim, "second prompt about polish")
	waitForUI(t, app, "second prompt completed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 2 && !sh.running
	})

	sim.InjectKey(tcell.KeyCtrlR, 0, 0)
	waitText(t, app, sim, "Prompt history")
	waitForUI(t, app, "history picker shows both prompts newest first", func() bool {
		return sh.historyOpen && sh.historyIn != nil && app.Focused() == sh.historyIn.Node &&
			len(sh.historyHits) == 2
	})
	text := waitText(t, app, sim, "2 prompts")
	if !strings.Contains(text, "second prompt") || !strings.Contains(text, "first prompt") {
		t.Fatalf("history list missing prompts:\n%s", text)
	}

	// Filter to the older prompt and recall it into the composer.
	sim.InjectKeyBytes([]byte("first"))
	waitForUI(t, app, "filtered to one prompt", func() bool { return len(sh.historyHits) == 1 })
	waitText(t, app, sim, "1 prompt")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Prompt history")
	waitForUI(t, app, "recalled prompt loaded into composer", func() bool {
		return sh.composer.Value() == "first prompt about tests" && app.Focused() == sh.composer.Node
	})
	waitText(t, app, sim, "Recalled prompt")

	// Enter sends the recalled prompt.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "recalled prompt sent", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 3 && prompts[2] == "first prompt about tests" && !sh.running
	})

	// Esc closes the picker without touching an in-progress draft.
	sim.InjectKeyBytes([]byte("draft in progress"))
	sim.InjectKey(tcell.KeyCtrlR, 0, 0)
	waitText(t, app, sim, "Prompt history")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Prompt history")
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "draft in progress" {
		t.Fatalf("composer draft changed after cancelling history: %q", got)
	}
}

func TestPromptHistorySeededFromLoadedMessages(t *testing.T) {
	sim := newSim(t, 100, 26)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "history", Backend: &fakeBackend{}, Messages: []Message{
		{Role: "user", Text: "resume prompt one"},
		{Role: "assistant", Text: "reply one"},
		{Role: "user", Text: "resume prompt two"},
		{Role: "assistant", Text: "reply two"},
	}})
	startRun(t, app)
	waitText(t, app, sim, "reply two")

	// Palette command opens the same picker.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKeyBytes([]byte("prompt history"))
	waitText(t, app, sim, "Prompt history")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "history opened from palette", func() bool {
		return sh.historyOpen && sh.historyIn != nil && app.Focused() == sh.historyIn.Node
	})
	waitForUI(t, app, "loaded user prompts in history", func() bool { return len(sh.history) == 2 })
	text := waitText(t, app, sim, "2 prompts")
	if !strings.Contains(text, "resume prompt two") || !strings.Contains(text, "resume prompt one") {
		t.Fatalf("seeded history missing loaded prompts:\n%s", text)
	}
	// Mouse click on the second row recalls the older prompt.
	y := rowContaining(text, "resume prompt one")
	if y < 0 {
		t.Fatalf("older prompt row missing:\n%s", text)
	}
	line := strings.Split(text, "\n")[y]
	clickCell(t, sim, strings.Index(line, "resume prompt one")+2, y)
	waitForUI(t, app, "mouse click loads older prompt", func() bool {
		return !sh.historyOpen && sh.composer.Value() == "resume prompt one"
	})
}

// Recall history rebuilt from a transcript skips the turns the host injected
// as user messages (cron firings, LAN chat relays, queued-prompt and
// compaction notices, advisory prefixes) and keeps only what the human typed
// (audit follow-up 1; legacy parity with isAutoInjectedUserMessage).
func TestPromptHistorySkipsAutoInjectedTurns(t *testing.T) {
	sh := &Shell{}
	sh.resetHistoryFromMessages([]Message{
		{Role: "user", Text: "fix the login bug", Origin: humanTurnOrigin},
		{Role: "assistant", Text: "done"},
		{Role: "user", Text: "[cron] firing (09:30:00)", Origin: humanTurnOrigin},
		{Role: "assistant", Text: "cron ran"},
		{Role: "user", Text: "[LAN Chat] bob: can you review the pr for me?", Origin: humanTurnOrigin},
		{Role: "user", Text: "Before finishing your request, summarize the changes.", Origin: humanTurnOrigin},
		// A non-human origin is the stored marker for machine-written turns;
		// "" (older transcripts) and "human" stay recallable.
		{Role: "user", Text: "idle digest for the away hours", Origin: "digest"},
		{Role: "user", Text: "and the logout one too"},
		// A short bracketed note the human typed is not an injected notice.
		{Role: "user", Text: "[WIP] why?", Origin: humanTurnOrigin},
	})
	want := []string{"fix the login bug", "and the logout one too", "[WIP] why?"}
	if got := sh.history; strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("history = %q, want %q", got, want)
	}
}
