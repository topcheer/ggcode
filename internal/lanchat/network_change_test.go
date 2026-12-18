package lanchat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// testMcastAddr returns a multicast group+port that is unlikely to clash with a
// running ggcode instance (the fixed 46911 test port collided with the default
// when an instance was up on the same machine).
func testMcastAddr() string {
	return fmt.Sprintf("239.255.77.88:%d", 40000+int(time.Now().UnixNano()%20000))
}

// A machine whose IP changes must tell its peers where it moved. RefreshNetwork
// pushes the seat's current presence (with the new endpoint) to every known
// peer: without it the peer kept POSTing to the retired address until both
// processes restarted.
func TestHubRefreshNetworkPushesNewEndpointToPeers(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "store"))
	oldEP := "http://192.168.1.50:7811"
	hub := NewHub("self-nc", "tui", oldEP, "secret-nc", store, WorkspaceMeta{})

	got := make(chan Participant, 16)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lanchat/presence" {
			http.NotFound(w, r)
			return
		}
		var p Participant
		_ = json.NewDecoder(r.Body).Decode(&p)
		got <- p
		_ = json.NewEncoder(w).Encode(Participant{NodeID: "peer-nc", HumanNick: "peer"})
	}))
	defer peer.Close()

	hub.UpdatePeers([]Participant{{NodeID: "peer-nc", Endpoint: peer.URL}})

	// Drain whatever presence the discovery of the new peer triggered and wait
	// for the peer to go quiet before the network change.
	drain := func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-got:
			case <-time.After(200 * time.Millisecond):
				return
			}
		}
	}
	drain()

	newEP := "http://10.0.0.7:7811"
	hub.SetEndpoint(newEP)
	if cur := hub.SelfParticipant().Endpoint; cur != newEP {
		t.Fatalf("SelfParticipant endpoint = %q after SetEndpoint, want %q", cur, newEP)
	}

	hub.RefreshNetwork()

	// A presence queued before the change may still land after drain; wait for
	// the one carrying the new endpoint instead of asserting on the next one.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case p := <-got:
			if p.Endpoint != newEP {
				t.Fatalf("presence pushed after network change carried endpoint %q, want %q", p.Endpoint, newEP)
			}
			return
		case <-deadline:
			t.Fatal("RefreshNetwork pushed no presence to the known peer")
		}
	}
}

// A connected UDP sender holds the route it was dialled with: after an IP or
// adapter change its writes fail for good. SendMulticast must re-dial instead
// of silently dropping the datagram (it used to swallow the write error and
// report success).
func TestUDPTransportSendMulticastRedialsDeadSender(t *testing.T) {
	hub, _ := udpTestHub(t)
	udp, err := NewUDPTransport(0, testMcastAddr(), hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	if udp.mcastSend == nil {
		t.Skip("multicast sender was not dialled on this host")
	}
	env := udpEnvelope{Type: "presence", APIKey: hub.APIKey(), FromNode: hub.NodeID(), Payload: json.RawMessage(`{}`)}

	// If this host cannot multicast at all, the recovery path is untestable
	// here - skip rather than report a false failure.
	if err := udp.SendMulticast(env); err != nil {
		t.Skipf("multicast send unavailable on this host: %v", err)
	}

	stale := udp.mcastSend
	if err := stale.Close(); err != nil {
		t.Fatalf("close sender: %v", err)
	}
	if err := udp.SendMulticast(env); err != nil {
		t.Fatalf("SendMulticast after the sender died: %v", err)
	}
	if udp.mcastSend == stale {
		t.Fatal("SendMulticast kept the dead sender instead of re-dialling it")
	}

	// RefreshNetwork replaces the sender and re-checks group membership.
	before := udp.mcastSend
	udp.RefreshNetwork()
	if udp.mcastSend == nil {
		t.Fatal("RefreshNetwork left no multicast sender")
	}
	if udp.mcastSend == before {
		t.Fatal("RefreshNetwork did not re-dial the multicast sender")
	}
	if udp.mcastJoined == nil {
		t.Fatal("RefreshNetwork dropped the multicast membership map")
	}
	if err := udp.SendMulticast(env); err != nil {
		t.Fatalf("SendMulticast after RefreshNetwork: %v", err)
	}
}

// Multicast that was never set up must report an error so the fallback chain
// does not log a delivery that never happened.
func TestUDPTransportSendMulticastReportsUnavailable(t *testing.T) {
	hub, _ := udpTestHub(t)
	udp, err := NewUDPTransport(0, "", hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()

	if err := udp.SendMulticast(udpEnvelope{Type: "presence"}); err == nil {
		t.Fatal("SendMulticast succeeded without multicast sockets")
	}
	udp.RefreshNetwork() // must not panic without multicast
}

// A stopped transport must not resurrect its sender on a late network refresh.
func TestUDPTransportRefreshAfterStopIsNoop(t *testing.T) {
	hub, _ := udpTestHub(t)
	udp, err := NewUDPTransport(0, testMcastAddr(), hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	udp.Stop()
	before := udp.mcastSend
	udp.RefreshNetwork()
	if udp.mcastSend != before {
		t.Fatal("RefreshNetwork rebuilt the sender after Stop")
	}
	if err := udp.SendMulticast(udpEnvelope{Type: "presence"}); err == nil {
		t.Fatal("SendMulticast succeeded after Stop")
	}
}

// RefreshNetwork must rebuild multicast memberships: a flapped adapter loses its
// membership when the link goes down, so keeping the startup cache by interface
// name left it without a membership forever.
func TestUDPTransportRefreshNetworkRebuildsMemberships(t *testing.T) {
	hub, _ := udpTestHub(t)
	udp, err := NewUDPTransport(0, testMcastAddr(), hub, hub.NodeID(), hub.APIKey())
	if err != nil {
		t.Fatalf("NewUDPTransport: %v", err)
	}
	defer udp.Stop()
	if udp.mcastConn == nil {
		t.Skip("multicast listener unavailable on this host")
	}
	udp.mcastMu.Lock()
	udp.mcastJoined["ggcode-stale-iface"] = true // pretend a retired adapter was joined
	udp.mcastMu.Unlock()

	udp.RefreshNetwork()

	udp.mcastMu.Lock()
	stale := udp.mcastJoined["ggcode-stale-iface"]
	udp.mcastMu.Unlock()
	if stale {
		t.Fatal("RefreshNetwork kept a membership entry for an adapter that is gone")
	}
}

// A closed hub must ignore a late network refresh (a failed in-process restart
// keeps the process alive with the hub already closed).
func TestHubRefreshNetworkAfterCloseIsNoop(t *testing.T) {
	hub, _ := udpTestHub(t)
	before := hub.SelfParticipant().Endpoint
	hub.Close()
	hub.SetEndpoint("http://10.9.9.9:7811")
	if got := hub.SelfParticipant().Endpoint; got != before {
		t.Fatalf("SetEndpoint after Close moved the endpoint to %q", got)
	}
	hub.RefreshNetwork() // must not panic or post presence from a closed hub
}
