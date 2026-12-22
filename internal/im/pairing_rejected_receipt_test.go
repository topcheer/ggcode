package im

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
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

		events := readDummyEventStream(t, base, len(tt.wantReceipts))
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

// startDummyAdapterForTest starts the dummy adapter through the real
// StartNamedAdapter path and returns its HTTP base URL. The adapter writes the
// address to Extra["port_file"] once it is listening (after its auto-bind), so
// the binding exists by the time this returns. The adapter stops with the test.
func startDummyAdapterForTest(t *testing.T, mgr *Manager, name string) string {
	t.Helper()
	portFile := filepath.Join(t.TempDir(), name+".port")
	cfg := config.IMConfig{Adapters: map[string]config.IMAdapterConfig{
		name: {Enabled: true, Platform: string(PlatformDummy), Extra: map[string]interface{}{"port_file": portFile}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = StartNamedAdapter(ctx, cfg, name, mgr) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(portFile)
		if err == nil {
			addr := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
			if addr != "" {
				return "http://" + addr
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("dummy adapter %q did not report its address in %s", name, portFile)
	return ""
}

type dummyEvent struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

// readDummyEventStream opens GET /events (replaying the whole buffer) and
// returns the first `want` text events that are not the rebind notice, which
// the dummy adapter delivers to the same sink as the receipts.
func readDummyEventStream(t *testing.T, base string, want int) []dummyEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events?since=0", nil)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events: status %d", resp.StatusCode)
	}

	var events []dummyEvent
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev dummyEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			t.Fatalf("bad SSE data %q: %v", data, err)
		}
		if ev.Kind != "text" && ev.Kind != "round_done" {
			continue
		}
		if strings.HasPrefix(ev.Content, "⚠") {
			continue
		}
		events = append(events, ev)
		if len(events) >= want {
			break
		}
	}
	if len(events) < want {
		t.Fatalf("read %d of %d text events from /events: %+v", len(events), want, events)
	}
	return events
}
