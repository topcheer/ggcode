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
