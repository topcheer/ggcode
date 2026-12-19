package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/opentui"
)

// startTUI2App runs the opentui loop for a cmd-level shell test. With the loop
// running every Shell.ui() callback is serialized on the UI thread; without it
// they run inline on the caller's goroutine and race the test goroutine.
func startTUI2App(t *testing.T, app *opentui.App) {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app.Run failed before ready: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app.Run not ready in time")
	}
	t.Cleanup(func() {
		app.Quit()
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
			t.Error("app.Run did not exit after Quit")
		}
	})
}

// The IM bridge must not let a late "y" approve the next request: a reply that
// was received before the current prompt appeared, or a bare approval token
// right after the previous prompt closed, is dropped with a notice instead.
func TestIMBridgeDropsStaleApprovalReplies(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	submitted := make(chan string, 4)
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "stale-approval",
		OnSubmit:     func(text string) { submitted <- text },
		OnUserPrompt: func(string, string) {},
	})
	startTUI2App(t, app)
	decisions := make(chan permission.Decision, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { decisions <- sh.RequestApproval(ctx, "bash", `{"command":"ls"}`) }()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if open, _, _ := sh.ApprovalTimeline(); open {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval dialog did not open")
		}
		time.Sleep(5 * time.Millisecond)
	}
	open, openedAt, resolvedAt := sh.ApprovalTimeline()
	if !open || openedAt.IsZero() || !resolvedAt.IsZero() {
		t.Fatalf("timeline while open = (%v, %v, %v); want open with openedAt set and nothing resolved", open, openedAt, resolvedAt)
	}

	sink := &recordingSink{}
	bridge := &tui2IMBridge{shell: func() *tui2.Shell { return sh }, emitter: sink, lang: "en"}
	inbound := func(text string, receivedAt time.Time) im.InboundMessage {
		return im.InboundMessage{Text: text, Envelope: im.Envelope{Adapter: "ggcode03", ReceivedAt: receivedAt}}
	}

	// Received before the prompt appeared: an answer to an earlier one.
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("y", openedAt.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-decisions:
		t.Fatalf("stale reply resolved the current approval: %v", d)
	default:
	}
	if open, _, _ := sh.ApprovalTimeline(); !open {
		t.Fatal("approval must stay pending after a stale reply")
	}
	if len(sink.texts) != 1 || !strings.Contains(sink.texts[0], "ignored") {
		t.Fatalf("stale reply should tell the sender it was ignored, got %q", sink.texts)
	}

	// A fresh reply answers the pending prompt.
	if err := bridge.SubmitInboundMessage(ctx, inbound("y", time.Now())); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-decisions:
		if d != permission.Allow {
			t.Fatalf("fresh reply resolved to %v, want allow", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fresh reply did not resolve the approval")
	}
	open, _, resolvedAt = sh.ApprovalTimeline()
	if open || resolvedAt.IsZero() {
		t.Fatalf("timeline after resolution = (%v, %v); want closed with resolvedAt set", open, resolvedAt)
	}

	// Bare approval token right after the prompt closed: dropped, not a prompt.
	prevWindow := imStaleReplyWindow
	imStaleReplyWindow = 400 * time.Millisecond
	t.Cleanup(func() { imStaleReplyWindow = prevWindow })
	sink.texts = nil
	if err := bridge.SubmitInboundMessage(ctx, inbound("y", time.Now())); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-submitted:
		t.Fatalf("bare approval token inside the stale window became a prompt: %q", p)
	case <-time.After(150 * time.Millisecond):
	}
	if len(sink.texts) != 1 || !strings.Contains(sink.texts[0], "ignored") {
		t.Fatalf("dropped bare token should be explained to the sender, got %q", sink.texts)
	}

	// Once the window has passed the same text is an ordinary message.
	time.Sleep(450 * time.Millisecond)
	if err := bridge.SubmitInboundMessage(ctx, inbound("y", time.Now())); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-submitted:
		if p != "y" {
			t.Fatalf("submitted %q, want the plain message", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reply after the stale window should be submitted as a new message")
	}
}
