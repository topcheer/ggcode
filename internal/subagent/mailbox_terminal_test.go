package subagent

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// FR-009: a mailbox message to a terminal agent is a silent dead letter in
// the old behavior; it must be rejected with recovery guidance instead.
func TestSendToAgentRejectsTerminalAgents(t *testing.T) {
	cases := []struct {
		name    string
		finish  func(m *Manager, id string)
		status  Status
		wantSub string
	}{
		{
			name:    "completed",
			finish:  func(m *Manager, id string) { m.Complete(id, "done", nil) },
			status:  StatusCompleted,
			wantSub: "run has ended",
		},
		{
			name:    "failed",
			finish:  func(m *Manager, id string) { m.Complete(id, "", context.DeadlineExceeded) },
			status:  StatusFailed,
			wantSub: "run has ended",
		},
		{
			name:    "cancelled",
			finish:  func(m *Manager, id string) { m.Cancel(id) },
			status:  StatusCancelled,
			wantSub: "run has ended",
		},
	}
	for _, c := range cases {
		mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 5})
		id := mgr.Spawn(c.name, "task", "", nil, context.Background())
		c.finish(mgr, id)
		sa, ok := mgr.Get(id)
		if !ok {
			t.Fatalf("%s: agent vanished", c.name)
		}
		if got := sa.getStatus(); got != c.status {
			t.Fatalf("%s: status = %s, want %s", c.name, got, c.status)
		}
		err := mgr.SendToAgent(id, AgentMessage{From: "main", Message: "late"})
		if err == nil {
			t.Fatalf("%s: terminal agent accepted a mailbox message (false success)", c.name)
		}
		for _, want := range []string{string(c.status), c.wantSub, "wait_agent", "task_output", "spawn_agent"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("%s: error %q missing %q", c.name, err.Error(), want)
			}
		}
	}
}

// Pending and running agents keep the mailbox contract.
func TestSendToAgentKeepsPendingAndRunningMailbox(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 5})
	id := mgr.Spawn("pending", "task", "", nil, context.Background())
	if err := mgr.SendToAgent(id, AgentMessage{From: "main", Message: "queued"}); err != nil {
		t.Fatalf("pending agent must accept mailbox messages: %v", err)
	}
	sa, _ := mgr.Get(id)
	sa.setStatus(StatusRunning)
	if err := mgr.SendToAgent(id, AgentMessage{From: "main", Message: "steered"}); err != nil {
		t.Fatalf("running agent must accept mailbox messages: %v", err)
	}
	if got := len(mgr.DrainMailbox(id)); got != 2 {
		t.Fatalf("drained %d messages, want 2", got)
	}
}
