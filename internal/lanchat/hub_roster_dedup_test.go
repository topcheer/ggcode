package lanchat

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Roster uniqueness (owner report 2027-01-02): `lanchat list` showed the local
// node twice - the online "(you)" row and an "offline seen=8m" copy with the
// same node id, endpoint and agents - because the hub's own multicast presence
// looped back on the group socket and handleUDPEnvelope handed it to
// HandlePresence, the one ingest that did not drop it. The copy sat in the
// peers map next to the self row Participants prepends, and the sweep turned
// it offline once its LastSeen aged. These tests pin the roster shape: the
// self echo is never stored, and every node id has exactly one row.

// rosterRows returns the roster `lanchat list` renders (Hub.Participants is
// its single source) and fails the test when a node id has two rows.
func rosterRows(t *testing.T, h *Hub) []Participant {
	t.Helper()
	rows := h.Participants()
	seen := make(map[string]bool, len(rows))
	for _, p := range rows {
		if seen[p.NodeID] {
			t.Fatalf("node %s has two roster rows: %+v", p.NodeID, rows)
		}
		seen[p.NodeID] = true
	}
	return rows
}

// peerRow returns the one roster row of nodeID.
func peerRow(t *testing.T, h *Hub, nodeID string) Participant {
	t.Helper()
	for _, p := range rosterRows(t, h) {
		if p.NodeID == nodeID {
			return p
		}
	}
	t.Fatalf("node %s is not listed: %+v", nodeID, h.Participants())
	return Participant{}
}

// hasPeer reports whether the peers map holds nodeID.
func hasPeer(h *Hub, nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.peers[nodeID]
	return ok
}

// fresh reports whether lastSeen is within ageOffline of now.
func fresh(lastSeen int64) bool {
	return time.Since(time.Unix(lastSeen, 0)) <= ageOffline
}

// selfEchoHub is a hub with an identity and a Room roster, so its self
// presence carries everything the reported duplicate carried (nicks, team,
// endpoint, agents), with a short HTTP timeout for the sweeps below.
func selfEchoHub(t *testing.T) *Hub {
	t.Helper()
	hub := newRosterHub(t)
	hub.SetHTTPTimeout(50 * time.Millisecond)
	if err := hub.SetNickRoleTeam("me_dev", "frontend", "platform"); err != nil {
		t.Fatal(err)
	}
	hub.SetFleetRoster([]AgentInfo{{Name: "builder", Role: "dev", Nick: "builder_developer_agent", Team: "platform"}})
	return hub
}

// The hub's own presence come back is never stored, whichever ingest it
// arrives through: the roster keeps its one self row (online) and the peers
// map holds nothing for the local node - so the sweep has no stray copy to
// turn into a second, offline row with the same node id.
func TestRosterIgnoresSelfPresenceEcho(t *testing.T) {
	cases := []struct {
		name   string
		ingest func(h *Hub, p Participant, payload json.RawMessage)
	}{
		{"HandlePresence, the ingest every path shares", func(h *Hub, p Participant, _ json.RawMessage) {
			h.HandlePresence(p)
		}},
		{"UDP presence envelope, the multicast loopback", func(h *Hub, _ Participant, payload json.RawMessage) {
			h.handleUDPEnvelope(udpEnvelope{Type: "presence", FromNode: h.NodeID(), Payload: payload}, nil)
		}},
		{"HTTP presence handler", func(h *Hub, _ Participant, payload json.RawMessage) {
			rec := httptest.NewRecorder()
			h.handlePresence(rec, httptest.NewRequest(http.MethodPost, "/lanchat/presence", bytes.NewReader(payload)))
			if rec.Code != http.StatusOK {
				t.Fatalf("presence handler status: got %d, want %d", rec.Code, http.StatusOK)
			}
		}},
		{"UpdatePeers, the registry tick that lists the local instance", func(h *Hub, p Participant, _ json.RawMessage) {
			h.UpdatePeers([]Participant{p})
		}},
	}
	for _, tc := range cases {
		hub := selfEchoHub(t)
		payload, err := json.Marshal(hub.selfPresence())
		if err != nil {
			t.Fatal(err)
		}
		tc.ingest(hub, hub.SelfParticipant(), payload)
		// The sweep, with the sighting aged past ageOffline: on a stored copy
		// this is what produced the reported "offline seen=8m" row.
		hub.SetPeerLastSeenForTest(hub.NodeID(), time.Now().Add(-4*time.Minute))
		hub.UpdatePeers(nil)

		rows := rosterRows(t, hub)
		if len(rows) != 1 {
			t.Fatalf("%s: roster rows: got %d, want 1 (the self row): %+v", tc.name, len(rows), rows)
		}
		if p := rows[0]; p.NodeID != hub.NodeID() || !p.Online || !fresh(p.LastSeen) {
			t.Fatalf("%s: self row: got %+v, want the local node online and fresh", tc.name, p)
		}
		if hasPeer(hub, hub.NodeID()) {
			t.Fatalf("%s: the local node is stored as a peer", tc.name)
		}
	}
}

// The roster is keyed by node id: a newer presence for a known node merges
// into its one entry (latest seen kept, online, the fields it carries
// replacing the old ones), the sweep turns that same entry offline once it
// aged, a presence after that brings it back online - and the node is never
// listed twice.
func TestRosterMergesPresenceByNodeID(t *testing.T) {
	hub := newRosterHub(t)
	hub.SetHTTPTimeout(50 * time.Millisecond)
	type step struct {
		name       string
		act        func(h *Hub)
		wantOnline bool
		wantModel  string
		wantRole   string
		wantFresh  bool
	}
	steps := []step{
		{"first presence", func(h *Hub) {
			h.HandlePresence(Participant{NodeID: "node-a", HumanNick: "dev", AgentNick: "dev_agent",
				Role: "backend", Team: "platform", Model: "glm-5.3", Endpoint: "http://127.0.0.1:9"})
		}, true, "glm-5.3", "backend", true},
		{"newer presence for the same node id once its sighting aged", func(h *Hub) {
			h.SetPeerLastSeenForTest("node-a", time.Now().Add(-time.Hour))
			h.HandlePresence(Participant{NodeID: "node-a", HumanNick: "dev", AgentNick: "dev_agent",
				Role: "lead", Model: "glm-5.4"})
		}, true, "glm-5.4", "lead", true},
		{"the sweep once the entry aged past ageOffline", func(h *Hub) {
			h.SetPeerLastSeenForTest("node-a", time.Now().Add(-4*time.Minute))
			h.UpdatePeers(nil)
		}, false, "glm-5.4", "lead", false},
		{"a presence after the sweep", func(h *Hub) {
			h.HandlePresence(Participant{NodeID: "node-a", HumanNick: "dev", AgentNick: "dev_agent", Model: "glm-5.4"})
		}, true, "glm-5.4", "lead", true},
	}
	for _, st := range steps {
		st.act(hub)
		rows := rosterRows(t, hub)
		if len(rows) != 2 {
			t.Fatalf("%s: roster rows: got %d, want 2 (self and node-a): %+v", st.name, len(rows), rows)
		}
		p := peerRow(t, hub, "node-a")
		if p.Online != st.wantOnline || p.Model != st.wantModel || p.Role != st.wantRole || fresh(p.LastSeen) != st.wantFresh {
			t.Fatalf("%s: node-a row: got online=%v model=%q role=%q fresh=%v, want online=%v model=%q role=%q fresh=%v",
				st.name, p.Online, p.Model, p.Role, fresh(p.LastSeen), st.wantOnline, st.wantModel, st.wantRole, st.wantFresh)
		}
	}
}

// Two nodes may share a nick: both keep their own row (the roster resolves by
// node id), and the nick itself stays ambiguous rather than picking one.
func TestRosterKeepsTwoNodesSharingANick(t *testing.T) {
	hub := newRosterHub(t)
	hub.HandlePresence(Participant{NodeID: "node-a", HumanNick: "dev", AgentNick: "dev_agent"})
	hub.HandlePresence(Participant{NodeID: "node-b", HumanNick: "dev", AgentNick: "dev_agent"})

	if rows := rosterRows(t, hub); len(rows) != 3 {
		t.Fatalf("roster rows: got %d, want 3 (self and both devs): %+v", len(rows), rows)
	}
	if holders := hub.NickHolders("dev"); len(holders) != 2 {
		t.Fatalf("holders of the shared nick: got %d, want 2: %v", len(holders), holders)
	}
	if id, ok := hub.LookupPeerIDByNick("dev"); ok || id != "" {
		t.Fatalf("a nick two nodes share must not resolve to one: got %q, %v", id, ok)
	}
}
