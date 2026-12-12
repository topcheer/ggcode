package lanchat

import (
	"testing"
	"time"
)

// A peer the A2A registry reported (instance id and endpoint, no identity) is
// a discovery lead, not a sighting: it is online once it answered a presence.
// Reporting it online at discovery time let every dead instance id still
// sitting in a long-lived mDNS browser cache cycle through the roster - online
// for ageOffline, offline until the sweep forgot it, discovered again on the
// next registry tick.
func TestUpdatePeersRegistryLeadIsOnlineOnlyOnceItAnswers(t *testing.T) {
	hub := NewHub("node-self", "cli", "http://localhost:1234", "", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/tmp"})

	hub.UpdatePeers([]Participant{{NodeID: "node-lead", Endpoint: "http://127.0.0.1:1"}})

	hub.mu.RLock()
	lead, kept := hub.peers["node-lead"]
	online := kept && lead.Online
	hub.mu.RUnlock()
	if !kept {
		t.Fatal("a registry lead is kept so the presence probe can reach it")
	}
	if online {
		t.Fatal("a registry lead must not be online before it answered a presence")
	}

	hub.HandlePresence(Participant{
		NodeID: "node-lead", HumanNick: "ada", AgentNick: "ada_dev_agent", Endpoint: "http://127.0.0.1:1",
	})
	hub.mu.RLock()
	online = hub.peers["node-lead"].Online
	hub.mu.RUnlock()
	if !online {
		t.Fatal("a lead that answered the presence probe is online")
	}
}

// A registry entry that already carries a seat identity is a sighting.
func TestUpdatePeersRegistryEntryWithIdentityIsOnline(t *testing.T) {
	hub := NewHub("node-self", "cli", "http://localhost:1234", "", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/tmp"})

	hub.UpdatePeers([]Participant{{NodeID: "node-seat", HumanNick: "bo", AgentNick: "bo_dev_agent", Endpoint: "http://127.0.0.1:1"}})

	hub.mu.RLock()
	seat, kept := hub.peers["node-seat"]
	online := kept && seat.Online
	hub.mu.RUnlock()
	if !kept || !online {
		t.Fatalf("a registry entry carrying a seat identity is online (kept=%v online=%v)", kept, online)
	}
}

// A lead that never answers leaves no "peer went offline" trace behind: the
// sweep only marks peers offline that were online.
func TestUpdatePeersSilentLeadIsSweptWithoutOfflineTransition(t *testing.T) {
	origDelete := peerDeleteAfter
	peerDeleteAfter = 40 * time.Millisecond
	defer func() { peerDeleteAfter = origDelete }()

	hub := NewHub("node-self", "cli", "http://localhost:1234", "", NewStore(t.TempDir()), WorkspaceMeta{Workspace: "/tmp"})
	var left []string
	hub.SetCallbacks(nil, nil, nil, func(nodeID, humanNick string) {
		left = append(left, humanNick)
	}, nil, nil)

	hub.UpdatePeers([]Participant{{NodeID: "node-lead", Endpoint: "http://127.0.0.1:1"}})
	hub.SetPeerLastSeenForTest("node-lead", time.Now().Add(-time.Minute))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hub.UpdatePeers(nil)
		hub.mu.RLock()
		_, kept := hub.peers["node-lead"]
		hub.mu.RUnlock()
		if !kept {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	hub.mu.RLock()
	_, kept := hub.peers["node-lead"]
	hub.mu.RUnlock()
	if kept {
		t.Fatal("a lead that never answered is swept after peerDeleteAfter")
	}
	time.Sleep(50 * time.Millisecond)
	if len(left) != 0 {
		t.Fatalf("a lead that was never online must not raise a leave notification: %v", left)
	}
}
