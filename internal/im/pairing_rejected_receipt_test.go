package im

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// The legacy TUI answered a rejected pairing challenge with a receipt on the
// peer's channel (pairing.rejected / pairing.blacklisted); the tui2 wiring
// dropped it when it discarded the challenge (tui2-retirement S4#22). The
// receipt must reach the peer through the real delivery path - the dummy
// adapter's /events stream - in the manager's language, and the blacklist
// variant must be used once the channel crossed the reject threshold.
func TestRejectPendingPairingSendsReceipt(t *testing.T) {
	enRejected := PairingRejectedMessage("en", false)
	zhRejected := PairingRejectedMessage("zh-CN", false)
	enBlacklisted := PairingRejectedMessage("en", true)
	tests := []struct {
		name            string
		lang            string
		rejects         int
		wantReceipts    []string
		wantBlacklisted bool
		wantChallengeCh string
	}{
		{name: "en", lang: "en", rejects: 1, wantReceipts: []string{enRejected}, wantChallengeCh: "ch-peer"},
		{name: "zh", lang: "zh-CN", rejects: 1, wantReceipts: []string{zhRejected}, wantChallengeCh: "ch-peer"},
		{name: "blacklisted on the third reject", lang: "en", rejects: pairingBlacklistAfterRejects, wantReceipts: []string{enRejected, enRejected, enBlacklisted}, wantBlacklisted: true, wantChallengeCh: "ch-peer"},
	}
	for _, tt := range tests {
		mgr := NewManager()
		mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
		mgr.SetLanguage(tt.lang)
		base := startDummyAdapterForTest(t, mgr, "dummy-main")

		// The dummy adapter auto-binds "eval-channel"; a message from another
		// channel opens a (rebind) challenge whose reply binding is the peer's.
		msg := pairingTestMessenger("dummy-main", PlatformDummy, tt.wantChallengeCh)
		var lastBlacklisted bool
		for i := 0; i < tt.rejects; i++ {
			r, err := mgr.HandlePairingInbound(msg("hi"))
			if err != nil || !r.Consumed {
				t.Fatalf("%s: challenge %d not created: %+v %v", tt.name, i+1, r, err)
			}
			challenge, blacklisted, err := mgr.RejectPendingPairing()
			if err != nil {
				t.Fatalf("%s: RejectPendingPairing: %v", tt.name, err)
			}
			if challenge == nil {
				t.Fatalf("%s: RejectPendingPairing returned no challenge", tt.name)
			}
			if challenge.ChannelID != tt.wantChallengeCh {
				t.Fatalf("%s: challenge channel = %q, want %q", tt.name, challenge.ChannelID, tt.wantChallengeCh)
			}
			lastBlacklisted = blacklisted
		}
		if lastBlacklisted != tt.wantBlacklisted {
			t.Fatalf("%s: last reject blacklisted = %v, want %v", tt.name, lastBlacklisted, tt.wantBlacklisted)
		}

		// The dummy adapter also delivers the rebind notice (⚠) to the same
		// sink; only the receipts count.
		events := readDummyEventStream(t, base, len(tt.wantReceipts), func(ev dummyEvent) bool {
			return (ev.Kind == "text" || ev.Kind == "round_done") && !strings.HasPrefix(ev.Content, "⚠")
		})
		got := make([]string, 0, len(events))
		for _, ev := range events {
			got = append(got, ev.Content)
		}
		want := append([]string(nil), tt.wantReceipts...)
		sort.Strings(got)
		sort.Strings(want)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: receipts on /events = %q, want %q", tt.name, got, want)
		}
	}
}

// A reject with the adapter already down must still succeed: the reject has
// taken effect, only the receipt is lost (logged, not returned).
func TestRejectPendingPairingWithoutRunningAdapterStillRejects(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	msg := pairingTestMessenger("dummy-main", PlatformDummy, "ch-peer")
	if r, err := mgr.HandlePairingInbound(msg("hi")); err != nil || !r.Consumed {
		t.Fatalf("challenge not created: %+v %v", r, err)
	}
	challenge, blacklisted, err := mgr.RejectPendingPairing()
	if err != nil || challenge == nil || blacklisted {
		t.Fatalf("RejectPendingPairing = %v, %v, %v", challenge, blacklisted, err)
	}
	if mgr.Snapshot().PendingPairing != nil {
		t.Fatal("pending pairing must be cleared even without a running adapter")
	}
}
