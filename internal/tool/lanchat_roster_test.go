package tool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// TestLanChatListShowsTheFleetRoster: a peer's announced agents (its Room
// roster) show on its detail line as "agents=name:role,...", so a sender
// knows which agent a to_agent names.
func TestLanChatListShowsTheFleetRoster(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	hub.HandlePresence(lanchat.Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Online: true,
		Agents: []lanchat.AgentInfo{{Name: "room", Role: "room"}, {Name: "builder", Role: "developer"}, {Name: "plain"}}})
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result.Content, "node=node-box  agents=room:room,builder:developer,plain") {
		t.Fatalf("the roster must show on the peer's detail line:\n%s", result.Content)
	}
	// A peer without a fleet carries no agents= field.
	if strings.Count(result.Content, "agents=") != 1 {
		t.Fatalf("only the fleet peer carries agents=:\n%s", result.Content)
	}
}

// TestLanChatListNamesAWorkingSeat: a seat that is not idle says so on the
// agents= line ("[working]") - a seat whose sub-agents or teammates run is
// announced working by its host (owner request 2027-01-02) - so a sender
// reads which agent of a peer is active; idle seats stay bare.
func TestLanChatListNamesAWorkingSeat(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	hub.HandlePresence(lanchat.Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Online: true,
		Agents: []lanchat.AgentInfo{{Name: "room", Role: "room", Status: "idle"}, {Name: "builder", Role: "developer", Status: "working"}}})
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if !strings.Contains(result.Content, "agents=room:room,builder:developer [working]") {
		t.Fatalf("a working seat must be marked on the agents= line:\n%s", result.Content)
	}
}

// TestLanChatSendToAgentRidesTheWire: the send action's to_agent reaches the
// recipient as Message.ToAgent on a direct message to its agent role (and
// the approval rule is untouched: a human's DM to an agent still waits).
func TestLanChatSendToAgentRidesTheWire(t *testing.T) {
	// Both seats share a key (LAN chat's HTTP carries X-API-Key); the test
	// server is plain http on loopback.
	hub := lanchat.NewHub("node-self", "tui", "http://localhost:1", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: "/tmp/test-project"})
	t.Cleanup(hub.Close)
	hub.SetHTTPTimeout(2 * time.Second)
	if err := hub.SetNickRoleTeam("zoe", "developer", "ggcode"); err != nil {
		t.Fatal(err)
	}
	tool := LanChatTool{Hub: hub, rateLimiter: newAgentRateLimiter(), dmCooldown: defaultAgentDMCooldown}
	receiver := lanchat.NewHub("node-box", "tui", "http://node-box", "test-key", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(receiver.Close)
	mux := http.NewServeMux()
	lanchat.MountHandlers(mux, receiver, 0)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	hub.HandlePresence(lanchat.Participant{NodeID: "node-box", HumanNick: "box_dev", AgentNick: "box_dev_agent", Endpoint: srv.URL, Online: true,
		Agents: []lanchat.AgentInfo{{Name: "room", Role: "room"}}})

	result, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"send","to":"box_dev_agent","as_agent":false,"to_role":"agent","to_agent":"room","message":"status?"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result.IsError {
		t.Fatalf("send returned error: %s", result.Content)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pending := receiver.PendingApprovals(); len(pending) == 1 {
			m := pending[0].Message
			if m.ToRole != lanchat.RoleAgent || m.ToAgent != "room" || m.FromRole != lanchat.RoleHuman {
				t.Fatalf("the DM must name the agent and still wait for approval: %+v", m)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the receiver did not get the DM: %v", receiver.PendingApprovals())
}
