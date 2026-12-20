package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/util"
)

func TestSendMessageToolDescriptionsClarifyWorkerSemantics(t *testing.T) {
	tool := SendMessageTool{}
	desc := tool.Description()
	for _, want := range []string{
		"swarm teammates",
		"delivers to inbox",
		"prefer swarm_task_create",
		"sub-agents (agent-*)",
		"still-running sub-agent",
		"finished runs never see them",
		"spawn a new agent",
		"Delivery confirms mailbox enqueue only",
		"subagent_context (live events, works for agent-* and tm-*)",
		"teammate_results for a tm-* teammate",
		"best-effort broadcast",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("send_message description should mention %q, got %q", want, desc)
		}
	}

	params := string(tool.Parameters())
	for _, want := range []string{
		"task-like inbox work",
		"still-running sub-agent's conversation",
		"For tracked teammate work, use swarm_task_create",
		"provide the team ID",
	} {
		if !strings.Contains(params, want) {
			t.Fatalf("send_message schema should mention %q, got %s", want, params)
		}
	}
}

func TestSendMessageToSubAgentWarnsBestEffort(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	id := mgr.Spawn("test", "hold for mailbox test", "hold for mailbox test", nil, context.Background())
	mgr.SetCancel(id, func() {})

	tool := SendMessageTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{
		"to":      id,
		"message": "follow-up",
	})
	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %s", result.Content)
	}
	for _, want := range []string{"Mailbox message", "best-effort", "next iteration", "spawn_agent"} {
		if !strings.Contains(result.Content, want) {
			t.Fatalf("sub-agent send result should mention %q, got %q", want, result.Content)
		}
	}
}

func TestSendMessageToTeammateClarifiesUntrackedWork(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("send-message-test", "leader")
	tm, err := mgr.SpawnTeammate(team.ID, "worker", "", nil)
	if err != nil {
		t.Fatalf("SpawnTeammate failed: %v", err)
	}
	defer mgr.DeleteTeam(team.ID)

	tool := SendMessageTool{SwarmMgr: mgr}
	input, _ := json.Marshal(map[string]string{
		"to":      tm.ID,
		"team_id": team.ID,
		"message": "return ok",
	})
	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %s", result.Content)
	}
	for _, want := range []string{"Task-like message", "not tracked", "teammate_results", "swarm_task_create"} {
		if !strings.Contains(result.Content, want) {
			t.Fatalf("teammate send result should mention %q, got %q", want, result.Content)
		}
	}
}

// FR-008: the run's actor is the sender; the transport fallback only applies
// when no actor travels with the context.
func TestSendMessageUsesActorAsSender(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	id := mgr.Spawn("test", "hold for mailbox test", "hold for mailbox test", nil, context.Background())
	mgr.SetCancel(id, func() {})

	tool := SendMessageTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"to": id, "message": "from a worker"})
	res, err := tool.Execute(util.WithActor(context.Background(), "tm-4"), input)
	if err != nil || res.IsError {
		t.Fatalf("send failed: err=%v res=%+v", err, res)
	}
	msgs := mgr.DrainMailbox(id)
	if len(msgs) != 1 {
		t.Fatalf("mailbox messages = %d, want 1", len(msgs))
	}
	if msgs[0].From != "tm-4" {
		t.Fatalf("From = %q, want the actor %q", msgs[0].From, "tm-4")
	}

	// No actor: legacy "main" fallback for the sub-agent mailbox.
	input, _ = json.Marshal(map[string]string{"to": id, "message": "from main"})
	if res, err = tool.Execute(context.Background(), input); err != nil || res.IsError {
		t.Fatalf("send failed: err=%v res=%+v", err, res)
	}
	msgs = mgr.DrainMailbox(id)
	if len(msgs) != 1 || msgs[0].From != "main" {
		t.Fatalf("fallback From = %+v, want main", msgs)
	}
}

func TestMessageSenderFrom(t *testing.T) {
	cases := []struct {
		name     string
		actor    string
		fallback string
		want     string
	}{
		{"actor wins", "tm-2", "leader", "tm-2"},
		{"actor trimmed", "  agent-3 ", "main", "agent-3"},
		{"swarm fallback", "", "leader", "leader"},
		{"mailbox fallback", "   ", "main", "main"},
	}
	for _, c := range cases {
		if got := messageSenderFrom(c.actor, c.fallback); got != c.want {
			t.Fatalf("%s: messageSenderFrom(%q, %q) = %q, want %q", c.name, c.actor, c.fallback, got, c.want)
		}
	}
}

// US4: send_message must surface the terminal-run rejection as an actionable
// tool error instead of a "Mailbox message sent" false success.
func TestSendMessageToTerminalSubagentReturnsActionableError(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	id := mgr.Spawn("done", "task", "", nil, context.Background())
	mgr.Complete(id, "finished", nil)

	tool := SendMessageTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"to": id, "message": "late follow-up"})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("terminal sub-agent send must be an error, got success: %s", res.Content)
	}
	for _, want := range []string{"run has ended", "wait_agent", "task_output", "spawn_agent"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("error should mention %q, got %q", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "Mailbox message sent") {
		t.Fatalf("terminal send still claims success: %q", res.Content)
	}
	if drained := mgr.DrainMailbox(id); len(drained) != 0 {
		t.Fatalf("rejected message was enqueued anyway: %d", len(drained))
	}
}
