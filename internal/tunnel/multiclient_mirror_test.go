//go:build !integration

package tunnel

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// Several mobile clients may sit in one share room. The P2P DataChannel only
// reaches one of them, so once the room has more than one client the relay
// (which broadcasts to the whole room) must stay in the fan-out path even
// after the channel was confirmed. The P2P client dedupes by EventID.

func TestBrokerMultiClientKeepsRelayMirrorWithConfirmedP2P(t *testing.T) {
	var mu sync.Mutex
	var relay []GatewayMessage
	b := NewBroker(nil)
	t.Cleanup(func() { b.Stop() })
	b.relaySender = func(msg GatewayMessage) error {
		mu.Lock()
		defer mu.Unlock()
		relay = append(relay, msg)
		return nil
	}
	relayCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(relay)
	}
	p2p := &confirmTransport{}
	b.SetP2PTransport(p2p)
	pong, _ := json.Marshal(GatewayMessage{Type: CmdPong})
	b.HandleP2PMessage(pong)
	if !b.P2PConfirmed() {
		t.Fatal("channel must be confirmed by the upstream pong")
	}

	// One client in the room: a confirmed channel is P2P-only.
	b.enqueueOut(GatewayMessage{Type: EventActivity, EventID: "ev-1"})
	waitFor(t, "first event on P2P", func() bool { return p2p.sentCount() == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := relayCount(); n != 0 {
		t.Fatalf("single confirmed client must not mirror to the relay, relay got %d events", n)
	}

	// A second client joins: the relay reports the room size.
	b.handleRelayConnected(RelayConnectedState{Role: "client", ClientCount: 2, ClientID: "c2"})
	if !b.MultiClient() || b.RelayClientCount() != 2 {
		t.Fatalf("room with two clients must be multi-client, count=%d", b.RelayClientCount())
	}
	b.enqueueOut(GatewayMessage{Type: EventActivity, EventID: "ev-2"})
	waitFor(t, "second event on P2P", func() bool { return p2p.sentCount() == 2 })
	waitFor(t, "second event mirrored to the relay for the other client", func() bool { return relayCount() == 1 })

	// The other client leaves: back to a single client, P2P-only again.
	remaining := make(chan int, 1)
	b.OnRelayClientDisconnected(func(n int) {
		select {
		case remaining <- n:
		default:
		}
	})
	b.NoteRelayClientDisconnected(1)
	select {
	case n := <-remaining:
		if n != 1 {
			t.Fatalf("disconnect callback reported %d remaining clients, want 1", n)
		}
	case <-time.After(time.Second):
		t.Fatal("disconnect callback was not invoked")
	}
	if b.MultiClient() {
		t.Fatal("one client left in the room must not be multi-client")
	}
	b.enqueueOut(GatewayMessage{Type: EventActivity, EventID: "ev-3"})
	waitFor(t, "third event on P2P", func() bool { return p2p.sentCount() == 3 })
	time.Sleep(100 * time.Millisecond)
	if n := relayCount(); n != 1 {
		t.Fatalf("back to one client the confirmed channel must stop mirroring, relay got %d events", n)
	}
}

func TestBrokerRelayClientCountSources(t *testing.T) {
	// Older relay: neither a count nor client ids. Every client join counts;
	// server notices do not.
	joins := NewBroker(nil)
	t.Cleanup(joins.Stop)
	joins.handleRelayConnected(RelayConnectedState{Role: "server"})
	if got := joins.RelayClientCount(); got != 0 {
		t.Fatalf("server notice must not count as a client, got %d", got)
	}
	joins.handleRelayConnected(RelayConnectedState{Role: "client"})
	joins.handleRelayConnected(RelayConnectedState{Role: "client"})
	if got := joins.RelayClientCount(); got != 2 {
		t.Fatalf("two anonymous joins must count 2 clients, got %d", got)
	}

	// Relay that names clients: the same id reconnecting is not a new client.
	ids := NewBroker(nil)
	t.Cleanup(ids.Stop)
	ids.handleRelayConnected(RelayConnectedState{Role: "client", ClientID: "a"})
	ids.handleRelayConnected(RelayConnectedState{Role: "client", ClientID: "a"})
	if got := ids.RelayClientCount(); got != 1 {
		t.Fatalf("reconnect of client a must keep the count at 1, got %d", got)
	}
	ids.handleRelayConnected(RelayConnectedState{Role: "client", ClientID: "b"})
	if !ids.MultiClient() {
		t.Fatal("clients a and b must be multi-client")
	}

	// Relay that reports the room size is authoritative, and an unknown
	// remaining count on disconnect decrements without going negative.
	counted := NewBroker(nil)
	t.Cleanup(counted.Stop)
	counted.handleRelayConnected(RelayConnectedState{Role: "client"})
	counted.handleRelayConnected(RelayConnectedState{Role: "client", ClientCount: 1})
	if got := counted.RelayClientCount(); got != 1 {
		t.Fatalf("relay-reported count must win, got %d", got)
	}
	counted.NoteRelayClientDisconnected(0)
	if got := counted.RelayClientCount(); got != 0 {
		t.Fatalf("unknown remaining count must decrement, got %d", got)
	}
	counted.NoteRelayClientDisconnected(0)
	if got := counted.RelayClientCount(); got != 0 {
		t.Fatalf("client count must not go negative, got %d", got)
	}
}

// With a P2P channel up, a rejoining single client skips the host-side
// recovery replay (the channel already carries everything). A second client
// must still get it: the relay buffer missed every event that went P2P-only.
func TestBrokerMultiClientKeepsRecoveryReplayWhenP2PActive(t *testing.T) {
	b := NewBroker(nil)
	t.Cleanup(b.Stop)
	b.SetP2PTransport(&confirmTransport{})

	snapshots := make(chan struct{}, 4)
	b.SetSnapshotProvider(func() BrokerSnapshot {
		select {
		case snapshots <- struct{}{}:
		default:
		}
		return BrokerSnapshot{}
	})

	b.handleRelayConnected(RelayConnectedState{Role: "client"})
	select {
	case <-snapshots:
		t.Fatal("a single client behind an active P2P channel must skip the recovery replay")
	case <-time.After(150 * time.Millisecond):
	}

	b.handleRelayConnected(RelayConnectedState{Role: "client", ClientID: "c2"})
	select {
	case <-snapshots:
	case <-time.After(2 * time.Second):
		t.Fatal("a second client must get the recovery replay even with P2P active")
	}
}

func TestRelayClientParsesClientCountAndDisconnect(t *testing.T) {
	rc := testRelayClient(t, "wss://test.local")
	defer rc.Close()

	type conn struct {
		count int
		id    string
	}
	conns := make(chan conn, 2)
	rc.OnConnected(func(info RelayConnectedState) {
		conns <- conn{count: info.ClientCount, id: info.ClientID}
	})
	left := make(chan int, 2)
	rc.OnClientDisconnected(func(remaining int) { left <- remaining })

	rc.handleRelayMessage([]byte(`{"type":"connected","role":"client","data":{"clients":2,"client_id":"c2"}}`))
	select {
	case got := <-conns:
		if got.count != 2 || got.id != "c2" {
			t.Fatalf("connected notice must carry the room size and client id, got %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("connected notice was not delivered")
	}

	rc.handleRelayMessage([]byte(`{"type":"client_disconnected","data":{"clients":1}}`))
	select {
	case got := <-left:
		if got != 1 {
			t.Fatalf("client_disconnected must report 1 remaining client, got %d", got)
		}
	case <-time.After(time.Second):
		t.Fatal("client_disconnected notice was not delivered")
	}

	// Older relay: no data payload at all -> remaining unknown (0).
	rc.handleRelayMessage([]byte(`{"type":"client_disconnected"}`))
	select {
	case got := <-left:
		if got != 0 {
			t.Fatalf("client_disconnected without data must report unknown (0), got %d", got)
		}
	case <-time.After(time.Second):
		t.Fatal("second client_disconnected notice was not delivered")
	}

	// Garbage frames are dropped, not fatal.
	rc.handleRelayMessage([]byte(`not json`))
}
