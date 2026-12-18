package im

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// Regression: an inbound PrivateClaw E2E frame that decrypted cleanly was
// acted on unconditionally. The relay sees every envelope and can re-send one
// verbatim, so a captured user_message ran twice, a replayed client_hello
// re-triggered the welcome, and a replayed session_close killed a live
// session. The frame already carries a timestamp (sentAt) and a nonce
// (messageId / clientMessageId), so the adapter now enforces a ±window on the
// former and (session, sender, nonce) uniqueness on the latter - no wire
// format change.

func TestPCReplayGuardRejectsDuplicateNonce(t *testing.T) {
	var g pcReplayGuard
	now := pcNowISO()
	if err := g.check("sess", "app-1", "m-1", now); err != nil {
		t.Fatalf("first delivery must pass: %v", err)
	}
	if err := g.check("sess", "app-1", "m-1", now); err == nil {
		t.Fatal("BUG: the same (session, sender, nonce) was accepted twice")
	}
	// The key is scoped: another nonce / sender / session is a new frame.
	if err := g.check("sess", "app-1", "m-2", now); err != nil {
		t.Fatalf("new nonce must pass: %v", err)
	}
	if err := g.check("sess", "app-2", "m-1", now); err != nil {
		t.Fatalf("new sender must pass: %v", err)
	}
	if err := g.check("sess-2", "app-1", "m-1", now); err != nil {
		t.Fatalf("new session must pass: %v", err)
	}
}

func TestPCReplayGuardTimestampWindow(t *testing.T) {
	stamp := func(d time.Duration) string {
		return time.Now().UTC().Add(d).Format("2006-01-02T15:04:05.000Z")
	}
	for _, tc := range []struct {
		name   string
		sentAt string
		ok     bool
	}{
		{"fresh", stamp(0), true},
		{"slightly old (transit delay)", stamp(-pcReplayWindow + 30*time.Second), true},
		{"slightly ahead (sender clock skew)", stamp(pcReplayWindow - 30*time.Second), true},
		{"too old", stamp(-pcReplayWindow - time.Second), false},
		{"too far in the future", stamp(pcReplayWindow + time.Second), false},
		// Compatibility: an older peer that omits or mis-formats the
		// timestamp is not window-checked (dedupe still applies).
		{"empty", "", true},
		{"unparseable", "yesterday", true},
	} {
		var g pcReplayGuard
		err := g.check("sess", "app", "nonce", tc.sentAt)
		if tc.ok && err != nil {
			t.Errorf("%s: want accepted, got %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: BUG stale/future frame accepted", tc.name)
		}
	}
}

// A stale-dated frame must be rejected even when its nonce is new, and must
// not poison the cache (the nonce stays unseen).
func TestPCReplayGuardStaleFrameRejectedBeforeDedupe(t *testing.T) {
	var g pcReplayGuard
	stale := time.Now().UTC().Add(-30 * time.Minute).Format(time.RFC3339)
	if err := g.check("sess", "app", "n", stale); err == nil {
		t.Fatal("BUG: stale frame accepted")
	}
	if err := g.check("sess", "app", "n", pcNowISO()); err != nil {
		t.Fatalf("nonce of the rejected stale frame must not be recorded: %v", err)
	}
}

func TestPCReplayGuardCacheIsBounded(t *testing.T) {
	var g pcReplayGuard
	now := pcNowISO()
	for i := 0; i < pcReplaySeenMax+100; i++ {
		if err := g.check("sess", "app", fmt.Sprintf("n-%d", i), now); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	g.mu.Lock()
	size := len(g.seen)
	g.mu.Unlock()
	if size > pcReplaySeenMax {
		t.Fatalf("dedupe cache grew to %d, cap is %d", size, pcReplaySeenMax)
	}
	// The oldest entries were evicted: they read as unseen again (their
	// timestamp has not aged out, so only eviction can explain it).
	if err := g.check("sess", "app", "n-0", now); err != nil {
		t.Fatalf("oldest entry was not evicted: %v", err)
	}
	// The newest are still remembered.
	if err := g.check("sess", "app", fmt.Sprintf("n-%d", pcReplaySeenMax+99), now); err == nil {
		t.Fatal("newest entry was evicted")
	}
}

// The payload is covered by the GCM tag, the envelope is not (only the
// session id is the AAD). A relay rewriting the envelope's plaintext
// messageId/sentAt must not mint a fresh identity for a captured frame, so
// the payload fields take precedence; the envelope is the fallback for
// kinds that carry none (client_hello, session_close).
func TestPCFrameIdentityPrefersAuthenticatedPayload(t *testing.T) {
	env := &pcEncryptedEnvelope{MessageID: "env-id", SentAt: "2000-01-01T00:00:00.000Z"}
	sender, nonce, sentAt := pcFrameIdentity(pcPayload{
		"appId": "app-1", "clientMessageId": "cm-1", "messageId": "msg-1", "sentAt": "2026-01-01T00:00:00.000Z",
	}, env)
	if sender != "app-1" || nonce != "cm-1" || sentAt != "2026-01-01T00:00:00.000Z" {
		t.Fatalf("payload fields must win, got sender=%q nonce=%q sentAt=%q", sender, nonce, sentAt)
	}
	if _, nonce, _ := pcFrameIdentity(pcPayload{"appId": "app-1", "messageId": "msg-1"}, env); nonce != "msg-1" {
		t.Fatalf("messageId must be the nonce when clientMessageId is absent, got %q", nonce)
	}
	sender, nonce, sentAt = pcFrameIdentity(pcPayload{"appId": "app-1"}, env)
	if sender != "app-1" || nonce != "env-id" || sentAt != env.SentAt {
		t.Fatalf("envelope must be the fallback, got sender=%q nonce=%q sentAt=%q", sender, nonce, sentAt)
	}
}

type pcReplayBridge struct {
	mu   sync.Mutex
	seen []InboundMessage
}

func (b *pcReplayBridge) SubmitInboundMessage(_ context.Context, msg InboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen = append(b.seen, msg)
	return nil
}

func (b *pcReplayBridge) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.seen)
}

// newPCReplayHarness wires an adapter with one live session and a bound
// channel so a decrypted user_message reaches the bridge.
func newPCReplayHarness(t *testing.T) (*pcAdapter, *pcSession, *pcReplayBridge) {
	t.Helper()
	key, err := pcGenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "sess-replay"
	sess := newPCSession(PCInvite{Version: 1, SessionID: sessionID, SessionKey: key}, "label", false, time.Now().Add(time.Hour))

	ws := t.TempDir()
	mgr := NewManager()
	bridge := &pcReplayBridge{}
	mgr.SetBridge(bridge)
	mgr.BindSession(SessionBinding{Workspace: ws, SessionID: "s1"})
	mgr.RegisterSink(&namedCaptureSink{name: "_pc_builtin"})
	mgr.currentBindings["_pc_builtin"] = &ChannelBinding{Adapter: "_pc_builtin", Platform: PlatformPrivateClaw, ChannelID: sessionID, Workspace: ws, LastSessionID: "s1"}

	adapter, err := newPCAdapter("_pc_builtin", config.IMConfig{}, config.IMAdapterConfig{Enabled: true, Platform: string(PlatformPrivateClaw)}, mgr, NewMemoryPCSessionStore())
	if err != nil {
		t.Fatal(err)
	}
	adapter.sessions.Store(sessionID, sess)
	return adapter, sess, bridge
}

func pcUserFrame(t *testing.T, sess *pcSession, text, clientMessageID, sentAt string) *pcEncryptedEnvelope {
	t.Helper()
	payload := pcPayload{"kind": pcKindUserMessage, "text": text, "appId": "app-1", "clientMessageId": clientMessageID}
	if sentAt != "" {
		payload["sentAt"] = sentAt
	}
	env, err := pcEncryptPayload(sess.Invite.SessionID, sess.Invite.SessionKey, payload)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func historyLen(sess *pcSession) int {
	sess.mu.RLock()
	defer sess.mu.RUnlock()
	return len(sess.History)
}

func TestPCHandleRelayFrameDropsReplayedFrame(t *testing.T) {
	adapter, sess, bridge := newPCReplayHarness(t)
	const sessionID = "sess-replay"

	env := pcUserFrame(t, sess, "run this", "cm-1", pcNowISO())
	adapter.handleRelayFrame(sessionID, env)
	if got := bridge.count(); got != 1 {
		t.Fatalf("first delivery must reach the bridge once, got %d", got)
	}
	if got := historyLen(sess); got != 1 {
		t.Fatalf("first delivery must be in the history once, got %d", got)
	}

	// The relay re-sends the captured frame verbatim: dropped before any
	// handler runs (history is appended before the manager's own dedupe, so
	// history length is the signal that the adapter dropped it).
	adapter.handleRelayFrame(sessionID, env)
	if got := historyLen(sess); got != 1 {
		t.Fatalf("BUG: replayed frame processed again (history=%d, bridge=%d)", got, bridge.count())
	}
	if got := bridge.count(); got != 1 {
		t.Fatalf("BUG: replayed frame reached the bridge again (%d)", got)
	}

	// The relay re-sends it with the envelope's plaintext messageId/sentAt
	// rewritten (they are outside the GCM tag): the authenticated payload
	// nonce still identifies it as the same frame.
	tampered := *env
	tampered.MessageID = "env-rewritten"
	tampered.SentAt = pcNowISO()
	adapter.handleRelayFrame(sessionID, &tampered)
	if got := historyLen(sess); got != 1 {
		t.Fatalf("BUG: replay with rewritten envelope processed (history=%d)", got)
	}

	// A genuinely new frame with the same timestamp still goes through.
	adapter.handleRelayFrame(sessionID, pcUserFrame(t, sess, "and this", "cm-2", pcNowISO()))
	if got := bridge.count(); got != 2 {
		t.Fatalf("fresh frame must be delivered, bridge=%d", got)
	}
}

func TestPCHandleRelayFrameDropsStaleFrame(t *testing.T) {
	adapter, sess, bridge := newPCReplayHarness(t)
	const sessionID = "sess-replay"

	stale := time.Now().UTC().Add(-2 * pcReplayWindow).Format("2006-01-02T15:04:05.000Z")
	adapter.handleRelayFrame(sessionID, pcUserFrame(t, sess, "old capture", "cm-stale", stale))
	if got := historyLen(sess); got != 0 {
		t.Fatalf("BUG: stale-dated frame processed (history=%d, bridge=%d)", got, bridge.count())
	}
	if got := bridge.count(); got != 0 {
		t.Fatalf("BUG: stale-dated frame reached the bridge (%d)", got)
	}

	// Payload sentAt (authenticated) wins over a "fresh" envelope SentAt a
	// relay could stamp on the re-send.
	env := pcUserFrame(t, sess, "old capture", "cm-stale-2", stale)
	env.SentAt = pcNowISO()
	adapter.handleRelayFrame(sessionID, env)
	if got := bridge.count(); got != 0 {
		t.Fatalf("BUG: stale frame with a re-stamped envelope accepted (%d)", got)
	}
}

// Kinds without an authenticated payload nonce (session_close carries only a
// reason) are deduplicated on the envelope's messageId, so a replayed
// session_close cannot kill a session that was re-established afterwards.
func TestPCHandleRelayFrameDropsReplayedSessionClose(t *testing.T) {
	adapter, sess, _ := newPCReplayHarness(t)
	const sessionID = "sess-replay"

	env, err := pcEncryptPayload(sessionID, sess.Invite.SessionKey, pcPayload{"kind": pcKindSessionClose, "reason": "bye"})
	if err != nil {
		t.Fatal(err)
	}
	adapter.handleRelayFrame(sessionID, env)
	if _, ok := adapter.sessions.Load(sessionID); ok {
		t.Fatal("first session_close must remove the session")
	}

	// The app reconnects under the same session, then the relay replays the
	// old close frame.
	adapter.sessions.Store(sessionID, sess)
	adapter.handleRelayFrame(sessionID, env)
	if _, ok := adapter.sessions.Load(sessionID); !ok {
		t.Fatal("BUG: replayed session_close killed the re-established session")
	}
}
