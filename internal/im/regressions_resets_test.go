// resets regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue3562_test.go ----

func TestIssue3562_HealthySessionResetsBackoff(t *testing.T) {
	got := ircBackoffAfterDisconnect(120*time.Second, 2*time.Hour)
	if got != ircReconnectBackoff {
		t.Fatalf("healthy session must reset to base %v, got %v", ircReconnectBackoff, got)
	}

	if got := ircBackoffAfterDisconnect(120*time.Second, 60*time.Second); got != ircReconnectBackoff {
		t.Fatalf("threshold-long session must reset, got %v", got)
	}
}

func TestIssue3562_ShortSessionKeepsBackoff(t *testing.T) {
	if got := ircBackoffAfterDisconnect(40*time.Second, 5*time.Second); got != 40*time.Second {
		t.Fatalf("short session must keep accumulated backoff, got %v", got)
	}
	if got := ircBackoffAfterDisconnect(120*time.Second, 59*time.Second); got != 120*time.Second {
		t.Fatalf("just-under-threshold must keep cap, got %v", got)
	}
}

// ---- from zz_issue552_test.go ----

func TestIssue552D_StreamErrorResetsRoundBuffer(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("openai", "api", "test-model")
	prov := &daemonBridgeMetricsProvider{
		events: []provider.StreamEvent{
			{Type: provider.StreamEventText, Text: "LEFTOVER_HALF_SENTENCE"},
			{Type: provider.StreamEventError, Error: errors.New("boom")},
			{Type: provider.StreamEventDone},
		},
	}
	ag := agent.NewAgent(prov, tool.NewRegistry(), "", 3)
	mgr := NewManager()
	sink := &namedCaptureSink{name: "telegram"}
	mgr.RegisterSink(sink)
	mgr.currentBindings["telegram"] = &ChannelBinding{Adapter: "telegram", ChannelID: "ch1"}
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	bridge := NewDaemonBridge(mgr, ag, emitter, store, ses)
	defer bridge.Close()

	if err := bridge.SubmitInboundMessage(t.Context(), InboundMessage{
		Text:     "run",
		Envelope: Envelope{Adapter: "telegram", Platform: PlatformTelegram},
	}); err != nil {
		t.Fatalf("SubmitInboundMessage: %v", err)
	}

	time.Sleep(300 * time.Millisecond)

	var sawError, sawLeftover bool
	for _, ev := range sink.events() {
		if ev.Kind == OutboundEventText {
			if strings.Contains(ev.Text, "LEFTOVER_HALF_SENTENCE") {
				sawLeftover = true
			}

			if strings.Contains(ev.Text, "请求失败") {
				sawError = true
			}
		}
	}
	if !sawError {
		t.Error("expected the stream error to be emitted to IM")
	}
	if sawLeftover {
		t.Fatal("REGRESSION: failed round's partial text leaked into the IM bubble (#552-D)")
	}
}

// ---- from zz_issue5805_test.go ----

// #5805: completing a rebind (workspace switched to a different channel)
// must reset the QQ adapter's gateway session/seq state so the next
// reconnect identifies from scratch instead of resuming with a stale seq.
// The stale-seq resume made the server-side cursor skip the gap between
// bindings: messages in the window satisfied no push condition and sat
// undelivered. This anchor pins the reset to the rebind completion path.
func TestIssue5805QQRebindResetsGatewaySession(t *testing.T) {
	b, err := os.ReadFile("qq_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	// The reset must live inside the pairing-consumed branch and gate on
	// PairingKindRebind (plain binds to the same context must keep session).
	if !strings.Contains(src, "pairingResult.Kind == PairingKindRebind") {
		t.Fatal("#5805: rebind completion must gate the gateway session reset on PairingKindRebind")
	}
	if !strings.Contains(src, "binding rebound; resetting gateway session for identify") {
		t.Fatal("#5805: rebind completion must reset sessionID/lastSeq and force identify (closeWS)")
	}
}

// #5805 (audit half): the resume decision at handleHello must remain
// "session present -> resume", with the ONLY reset paths being
// handleInvalidSession(!resumable) and the rebind reset pinned above.
// If session reset is added anywhere else, revisit this anchor.
func TestIssue5805QQSessionResetPaths(t *testing.T) {
	b, err := os.ReadFile("qq_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	resets := strings.Count(src, "a.sessionID = \"\"")
	if resets < 2 {
		t.Fatalf("#5805: expected >=2 sessionID reset sites (invalid-session + rebind), got %d", resets)
	}
	// Resume must fall back to identify when the session was cleared, so the
	// rebind reset actually converges on a fresh identify.
	if !strings.Contains(src, "if sid == \"\" {\n\t\treturn a.sendIdentify()") {
		t.Fatal("#5805: sendResume must fall back to sendIdentify when sessionID is empty")
	}
}
