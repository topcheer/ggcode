package tool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// Agent-name addressing: "to" may name an agent of a peer's roster (it rides
// as to_agent) or of this process (a loopback DM); a seat sends under its
// own identity; ambiguous names are refused, never coin-flipped.

// identityPair is a sender hub (with a seat's tool) and a real receiver hub
// mounted on a test server, announced with a Room roster.
func identityPair(t *testing.T, identity string) (LanChatTool, *lanchat.Hub, *lanchat.Hub, *[]lanchat.Message, *sync.Mutex) {
	t.Helper()
	hub := lanchat.NewHub("node-self", "tui", "http://localhost:1", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: "/tmp/test-project"})
	t.Cleanup(hub.Close)
	hub.SetHTTPTimeout(2 * time.Second)
	orig := lanchat.PeerRetryDelayFn
	lanchat.PeerRetryDelayFn = func(int) time.Duration { return 0 }
	t.Cleanup(func() { lanchat.PeerRetryDelayFn = orig })
	tool := LanChatTool{Hub: hub, rateLimiter: newAgentRateLimiter(), dmCooldown: defaultAgentDMCooldown, identity: identity}
	receiver := lanchat.NewHub("node-box", "tui", "http://node-box", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(receiver.Close)
	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, receiver, 0)
	srv := httptest.NewServer(mux) // plain http on loopback: the test's own receiver
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var got []lanchat.Message
	receiver.SetOnAutoApprove(func(m lanchat.Message) { mu.Lock(); got = append(got, m); mu.Unlock() })
	hub.HandlePresence(lanchat.Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Endpoint: srv.URL, Online: true,
		Agents: []lanchat.AgentInfo{{Name: "room", Role: "room"}, {Name: "builder", Role: "developer"}}})
	return tool, hub, receiver, &got, &mu
}

func waitApproved(t *testing.T, mu *sync.Mutex, got *[]lanchat.Message, n int) []lanchat.Message {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(*got) >= n {
			out := append([]lanchat.Message(nil), (*got)[:n]...)
			mu.Unlock()
			return out
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the receiver approved %d message(s), want %d", len(*got), n)
	return nil
}

// TestLanChatSendToRosterAgentNameRidesToAgent: to=<agent name> from the
// peer's roster reaches that agent (to_agent), signed and verified, sent by
// the seat under its own identity.
func TestLanChatSendToRosterAgentNameRidesToAgent(t *testing.T) {
	tool, _, _, got, mu := identityPair(t, "alice_seat")
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"send","to":"Builder","message":"is the API up?"}`))
	if err != nil || result.IsError {
		t.Fatalf("send failed: %v %s", err, result.Content)
	}
	if !strings.Contains(result.Content, "Message sent to builder") {
		t.Fatalf("the report names the agent: %s", result.Content)
	}
	m := waitApproved(t, mu, got, 1)[0]
	if m.ToNodeID != "node-box" || m.ToRole != lanchat.RoleAgent || m.ToAgent != "builder" {
		t.Fatalf("the DM must name the roster agent: %+v", m)
	}
	if m.FromNick != "alice_seat" || m.FromRole != lanchat.RoleAgent || m.FromNodeID != "node-self" || !m.Verified {
		t.Fatalf("the DM must go out under the seat's identity, verified on the node's key: %+v", m)
	}
}

// TestLanChatSendToLocalSeatLoopsBack: to=<a seat of this process> is
// delivered by the sender's own hub (the receiver never sees it), auto-
// approved, and routed to the approval path naming that seat.
func TestLanChatSendToLocalSeatLoopsBack(t *testing.T) {
	tool, hub, receiver, gotRemote, muRemote := identityPair(t, "alice_seat")
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "bob_seat", Role: "main"}})
	var mu sync.Mutex
	var got []lanchat.Message
	hub.SetOnAutoApprove(func(m lanchat.Message) { mu.Lock(); got = append(got, m); mu.Unlock() })
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"send","to":"bob_seat","message":"check the login form"}`))
	if err != nil || result.IsError {
		t.Fatalf("send failed: %v %s", err, result.Content)
	}
	m := waitApproved(t, &mu, &got, 1)[0]
	if m.ToNodeID != "node-self" || m.ToAgent != "bob_seat" || m.FromNick != "alice_seat" {
		t.Fatalf("the local DM must loop back to the seat: %+v", m)
	}
	time.Sleep(30 * time.Millisecond)
	muRemote.Lock()
	defer muRemote.Unlock()
	if len(*gotRemote) != 0 || len(receiver.PendingApprovals()) != 0 {
		t.Fatalf("a local DM must not leave the process: %v %v", *gotRemote, receiver.PendingApprovals())
	}
}

// TestLanChatSendAgentNameAmbiguityIsRefused: an agent name announced by two
// processes, or also carried as a nick by a standalone instance, is an error;
// to_agent naming a second agent for the same recipient is refused too.
func TestLanChatSendAgentNameAmbiguityIsRefused(t *testing.T) {
	tool, hub, _, _, _ := identityPair(t, "")
	hub.HandlePresence(lanchat.Participant{NodeID: "node-b", HumanNick: "b", AgentNick: "b_dev_agent", Endpoint: "http://localhost:3", Online: true,
		Agents: []lanchat.AgentInfo{{Name: "builder", Role: "developer"}}})
	hub.HandlePresence(lanchat.Participant{NodeID: "n-room", HumanNick: "room", AgentNick: "room_dev_agent", Endpoint: "http://localhost:4", Online: true})
	hub.HandlePresence(lanchat.Participant{NodeID: "node-c", HumanNick: "c", AgentNick: "c_dev_agent", Endpoint: "http://localhost:5", Online: true,
		Agents: []lanchat.AgentInfo{{Name: "solo", Role: "developer"}}})
	cases := []struct {
		name, to, toAgent, want string
	}{
		{name: "two processes", to: "builder", want: "announced by 2 processes"},
		{name: "name and nick", to: "room", want: "both an agent name and a nickname"},
		{name: "to_agent conflict", to: "solo", toAgent: "room", want: "already names an agent"},
	}
	for _, c := range cases {
		in := map[string]any{"action": "send", "to": c.to, "message": "hi"}
		if c.toAgent != "" {
			in["to_agent"] = c.toAgent
		}
		raw, _ := json.Marshal(in)
		result, _ := tool.Execute(context.Background(), raw)
		if !result.IsError || !strings.Contains(result.Content, c.want) {
			t.Errorf("%s: got %q, want an error mentioning %q", c.name, result.Content, c.want)
		}
	}
}

// TestLanChatSeatSetIdentityAnnouncesLANIdentity: set_identity from a seat's
// tool is the seat's own nick/role/team (the standalone meaning), announced
// in the roster the peer receives, and its DMs then carry nick_role.
func TestLanChatSeatSetIdentityAnnouncesLANIdentity(t *testing.T) {
	tool, hub, receiver, got, mu := identityPair(t, "alice_seat")
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "alice_seat", Role: "main"}, {Name: "bob_seat", Role: "worker"}})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"set_identity","nick":"alice","role":"developer","team":"infra"}`))
	if err != nil || res.IsError {
		t.Fatalf("set_identity failed: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "Identity updated for alice_seat") || !strings.Contains(res.Content, "alice_developer_agent") || !strings.Contains(res.Content, "announced") {
		t.Fatalf("the report must name the seat, its LAN nick and the announcement: %s", res.Content)
	}
	id, ok := hub.SeatIdentityOf("alice_seat")
	if !ok || id.Nick != "alice" || id.Role != "developer" || id.Team != "infra" {
		t.Fatalf("seat identity = %+v %v", id, ok)
	}
	// The peer's list line shows the identity, and a DM goes out under it.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p := participantByNode(receiver, "node-self"); p != nil && len(p.Agents) == 2 && p.Agents[0].Nick == "alice_developer_agent" && p.Agents[0].Team == "infra" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if p := participantByNode(receiver, "node-self"); p == nil || len(p.Agents) == 2 && p.Agents[0].Nick != "alice_developer_agent" {
		t.Fatalf("the peer must receive the roster with the identity: %+v", p)
	}
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"send","to":"builder","message":"infra standup?"}`))
	if err != nil || res.IsError {
		t.Fatalf("send failed: %v %s", err, res.Content)
	}
	m := waitApproved(t, mu, got, 1)[0]
	if m.FromNick != "alice_developer_agent" || m.ToAgent != "builder" || !m.Verified {
		t.Fatalf("the DM must carry the seat's nick_role agent nick: %+v", m)
	}
	// The peer's roster resolves the LAN nick back to the seat for a reply.
	if name := receiver.RosterAgentName("node-self", "alice_developer_agent"); name != "alice_seat" {
		t.Fatalf("RosterAgentName by LAN nick = %q", name)
	}
	// A bad nick is refused with the rule, not half-applied.
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"set_identity","nick":"al_ice"}`))
	if !res.IsError || !strings.Contains(res.Content, "'_'") {
		t.Fatalf("a nick with '_' must be refused: %+v", res)
	}
	if id, _ := hub.SeatIdentityOf("alice_seat"); id.Nick != "alice" {
		t.Fatalf("a refused change must not apply: %+v", id)
	}
}

func participantByNode(h *lanchat.Hub, nodeID string) *lanchat.Participant {
	for _, p := range h.Participants() {
		if p.NodeID == nodeID {
			cp := p
			return &cp
		}
	}
	return nil
}

// TestLanChatSendTeamAsSeatReachesLocalAndRemoteSeats: send_team from a seat
// reaches every member of its team - the standalone instance in it, the
// seat of another Room's roster in it (to_agent names it), and the seat of
// this process in it (loopback) - and nobody else.
func TestLanChatSendTeamAsSeatReachesLocalAndRemoteSeats(t *testing.T) {
	tool, hub, _, got, mu := identityPair(t, "alice_seat")
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "alice_seat", Role: "main"}, {Name: "bob_seat", Role: "main"}, {Name: "carol_seat", Role: "main"}})
	for seat, id := range map[string][2]string{"alice_seat": {"alice", "infra"}, "bob_seat": {"bob", "infra"}, "carol_seat": {"carol", "web"}} {
		if _, err := hub.SetSeatIdentity(seat, id[0], "developer", id[1]); err != nil {
			t.Fatal(err)
		}
	}
	// The peer's roster: one seat in infra, one in web; a standalone instance in infra.
	hub.HandlePresence(lanchat.Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Endpoint: endpointOf(hub, "node-box"), Online: true,
		Agents: []lanchat.AgentInfo{{Name: "builder", Role: "developer", Team: "infra"}, {Name: "other", Role: "developer", Team: "web"}}})
	soloGot, soloMu := standalonePeer(t, hub, "node-solo", "infra")
	var local []lanchat.Message
	hub.SetOnAutoApprove(func(m lanchat.Message) { mu.Lock(); local = append(local, m); mu.Unlock() })

	res, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"send_team","team":"infra","message":"standup in 5"}`))
	if err != nil || res.IsError {
		t.Fatalf("send_team failed: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "to 3/3 members of team \"infra\"") || !strings.Contains(res.Content, "bob_seat") || !strings.Contains(res.Content, "builder") || !strings.Contains(res.Content, "solo") {
		t.Fatalf("the report must name the three members: %s", res.Content)
	}
	// Remote: the peer's roster seat (to_agent) and the standalone instance
	// (its own receiver: a hub takes only the messages addressed to it).
	remote := waitApproved(t, mu, got, 1)
	if m := remote[0]; m.ToNodeID != "node-box" || m.ToAgent != "builder" || m.FromNick != "alice_developer_agent" || !m.Verified {
		t.Fatalf("the peer's infra seat must get the DM to_agent-named: %+v", m)
	}
	solo := waitApproved(t, soloMu, soloGot, 1)[0]
	if solo.ToNodeID != "node-solo" || solo.ToAgent != "" || solo.FromNick != "alice_developer_agent" || !solo.Verified {
		t.Fatalf("the standalone infra instance must get the DM: %+v", solo)
	}
	// Local: the loopback to bob only (the sender itself and carol are not members).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(local)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	localCopy := append([]lanchat.Message(nil), local...)
	mu.Unlock()
	if len(localCopy) != 1 || localCopy[0].ToAgent != "bob_seat" || localCopy[0].FromNick != "alice_developer_agent" || !localCopy[0].Verified {
		t.Fatalf("the local infra seat must get one loopback DM: %+v", localCopy)
	}
	// A team nobody is in names the teams that exist.
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"send_team","team":"nobody","message":"x"}`))
	if !res.IsError || !strings.Contains(res.Content, "Valid teams:") || !strings.Contains(res.Content, "web") {
		t.Fatalf("an empty team must list the valid teams: %+v", res)
	}
}

// A seat that never ran set_identity is still a member of its Room's team:
// the roster publish gave it the default identity in the process identity's
// team, so send_team to that team reaches the sibling seats (owner report
// 2026-12-31: "No online participants in team" for the Room's own team).
func TestLanChatSendTeamAsSeatReachesDefaultIdentitySeats(t *testing.T) {
	tool, hub, _, _, mu := identityPair(t, "alice_seat")
	hub.SetNickRoleTeam("root", "developer", "ops")
	// The sibling seats run in the "ops" workspace: their default team is
	// that workspace's (not the process identity's).
	hub.SetFleetRoster([]lanchat.AgentInfo{{Name: "alice_seat", Role: "main", Workspace: "/work/ops"}, {Name: "bob_seat", Role: "main", Workspace: "/work/ops"}, {Name: "carol_seat", Role: "tester", Workspace: "/work/ops"}})
	var local []lanchat.Message
	hub.SetOnAutoApprove(func(m lanchat.Message) { mu.Lock(); local = append(local, m); mu.Unlock() })

	res, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"send_team","team":"ops","message":"standup in 5"}`))
	if err != nil || res.IsError {
		t.Fatalf("send_team failed: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "to 2/2 members of team \"ops\"") || !strings.Contains(res.Content, "bob_seat") || !strings.Contains(res.Content, "carol_seat") {
		t.Fatalf("the report must name both default-identity seats: %s", res.Content)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(local) >= 2 {
			mu.Unlock()
			break
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	localCopy := append([]lanchat.Message(nil), local...)
	mu.Unlock()
	to := map[string]bool{}
	for _, m := range localCopy {
		to[m.ToAgent] = true
		if m.FromNick != "alice-seat_main_agent" || !m.Verified {
			t.Fatalf("the sender is the seat's default identity: %+v", m)
		}
	}
	if len(localCopy) != 2 || !to["bob_seat"] || !to["carol_seat"] {
		t.Fatalf("both sibling seats must get one loopback DM: %+v", localCopy)
	}
}

// standalonePeer is a second receiver (its own hub on a test server) the
// sender announces as a standalone instance in team.
func standalonePeer(t *testing.T, hub *lanchat.Hub, nodeID, team string) (*[]lanchat.Message, *sync.Mutex) {
	t.Helper()
	receiver := lanchat.NewHub(nodeID, "tui", "http://"+nodeID, "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(receiver.Close)
	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, receiver, 0)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var got []lanchat.Message
	receiver.SetOnAutoApprove(func(m lanchat.Message) { mu.Lock(); got = append(got, m); mu.Unlock() })
	hub.HandlePresence(lanchat.Participant{NodeID: nodeID, HumanNick: "solo_dev", AgentNick: "solo_dev_agent", Endpoint: srv.URL, Team: team, Online: true})
	return &got, &mu
}

func endpointOf(h *lanchat.Hub, nodeID string) string {
	if p := participantByNode(h, nodeID); p != nil {
		return p.Endpoint
	}
	return ""
}
