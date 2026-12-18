package im

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Any group member can burn a pairing challenge with five wrong codes, so the
// blacklist must need several rejects and must lift itself after a TTL - a
// permanent blacklist lets a third party lock the owner out of a channel.
func TestPairingBlacklist_RequiresThreeRejectsThenLiftsAfterTTL(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	msg := pairingTestMessenger("tg", PlatformTelegram, "-100123")

	for reject := 1; reject <= pairingBlacklistAfterRejects; reject++ {
		pairingBurnChallenge(t, mgr, msg)
		state := pairingState(t, mgr, "tg", "-100123")
		if state.RejectCount != reject {
			t.Fatalf("reject %d: RejectCount = %d", reject, state.RejectCount)
		}
		if blacklisted := reject >= pairingBlacklistAfterRejects; state.IsBlacklisted() != blacklisted {
			t.Fatalf("reject %d: IsBlacklisted = %v, want %v (a single failure must not blacklist)", reject, state.IsBlacklisted(), blacklisted)
		}
		r, err := mgr.HandlePairingInbound(msg("hi"))
		if err != nil {
			t.Fatal(err)
		}
		if !r.Consumed {
			t.Fatalf("reject %d: inbound not consumed", reject)
		}
		if reject < pairingBlacklistAfterRejects {
			if strings.Contains(r.ReplyText, "黑名单") {
				t.Fatalf("reject %d: channel blacklisted early: %q", reject, r.ReplyText)
			}
			continue
		}
		if !strings.Contains(r.ReplyText, "黑名单") || !strings.Contains(r.ReplyText, "自动解除") {
			t.Fatalf("reject %d: want a blacklist reply that names the auto-expiry, got %q", reject, r.ReplyText)
		}
	}

	// The window elapses: the same channel may pair again from a clean count.
	mgr.mu.Lock()
	state := mgr.pairingStates[pairingStateKey("tg", "-100123")]
	state.BlacklistedAt = time.Now().Add(-pairingBlacklistTTL - time.Second)
	state.UpdatedAt = state.BlacklistedAt
	mgr.pairingStates[pairingStateKey("tg", "-100123")] = state
	mgr.mu.Unlock()

	r, err := mgr.HandlePairingInbound(msg("hi"))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Consumed || !strings.Contains(r.ReplyText, "绑定码") || strings.Contains(r.ReplyText, "黑名单") {
		t.Fatalf("after the TTL the channel must get a fresh challenge, got %+v", r)
	}
	mgr.mu.Lock()
	_, stillTracked := mgr.pairingStates[pairingStateKey("tg", "-100123")]
	mgr.mu.Unlock()
	if stillTracked {
		t.Fatal("expired blacklist entry was not dropped")
	}

	pairingBurnChallenge(t, mgr, msg)
	state = pairingState(t, mgr, "tg", "-100123")
	if state.RejectCount != 1 || state.IsBlacklisted() {
		t.Fatalf("after expiry the reject count must restart: rejects=%d blacklisted=%v", state.RejectCount, state.IsBlacklisted())
	}
}

// Rejects older than the TTL no longer accumulate towards the threshold.
func TestPairingBlacklist_OldRejectsStopCounting(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	msg := pairingTestMessenger("tg", PlatformTelegram, "-100123")

	pairingBurnChallenge(t, mgr, msg)
	pairingBurnChallenge(t, mgr, msg)
	if got := pairingState(t, mgr, "tg", "-100123").RejectCount; got != 2 {
		t.Fatalf("RejectCount = %d, want 2", got)
	}

	mgr.mu.Lock()
	state := mgr.pairingStates[pairingStateKey("tg", "-100123")]
	state.UpdatedAt = time.Now().Add(-pairingBlacklistTTL - time.Second)
	mgr.pairingStates[pairingStateKey("tg", "-100123")] = state
	mgr.mu.Unlock()

	pairingBurnChallenge(t, mgr, msg)
	state = pairingState(t, mgr, "tg", "-100123")
	if state.RejectCount != 1 || state.IsBlacklisted() {
		t.Fatalf("stale rejects must not count: rejects=%d blacklisted=%v", state.RejectCount, state.IsBlacklisted())
	}
}

// The owner rejecting the challenge on screen is counted the same way and
// must honour the same threshold.
func TestPairingBlacklist_RejectPendingPairingUsesThreshold(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	msg := pairingTestMessenger("qq", PlatformQQ, "ch-1")

	for reject := 1; reject <= pairingBlacklistAfterRejects; reject++ {
		if _, err := mgr.HandlePairingInbound(msg("hi")); err != nil {
			t.Fatal(err)
		}
		_, blacklisted, err := mgr.RejectPendingPairing()
		if err != nil {
			t.Fatal(err)
		}
		if want := reject >= pairingBlacklistAfterRejects; blacklisted != want {
			t.Fatalf("reject %d: RejectPendingPairing blacklisted = %v, want %v", reject, blacklisted, want)
		}
	}
	if !pairingState(t, mgr, "qq", "ch-1").IsBlacklisted() {
		t.Fatal("channel should be blacklisted after the threshold")
	}
}

func TestPairingChannelState_BlacklistWindow(t *testing.T) {
	now := time.Now()
	state := PairingChannelState{BlacklistedAt: now.Add(-pairingBlacklistTTL + time.Minute)}
	if !state.blacklistedAt(now) {
		t.Fatal("inside the window the channel must be blacklisted")
	}
	if state.blacklistedAt(now.Add(time.Minute)) {
		t.Fatal("at the TTL the blacklist must have lifted")
	}
	if (PairingChannelState{}).blacklistedAt(now) {
		t.Fatal("a never-blacklisted channel must not be blacklisted")
	}
}

func pairingTestMessenger(adapter string, platform Platform, channelID string) func(string) InboundMessage {
	n := 0
	return func(text string) InboundMessage {
		n++
		return InboundMessage{Envelope: Envelope{Adapter: adapter, Platform: platform, ChannelID: channelID, MessageID: fmt.Sprintf("m%d", n), ReceivedAt: time.Now()}, Text: text}
	}
}

// pairingBurnChallenge creates a challenge and exhausts it with wrong codes,
// which records exactly one reject for the channel.
func pairingBurnChallenge(t *testing.T, mgr *Manager, msg func(string) InboundMessage) {
	t.Helper()
	mgr.mu.Lock()
	hasPending := mgr.pendingPairing != nil
	mgr.mu.Unlock()
	if !hasPending {
		if r, err := mgr.HandlePairingInbound(msg("hi")); err != nil || !r.Consumed {
			t.Fatalf("challenge not created: %+v %v", r, err)
		}
	}
	mgr.mu.Lock()
	code := mgr.pendingPairing.Code
	mgr.mu.Unlock()
	wrong := "0000"
	if code == "0000" {
		wrong = "1111"
	}
	for i := 0; i < maxPairingWrongCodeAttempts; i++ {
		r, err := mgr.HandlePairingInbound(msg(wrong))
		if err != nil {
			t.Fatal(err)
		}
		if !r.Consumed {
			t.Fatalf("wrong code %d not consumed", i)
		}
		if last := i == maxPairingWrongCodeAttempts-1; last != strings.Contains(r.ReplyText, "次数过多") {
			t.Fatalf("attempt %d: unexpected reply %q", i, r.ReplyText)
		}
	}
	mgr.mu.Lock()
	pending := mgr.pendingPairing
	mgr.mu.Unlock()
	if pending != nil {
		t.Fatal("challenge should be cancelled after the wrong-code limit")
	}
}

func pairingState(t *testing.T, mgr *Manager, adapter, channelID string) PairingChannelState {
	t.Helper()
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	state, ok := mgr.pairingStates[pairingStateKey(adapter, channelID)]
	if !ok {
		t.Fatalf("no pairing state for %s/%s", adapter, channelID)
	}
	return state
}
