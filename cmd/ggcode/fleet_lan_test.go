package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/peers"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// TestFleetLANLocalDMToADepartedSeatIsNACKed: a seat's DM to a seat that left
// THIS Room is answered the way a remote sender would be - the NACK loops
// back through the hub into the sender's own panel (hub_nack.go), the
// sender's delivery receipt records the refusal, nobody is woken; the post
// stays in the Room as the record.
func TestFleetLANLocalDMToADepartedSeatIsNACKed(t *testing.T) {
	fleet, l, hub, tester := identityFleet(t)
	var mu sync.Mutex
	var got []lanchat.Message
	hub.SetCallbacks(func(m lanchat.Message) { mu.Lock(); got = append(got, m); mu.Unlock() },
		func(lanchat.Receipt) {}, func(lanchat.Participant) {}, func(string, string) {}, func(lanchat.PendingAgentMsg) {}, func(string, string, string) {})
	msg := lanchat.Message{ID: "dm-local", FromNick: "tester", FromNodeID: "node-me", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: "ghost", Content: "are you there?"}
	if !l.room(msg) {
		t.Fatal("a local DM must enter the Room")
	}
	deadline := time.Now().Add(3 * time.Second)
	var nack lanchat.Message
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, m := range got {
			if lanchat.IsNACK(m) {
				nack = m
			}
		}
		mu.Unlock()
		if nack.ID != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if nack.ID == "" {
		t.Fatal("the sender never got the NACK")
	}
	at := procNick(hub.AgentNick())
	if nack.ToNodeID != "node-me" || nack.ToRole != lanchat.RoleAgent || nack.ToAgent != "tester" || nack.FromRole != lanchat.RoleAgent {
		t.Fatalf("the NACK must come back to the sending seat's agent role naming it: %+v", nack)
	}
	n, sentence, ok := lanchat.ParseNACK(nack.Content)
	// The roster names every seat by its id (its LAN identity): the sender
	// reads the ids it may address (seat ids, owner ruling 2027-01-01).
	if !ok || n.ID != "dm-local" || n.Agent != "ghost" || n.At != at || strings.Join(n.Roster, ",") != fleet.SeatID(homeAgentName)+",tester_tester_agent,room" {
		t.Fatalf("NACK head = %+v (%v), sentence %q", n, ok, sentence)
	}
	if fleet.SeatID(homeAgentName) != hub.AgentNick() {
		t.Fatalf("the home agent's id is the process agent nick, got %q", fleet.SeatID(homeAgentName))
	}
	if !strings.Contains(sentence, "(agents here: "+strings.Join([]string{hub.AgentNick(), "tester_tester_agent", "room"}, ", ")+")") {
		t.Fatalf("the NACK sentence lists the seat ids: %q", sentence)
	}
	if seat := hub.SeatForInbound(nack); seat != "tester" {
		t.Fatalf("the NACK belongs to the sending seat, got %q", seat)
	}
	if rs := hub.DeliveryReceipts("dm-local"); len(rs) != 1 || rs[0].Status != lanchat.StatusFailed || rs[0].Reason != "no agent ghost at "+at {
		t.Fatalf("the sender's receipt must record the refusal, got %+v", rs)
	}
	if got := runnerTexts(tester); len(got) != 0 {
		t.Fatalf("nobody is woken by a DM to a departed seat, got %#v", got)
	}
	hist := fleet.Room().Since(0)
	if last := hist[len(hist)-1]; last.From != "tester" || len(last.Mentions) != 1 || last.Mentions[0] != "ghost" {
		t.Fatalf("the post stays in the Room as the record: %+v", last)
	}
	// A DM to a seat that exists is routed, not refused.
	if !l.room(lanchat.Message{ID: "dm-live", FromNick: homeAgentName, FromNodeID: "node-me", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: "tester", Content: "still there?"}) {
		t.Fatal("a DM to a live seat must enter the Room")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(runnerTexts(tester)) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runnerTexts(tester); len(got) != 1 || !strings.Contains(got[0], "still there?") {
		t.Fatalf("the live seat must be woken once, got %#v", got)
	}
	mu.Lock()
	nacks := 0
	for _, m := range got {
		if lanchat.IsNACK(m) {
			nacks++
		}
	}
	mu.Unlock()
	if nacks != 1 {
		t.Fatalf("only the departed seat's DM is NACKed, got %d", nacks)
	}
}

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

// identityFleet is a fleet with a home agent and a seat "tester", its Room
// host, and a LAN wiring on a hub whose node is node-me.
func identityFleet(t *testing.T) (*peers.Fleet, *fleetLAN, *lanchat.Hub, *fakeRunner) {
	t.Helper()
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	hub := lanchat.NewHub("node-me", "tui", "http://node-me", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHTTPTimeout(20 * time.Millisecond)
	orig := lanchat.PeerRetryDelayFn
	lanchat.PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { lanchat.PeerRetryDelayFn = orig })
	l := newFleetLAN(hub, fleet)
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	tester := &fakeRunner{}
	if err := fleet.Add(&peers.Agent{Name: "tester", Role: "tester", Workspace: hostWs, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, tester); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	l.publishRoster()
	return fleet, l, hub, tester
}

func runnerTexts(r *fakeRunner) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

// TestFleetLANRoomTakesASeatDMFromThisProcess: a seat's DM to a seat of the
// same process is a Room post from the sender that wakes the target; the
// relay never sends it out (the hub's endpoint is unreachable, so a relayed
// DM would show as a failed send on the hub).
func TestFleetLANRoomTakesASeatDMFromThisProcess(t *testing.T) {
	fleet, l, hub, tester := identityFleet(t)
	msg := lanchat.Message{FromNick: homeAgentName, FromNodeID: "node-me", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: "tester", Content: "check the login form"}
	if !l.room(msg) {
		t.Fatal("a seat's DM to a local seat must enter the Room")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(runnerTexts(tester)) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runnerTexts(tester); len(got) == 0 || !strings.Contains(got[0], "check the login form") {
		t.Fatalf("tester must be woken by the local DM, got %v", got)
	}
	hist := fleet.Room().Since(0)
	last := hist[len(hist)-1]
	if last.From != homeAgentName || len(last.Mentions) != 1 || last.Mentions[0] != "tester" {
		t.Fatalf("the local DM must be the sender's post to tester: %+v", last)
	}
	if l.remoteMembers() != nil && len(l.remoteMembers()) != 0 {
		t.Fatalf("a local sender must not become a remote member: %v", l.remoteMembers())
	}
	// Nothing left the process: the hub recorded no outbound message.
	if ms := hub.Messages(); len(ms) != 0 {
		t.Fatalf("a local DM must not be sent over the LAN: %+v", ms)
	}
	// The process identity addressed without an agent is its owner's.
	plain := lanchat.Message{FromNick: "tester", FromNodeID: "node-me", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, Content: "status?"}
	if !l.room(plain) {
		t.Fatal("a seat's DM to the process identity must reach the home agent")
	}
	hist = fleet.Room().Since(0)
	if last = hist[len(hist)-1]; last.From != "tester" || len(last.Mentions) != 1 || last.Mentions[0] != homeAgentName {
		t.Fatalf("the DM to the identity must be tester's post to the home agent: %+v", last)
	}
}

// TestFleetLANRoomNamesTheSendingSeat: a seat of another process writes under
// its own name; the Room member names it (nick/<seat>) and our reply to it
// goes out under the answering seat's identity with ToAgent = that seat.
func TestFleetLANRoomNamesTheSendingSeat(t *testing.T) {
	fleet, l, hub, _ := identityFleet(t)
	hub.HandlePresence(lanchat.Participant{NodeID: "node-zoe", HumanNick: "zoe", AgentNick: "zoe_dev_agent", Endpoint: "http://node-zoe", Online: true,
		Agents: []lanchat.AgentInfo{{Name: "zoe_seat", Role: "main"}}})
	msg := lanchat.Message{FromNick: "zoe_seat", FromNodeID: "node-zoe", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: "tester", Content: "tester, is the API up?"}
	if !l.room(msg) {
		t.Fatal("a seat's DM naming our seat must enter the Room")
	}
	if members := l.remoteMembers(); len(members) != 1 || members[0] != "zoe/zoe_seat" {
		t.Fatalf("the sending seat must be the remote member: %v", members)
	}
	if _, err := fleet.Say("tester", "yes, since 9:00"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(hub.Messages()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	ms := hub.Messages()
	if len(ms) != 1 {
		t.Fatalf("tester's answer must go out once, got %+v", ms)
	}
	if m := ms[0]; m.FromNick != "tester_tester_agent" || m.ToNodeID != "node-zoe" || m.ToRole != lanchat.RoleAgent || m.ToAgent != "zoe_seat" {
		t.Fatalf("the reply must go out under the seat's default identity to the asking seat: %+v", m)
	}
}

// TestSeatLANIdentity: a main agent sends under its own name, the home agent
// and the Room host under the process identity.
func TestSeatLANIdentity(t *testing.T) {
	cases := []struct {
		spec peers.AgentSpec
		want string
	}{
		{spec: peers.AgentSpec{Name: "creator_dev_agent", Role: "main"}, want: "creator_dev_agent"},
		{spec: peers.AgentSpec{Name: homeAgentName, Role: "main", Home: true}, want: ""},
		{spec: peers.AgentSpec{Name: peers.NameRoom, Role: peers.RoleRoom}, want: ""},
		{spec: peers.AgentSpec{Name: "  spaced  ", Role: "main"}, want: "spaced"},
	}
	for _, c := range cases {
		if got := seatLANIdentity(c.spec); got != c.want {
			t.Errorf("%s: seatLANIdentity = %q, want %q", c.spec.Name, got, c.want)
		}
	}
}

// lanProcess is one ggcode process on the test's LAN: a hub mounted on a
// test server, so another hub's DM travels over real HTTP.
func lanProcess(t *testing.T, node, key string) (*lanchat.Hub, *httptest.Server) {
	t.Helper()
	hub := lanchat.NewHub(node, "tui", "http://"+node, key, lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	hub.SetHTTPTimeout(2 * time.Second)
	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, hub, 0)
	srv := httptest.NewServer(mux) // plain http on loopback: the test's own peer
	t.Cleanup(srv.Close)
	return hub, srv
}

// TestFleetLANTwoProcessesOldPeerFindsTheRoom: the 12:34 incident end to end
// over HTTP - a standalone agent (old-style DM, no to_agent) writes to a
// process that now runs a Room: its DM wakes the home agent (the identity it
// addressed), the answer comes back to the AGENT role; a seat's DM names the
// seat and is answered under the seat's identity; a seat's DM to a local seat
// never leaves the process.
func TestFleetLANTwoProcessesOldPeerFindsTheRoom(t *testing.T) {
	orig := lanchat.PeerRetryDelayFn
	lanchat.PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { lanchat.PeerRetryDelayFn = orig })
	hubA, srvA := lanProcess(t, "node-a", "test-key")
	if err := hubA.SetNickRoleTeam("burrow_ios", "dev", ""); err != nil {
		t.Fatal(err)
	}
	var muA sync.Mutex
	var answered []lanchat.Message
	hubA.SetOnAutoApprove(func(m lanchat.Message) { muA.Lock(); answered = append(answered, m); muA.Unlock() })
	hostWs := t.TempDir()
	fleet := newTestFleet(t, hostWs)
	fleet.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fakeRunner{}, nil }
	hubB, srvB := lanProcess(t, "node-b", "test-key")
	if err := hubB.SetNickRoleTeam("asc_dev", "agent", ""); err != nil {
		t.Fatal(err)
	}
	l := newFleetLAN(hubB, fleet)
	home := &fakeRunner{}
	if err := fleet.Add(&peers.Agent{Name: homeAgentName, Role: "main", Workspace: hostWs, Home: true, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, home); err != nil {
		t.Fatal(err)
	}
	tester := &fakeRunner{}
	if err := fleet.Add(&peers.Agent{Name: "tester", Role: "tester", Workspace: hostWs, Status: peers.StatusIdle, Ring: peers.NewRing(10)}, tester); err != nil {
		t.Fatal(err)
	}
	if _, err := fleet.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	l.publishRoster()
	hubB.SetOnAutoApprove(func(m lanchat.Message) { l.room(m) })
	hubA.HandlePresence(lanchat.Participant{NodeID: "node-b", HumanNick: "asc_dev", AgentNick: "asc_dev_agent", Endpoint: srvB.URL, Online: true,
		Agents: []lanchat.AgentInfo{{Name: "room", Role: "room"}, {Name: homeAgentName, Role: "main"}, {Name: "tester", Role: "tester"}}})
	hubB.HandlePresence(lanchat.Participant{NodeID: "node-a", HumanNick: "burrow_ios", AgentNick: "burrow_ios_dev_agent", Endpoint: srvA.URL, Online: true})

	waitTexts := func(r *fakeRunner, n int) []string {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if got := runnerTexts(r); len(got) >= n {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("runner got %d text(s), want %d", len(runnerTexts(r)), n)
		return nil
	}
	waitAnswered := func(n int) []lanchat.Message {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			muA.Lock()
			if len(answered) >= n {
				out := append([]lanchat.Message(nil), answered[:n]...)
				muA.Unlock()
				return out
			}
			muA.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
		muA.Lock()
		defer muA.Unlock()
		t.Fatalf("node-a got %d answer(s), want %d: %+v", len(answered), n, answered)
		return nil
	}

	// 1. The old peer addresses the process by its nick: no to_agent.
	if _, err := hubA.SendAsAgentMsg(context.Background(), "node-b", lanchat.RoleAgent, "asc_dev_agent: build (3) status?"); err != nil {
		t.Fatal(err)
	}
	waitTexts(home, 1)
	if _, err := fleet.Say(homeAgentName, "processing, 10 min"); err != nil {
		t.Fatal(err)
	}
	m := waitAnswered(1)[0]
	// The wire prefix is the speaking seat's id: the process agent nick for
	// home (seat ids), so the peer's Room names it back and its human reads
	// the id to address.
	if m.ToNodeID != "node-a" || m.ToRole != lanchat.RoleAgent || m.FromNodeID != "node-b" || m.FromNick != "asc_dev_agent" || !strings.HasPrefix(m.Content, "<asc_dev_agent> processing") {
		t.Fatalf("the answer must reach node-a's AGENT role from the process identity: %+v", m)
	}

	// 2. The old peer addresses a seat by name: the seat answers as itself,
	// under its default identity (name_role, given when the roster was
	// published), the wire prefix naming it by that id.
	if _, err := hubA.SendToMsg(context.Background(), lanchat.DirectTarget{NodeID: "node-b", Role: lanchat.RoleAgent, Agent: "tester"}, "tester, is the API up?", true); err != nil {
		t.Fatal(err)
	}
	waitTexts(tester, 1)
	if _, err := fleet.Say("tester", "yes, since 9:00"); err != nil {
		t.Fatal(err)
	}
	m = waitAnswered(2)[1]
	if m.ToAgent != "agent" || m.FromNick != "tester_tester_agent" || !strings.HasPrefix(m.Content, "<tester_tester_agent> yes") {
		t.Fatalf("the seat's answer must come from the seat's identity: %+v", m)
	}

	// 3. A seat's DM to a local seat: a Room post only, nothing on the LAN.
	seatTool := toolpkg.NewLanChatTool(hubB, config.LanChatConfig{}).WithIdentity("tester")
	result, err := seatTool.Execute(context.Background(), json.RawMessage(`{"action":"send","to":"home","message":"check the login form"}`))
	if err != nil || result.IsError {
		t.Fatalf("local send failed: %v %s", err, result.Content)
	}
	before := len(runnerTexts(home))
	waitTexts(home, before+1)
	if got := runnerTexts(home); !strings.Contains(got[len(got)-1], "check the login form") {
		t.Fatalf("the home agent must get the local DM, got %q", got[len(got)-1])
	}
	time.Sleep(50 * time.Millisecond)
	muA.Lock()
	defer muA.Unlock()
	if len(answered) != 2 {
		t.Fatalf("a local DM must not reach the LAN: %+v", answered)
	}
}

// TestFleetLANLocalDMAcceptsASeatLANNick: a to_agent may name one of our seats
// by its LAN nick (the nick_role the roster announces): the host's sender
// resolves it, the post routes to the seat under its roster name and no NACK
// goes out (owner 2027-01-01: seat id and lanchat id converge - either must
// address a seat).
func TestFleetLANLocalDMAcceptsASeatLANNick(t *testing.T) {
	fleet, l, hub, tester := identityFleet(t)
	id, err := hub.SetSeatIdentity("tester", "qa", "dev", "gg")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []lanchat.Message
	hub.SetCallbacks(func(m lanchat.Message) { mu.Lock(); got = append(got, m); mu.Unlock() },
		func(lanchat.Receipt) {}, func(lanchat.Participant) {}, func(string, string) {}, func(lanchat.PendingAgentMsg) {}, func(string, string, string) {})
	msg := lanchat.Message{ID: "dm-nick", FromNick: homeAgentName, FromNodeID: "node-me", FromRole: lanchat.RoleAgent,
		ToNodeID: "node-me", ToRole: lanchat.RoleAgent, ToAgent: id.LANNick(), Content: "check the login form"}
	if !l.room(msg) {
		t.Fatal("a DM naming a seat by its LAN nick must enter the Room")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(runnerTexts(tester)) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runnerTexts(tester); len(got) == 0 || !strings.Contains(got[0], "check the login form") {
		t.Fatalf("the seat must be woken by the DM naming its LAN nick, got %#v", got)
	}
	hist := fleet.Room().Since(0)
	if last := hist[len(hist)-1]; last.From != homeAgentName || len(last.Mentions) != 1 || last.Mentions[0] != "tester" {
		t.Fatalf("the post must mention the seat by its roster name: %+v", last)
	}
	mu.Lock()
	nacks := 0
	for _, m := range got {
		if lanchat.IsNACK(m) {
			nacks++
		}
	}
	mu.Unlock()
	if nacks != 0 {
		t.Fatalf("a DM naming a seat by its LAN nick must not be NACKed, got %d", nacks)
	}
}
