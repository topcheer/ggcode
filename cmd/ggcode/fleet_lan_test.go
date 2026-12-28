package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
)

func TestProcNickIsTheNameWithoutRole(t *testing.T) {
	for nick, want := range map[string]string{"alice_dev": "alice", "alice": "alice", " bob_qa ": "bob", "": ""} {
		if got := procNick(nick); got != want {
			t.Errorf("procNick(%q) = %q, want %q", nick, got, want)
		}
	}
}

func TestFleetLANNilNeverHooks(t *testing.T) {
	var l *fleetLAN
	if l.remoteHook() != nil || l.remoteMembers() != nil {
		t.Fatal("a nil fleetLAN must not hook the legacy LAN path")
	}
	if hook := l.remoteHook(); hook != nil && hook(lanchat.Message{}) {
		t.Fatal("unreachable")
	}
	if newFleetLAN(nil, nil) != nil {
		t.Fatal("newFleetLAN without a hub and fleet must be nil")
	}
}

// TestFleetLANRoomNeedsHostAndRelays: a single-agent process keeps the legacy
// LAN chat path; once the Room host exists an inbound LAN message enters the
// Room as the remote human's post and shows in the remote members.
func TestFleetLANRoomNeedsHostAndRelays(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	l := &fleetLAN{fleet: fleet, relay: fleet.LAN()}
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	// Zoe's DM to this process's agent (approved by our human): the hub
	// hands it to the Room here.
	msg := lanchat.Message{FromNick: "zoe_dev", FromNodeID: "node-zoe", FromRole: lanchat.RoleHuman,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, Content: "hello from the LAN"}
	if l.room(msg) {
		t.Fatal("without a Room host the legacy LAN chat path must stay")
	}
	if err := fleet.Add(&peers.Agent{Name: "tester", Role: "tester", Workspace: hostWs, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	if !l.room(msg) {
		t.Fatal("with a Room host the message must enter the Room")
	}
	hist := fleet.Room().Since(0)
	if len(hist) == 0 || hist[len(hist)-1].From != "zoe/human" || hist[len(hist)-1].Text != "hello from the LAN" {
		t.Fatalf("the LAN message must be the remote human's Room post: %+v", hist)
	}
	members := l.remoteMembers()
	if len(members) != 1 || members[0] != "zoe/human" {
		t.Fatalf("remote members = %v", members)
	}
	// A message without a nick is never taken (the legacy path drops it).
	if l.room(lanchat.Message{ToNodeID: "node-me", ToRole: lanchat.RoleAgent, Content: "ghost"}) {
		t.Fatal("a nick-less message must not enter the Room")
	}
}

// TestFleetLANRoomTakesOnlyAgentDMs: the Room is entered by what the hub
// addressed to THIS process's agent only - never a broadcast, never a
// human-to-human DM, never another node's agent DM.
func TestFleetLANRoomTakesOnlyAgentDMs(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	l := newFleetLAN(hub, fleet)
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if err := fleet.Add(&peers.Agent{Name: "tester", Role: "tester", Workspace: hostWs, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	dm := func(to, role string) lanchat.Message {
		return lanchat.Message{FromNick: "zoe_dev", FromNodeID: "node-zoe", FromRole: lanchat.RoleHuman, ToNodeID: to, ToRole: role, Content: "hi"}
	}
	for name, m := range map[string]lanchat.Message{
		"broadcast":               dm("", ""),
		"human-to-human":          dm("node-me", lanchat.RoleHuman),
		"another node":            dm("node-them", lanchat.RoleAgent),
		"broadcast to all agents": dm("", lanchat.RoleAgent),
	} {
		if l.room(m) {
			t.Fatalf("%s must not enter the Room", name)
		}
	}
	if !l.room(dm("node-me", lanchat.RoleAgent)) {
		t.Fatal("a DM to this process's agent must enter the Room")
	}
}

// TestFleetLANPublishesRoster: the fleet's agents ride the process's presence
// (Participant.Agents), so a peer learns which agents run here.
func TestFleetLANPublishesRoster(t *testing.T) {
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	l := newFleetLAN(hub, fleet)
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if err := fleet.Add(&peers.Agent{Name: "tester", Role: "tester", Workspace: hostWs, Model: "glm-5.3", Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	l.publishRoster()
	var got []string
	for _, a := range hub.SelfParticipant().Agents {
		got = append(got, a.Name+":"+a.Role+":"+a.Model)
	}
	if want := "home:main:,tester:tester:glm-5.3"; strings.Join(got, ",") != want {
		t.Fatalf("presence roster = %q, want %q", strings.Join(got, ","), want)
	}
	// An unchanged roster does not re-announce (SetFleetRoster compares).
	l.publishRoster()
	if len(hub.SelfParticipant().Agents) != 2 {
		t.Fatal("roster must stay stable")
	}
}
