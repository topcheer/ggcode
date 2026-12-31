package lanchat

import "testing"

// A presence older than one the hub already applied must not overwrite it:
// two presences posted in parallel (a roster publish, then a seat's
// set_identity) can land out of order, and the peer kept the older roster -
// the stale state behind "the identity is not recognised" (owner report
// 2026-12-31). Same boot: the lower sequence is stale; a later boot (the
// peer restarted, its sequence back at 1) wins over the previous life.
func TestHandlePresenceDropsAnOlderPresence(t *testing.T) {
	hub := newRosterHub(t)
	newer := Participant{NodeID: "node-box", HumanNick: "box_dev", PresenceBoot: 10, PresenceSeq: 2, Online: true,
		Agents: []AgentInfo{{Name: "builder", Nick: "builder_developer_agent", Team: "infra"}}}
	older := Participant{NodeID: "node-box", HumanNick: "box_dev", PresenceBoot: 10, PresenceSeq: 1, Online: true,
		Agents: []AgentInfo{{Name: "builder"}}}
	hub.HandlePresence(newer)
	hub.HandlePresence(older)
	p := participantOf(hub, "node-box")
	if p == nil || len(p.Agents) != 1 || p.Agents[0].Nick != "builder_developer_agent" {
		t.Fatalf("the older presence must not overwrite the newer one: %+v", p)
	}
	// The next presence of the same boot is applied again.
	next := Participant{NodeID: "node-box", HumanNick: "box_dev", PresenceBoot: 10, PresenceSeq: 3, Online: true,
		Agents: []AgentInfo{{Name: "builder", Nick: "boss_developer_agent", Team: "infra"}}}
	hub.HandlePresence(next)
	if p = participantOf(hub, "node-box"); p == nil || p.Agents[0].Nick != "boss_developer_agent" {
		t.Fatalf("a newer presence must apply: %+v", p)
	}
	// A restarted peer (later boot, sequence back at 1) is not stale.
	restart := Participant{NodeID: "node-box", HumanNick: "box_dev", PresenceBoot: 11, PresenceSeq: 1, Online: true}
	hub.HandlePresence(restart)
	if p = participantOf(hub, "node-box"); p == nil || p.PresenceBoot != 11 {
		t.Fatalf("a later boot must win over the previous life: %+v", p)
	}
	// A sender without stamps (an older ggcode) is never stale.
	hub.HandlePresence(Participant{NodeID: "node-box", HumanNick: "legacy_dev", Online: true})
	if p = participantOf(hub, "node-box"); p == nil || p.HumanNick != "legacy_dev" {
		t.Fatalf("an unstamped presence must apply: %+v", p)
	}
}

// Every self-presence the hub puts on the wire carries the boot time and a
// strictly increasing sequence.
func TestSelfPresenceIsStampedInOrder(t *testing.T) {
	hub := newRosterHub(t)
	a, b := hub.selfPresence(), hub.selfPresence()
	if a.PresenceBoot == 0 || a.PresenceSeq == 0 || b.PresenceSeq != a.PresenceSeq+1 || b.PresenceBoot != a.PresenceBoot {
		t.Fatalf("self presences: %+v then %+v", a, b)
	}
	if q := hub.HandleParticipantQuery(); q.PresenceSeq != b.PresenceSeq+1 {
		t.Fatalf("the query answer is stamped too: %+v", q)
	}
}
