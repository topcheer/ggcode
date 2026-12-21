package tui2

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// A user who types the pairing code into the composer instead of the IM chat
// must not spend a model turn on it (#6168): the submission is answered in
// the transcript, the pairing dialog comes back, and no turn starts.
func TestTypedPairingCodeIsNotSentToTheModel(t *testing.T) {
	sim := newSim(t, 90, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	pending := &IMPairingInfo{Kind: "bind", Adapter: "ggid", Platform: "QQ", ChannelID: "c1", Code: "2557"}
	turns := make(chan string, 4)
	prompts := make(chan string, 4)
	backend := &fakeBackend{runFn: func(_ context.Context, _ string, _ TurnRequest) error {
		turns <- "turn"
		return nil
	}}
	sh := New(Options{
		App: app, SessionName: "im-pairing-code", Backend: backend,
		IMPairingProvider: func() *IMPairingInfo { return pending },
		OnUserPrompt:      func(text, _ string) { prompts <- text },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool { sh.Submit(" 2557 "); return true })
	// The transcript answer sits behind the modal, so read it from the shell.
	waitForUI(t, app, "pairing code answered in the transcript", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntrySystem && strings.Contains(e.Text, "That is the QQ pairing code") && strings.Contains(e.Text, "Send it in the QQ chat to confirm binding") {
				return true
			}
		}
		return false
	})
	// No user row: the code was never echoed as a prompt either.
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryUser && strings.TrimSpace(e.Text) == "2557" {
				t.Fatalf("pairing code echoed as a user prompt: %+v", e)
			}
		}
		return true
	})
	// The dialog is back on screen with the code, so the user sees where it goes.
	waitText(t, app, sim, "2   5   5   7")
	select {
	case p := <-prompts:
		t.Fatalf("pairing code reached OnUserPrompt (tunnel/IM mirror) as %q", p)
	case <-turns:
		t.Fatal("pairing code started a model turn")
	case <-time.After(300 * time.Millisecond):
	}

	// Anything that is not the code is an ordinary prompt.
	uiEval(t, app, func() bool { sh.Submit("hello"); return true })
	select {
	case p := <-prompts:
		if p != "hello" {
			t.Fatalf("OnUserPrompt = %q, want hello", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ordinary prompt never reached OnUserPrompt")
	}
	// Near misses are not intercepted: the code embedded in a sentence is
	// still a prompt for the model.
	uiEval(t, app, func() bool { sh.Submit("what does 2557 mean?"); return true })
	select {
	case p := <-prompts:
		if !strings.Contains(p, "2557") {
			t.Fatalf("OnUserPrompt = %q, want the sentence kept", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sentence containing the code never reached OnUserPrompt")
	}
}

// The dialog's Esc rejects the challenge, and the user who then types the
// code they just saw is still answered in the transcript, not sent to the
// model (#6168).
func TestTypedCodeAfterPairingDialogClosedIsStillIntercepted(t *testing.T) {
	sim := newSim(t, 90, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	pending := &IMPairingInfo{Kind: "bind", Adapter: "ggid", Platform: "QQ", ChannelID: "c1", Code: "4821"}
	prompts := make(chan string, 4)
	turns := make(chan string, 4)
	sh := New(Options{
		App: app, SessionName: "im-pairing-closed", Backend: &fakeBackend{runFn: func(context.Context, string, TurnRequest) error {
			turns <- "turn"
			return nil
		}},
		IMPairingProvider: func() *IMPairingInfo { return pending },
		OnUserPrompt:      func(text, _ string) { prompts <- text },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.HandleIMPairing(pending); return true })
	waitText(t, app, sim, "4   8   2   1")
	// Esc: the dialog closes and the challenge is gone.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "pairing dialog closed", func() bool { return sh.imPairing == nil })
	uiEval(t, app, func() bool { pending = nil; return true })

	uiEval(t, app, func() bool { sh.Submit("4821"); return true })
	waitForUI(t, app, "closed-code answer in the transcript", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntrySystem && strings.Contains(e.Text, "no longer pending") {
				return true
			}
		}
		return false
	})
	select {
	case p := <-prompts:
		t.Fatalf("stale pairing code reached OnUserPrompt as %q", p)
	case <-turns:
		t.Fatal("stale pairing code started a model turn")
	case <-time.After(300 * time.Millisecond):
	}
}

// The intercepted code must not survive as the session draft (review nit on
// #6169): every other Submit path clears it, so the digits would otherwise
// reappear in the composer after a session switch.
func TestTypedPairingCodeClearsTheDraft(t *testing.T) {
	sim := newSim(t, 90, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	pending := &IMPairingInfo{Kind: "bind", Adapter: "ggid", Platform: "QQ", ChannelID: "c1", Code: "2557"}
	sh := New(Options{
		App: app, SessionName: "draft-pairing-code", Backend: &fakeBackend{},
		DraftsDir:         t.TempDir(),
		IMPairingProvider: func() *IMPairingInfo { return pending },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.onComposerChange("2557"); sh.flushPendingDraft(); return true })
	path, err := sh.draftPathForSession("draft-pairing-code")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("draft was not written before submit: %v", err)
	}
	uiEval(t, app, func() bool { sh.Submit("2557"); return true })
	waitForUI(t, app, "draft cleared by the interception", func() bool {
		_, err := os.Stat(path)
		return os.IsNotExist(err)
	})
	// Same for the dismissed-code branch.
	uiEval(t, app, func() bool {
		pending = nil
		sh.imPairLastCode, sh.imPairLastAt = "2557", time.Now()
		sh.onComposerChange("2557")
		sh.flushPendingDraft()
		return true
	})
	waitForUI(t, app, "draft rewritten", func() bool {
		_, err := os.Stat(path)
		return err == nil
	})
	uiEval(t, app, func() bool { sh.Submit("2557"); return true })
	waitForUI(t, app, "draft cleared by the dismissed-code interception", func() bool {
		_, err := os.Stat(path)
		return os.IsNotExist(err)
	})
}

// Without a pending challenge the same digits are an ordinary prompt.
func TestTypedDigitsWithoutPendingPairingGoToTheModel(t *testing.T) {
	sim := newSim(t, 90, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	prompts := make(chan string, 2)
	sh := New(Options{
		App: app, SessionName: "im-pairing-none", Backend: &fakeBackend{},
		IMPairingProvider: func() *IMPairingInfo { return nil },
		OnUserPrompt:      func(text, _ string) { prompts <- text },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.Submit("2557"); return true })
	select {
	case p := <-prompts:
		if p != "2557" {
			t.Fatalf("OnUserPrompt = %q, want 2557", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("digits were swallowed without a pending pairing")
	}
}
