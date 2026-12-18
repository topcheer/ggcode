package lanchat

import (
	"encoding/json"
	"net"
	"testing"
	"time"
)

// A hub that closes must sign out over UDP with the same credentials as
// every other frame: the receiving transport drops any envelope whose
// api_key does not match before the hub sees it, so an unauthenticated
// leave is discarded and the seat shows online until it ages out.
func TestCloseLeaveCarriesCredentialsAndReachesPeers(t *testing.T) {
	receiver, _ := udpTestHub(t) // node "self-node", key "my-strong-secret"
	rx, err := NewUDPTransport(0, "", receiver, receiver.NodeID(), receiver.APIKey())
	if err != nil {
		t.Fatalf("receiver transport: %v", err)
	}
	defer rx.Stop()
	rx.Start()
	rxAddr, ok := rx.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("receiver addr is %T", rx.conn.LocalAddr())
	}

	receiver.mu.Lock()
	receiver.peers["leaver-node"] = &Participant{
		NodeID: "leaver-node", HumanNick: "leaver", AgentNick: "leaver_agent",
		Online: true, LastSeen: time.Now().Unix(),
	}
	receiver.mu.Unlock()

	leaver := NewHub("leaver-node", "tui", "http://127.0.0.1:2", "my-strong-secret", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/ws"})
	tx, err := NewUDPTransport(0, "", leaver, leaver.NodeID(), leaver.APIKey())
	if err != nil {
		t.Fatalf("leaver transport: %v", err)
	}
	defer tx.Stop()
	// Point the multicast writer at the receiver's unicast socket: loopback
	// only, no multicast group membership needed.
	mcastSend, err := net.DialUDP("udp", nil, rxAddr)
	if err != nil {
		t.Fatalf("dial receiver: %v", err)
	}
	tx.mcastMu.Lock()
	tx.mcastSend = mcastSend
	tx.mcastMu.Unlock()
	leaver.SetUDPTransport(tx)

	env := leaver.leaveEnvelope(json.RawMessage(`{}`))
	if env.Type != "leave" || env.APIKey != "my-strong-secret" || env.FromNode != "leaver-node" {
		t.Fatalf("leave envelope = %+v, want type=leave api_key=configured key from_node=leaver-node", env)
	}

	leaver.Close()

	// The leave handler backdates LastSeen by 2*offlineNotifyDelay; nothing
	// else on the wire does that, so it is the proof the frame got through.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		receiver.mu.RLock()
		p := receiver.peers["leaver-node"]
		var lastSeen time.Time
		if p != nil {
			lastSeen = time.Unix(p.LastSeen, 0)
		}
		receiver.mu.RUnlock()
		if p != nil && time.Since(lastSeen) > offlineNotifyDelay {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("receiver never processed the leave broadcast (dropped as unauthenticated?)")
}
