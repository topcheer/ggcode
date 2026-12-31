package tool

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

func TestLanChatSendRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Role:      "dev",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	r2, err := tool.doSend(ctx, "hello again", []string{"node-bob"}, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r2.IsError {
		t.Fatal("second DM to same recipient should be rate-limited")
	}
	if !strings.Contains(r2.Content, "rate-limited") {
		t.Errorf("expected 'rate-limited' in error, got: %s", r2.Content)
	}
	if !strings.Contains(r2.Content, "bob_dev_agent") {
		t.Errorf("error should mention the recipient nick, got: %s", r2.Content)
	}

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-carol",
		HumanNick: "carol_qa",
		AgentNick: "carol_qa_agent",
		Endpoint:  "http://localhost:3",
		Role:      "qa",
		Online:    true,
	})
	r3, err := tool.doSend(ctx, "hi carol", []string{"node-carol"}, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if r3.IsError && strings.Contains(r3.Content, "rate-limited") {
		t.Errorf("DM to different recipient should not be rate-limited: %s", r3.Content)
	}
}

func TestLanChatSendAsHumanNotRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Role:      "dev",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	for i := 0; i < 3; i++ {
		r, err := tool.doSend(ctx, "msg "+string(rune('0'+i)), []string{"node-bob"}, false, "")
		if err != nil {
			t.Fatalf("unexpected error on msg %d: %v", i, err)
		}
		if r.IsError && strings.Contains(r.Content, "rate-limited") {
			t.Errorf("human DM %d should not be rate-limited: %s", i, r.Content)
		}
	}
}

func TestLanChatBroadcastRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Role:      "dev",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	r2, err := tool.doBroadcastAll(ctx, "announcement", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r2.IsError {
		t.Fatal("broadcast within DM cooldown should be rate-limited")
	}
	if !strings.Contains(r2.Content, "rate-limited") {
		t.Errorf("expected 'rate-limited' in error, got: %s", r2.Content)
	}
}

func TestLanChatBroadcastAsHumanNotRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Online:    true,
	})

	for i := 0; i < 3; i++ {
		r, err := tool.doBroadcastAll(ctx, "msg", false)
		if err != nil {
			t.Fatalf("unexpected error on msg %d: %v", i, err)
		}

		if r.IsError && strings.Contains(r.Content, "rate-limited") {
			t.Errorf("human broadcast %d should not be rate-limited: %s", i, r.Content)
		}
	}
}

func TestFormatCooldown(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{30 * time.Second, "30s"},
		{90 * time.Second, "1m 30s"},
		{5 * time.Minute, "5m"},
		{5*time.Minute + 15*time.Second, "5m 15s"},
	}
	for _, tc := range tests {
		got := formatCooldown(tc.d)
		if got != tc.want {
			t.Errorf("formatCooldown(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestLanChatSendPartialRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Role:      "dev",
		Online:    true,
	})
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-carol",
		HumanNick: "carol_qa",
		AgentNick: "carol_qa_agent",
		Endpoint:  "http://localhost:3",
		Role:      "qa",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	r2, err := tool.doSend(ctx, "team update", []string{"node-bob", "node-carol"}, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if strings.Contains(r2.Content, "All recipients are rate-limited") {
		t.Errorf("carol should not be rate-limited: %s", r2.Content)
	}

	if !strings.Contains(r2.Content, "bob_dev_agent") {
		t.Errorf("result should mention rate-limited bob_dev_agent: %s", r2.Content)
	}

	if strings.Contains(r2.Content, "carol_qa_agent: rate-limited") {
		t.Errorf("carol should not be rate-limited: %s", r2.Content)
	}
}

// OnInboundDM drops the per-pair cooldown for a peer that just wrote in (a
// reply must never be rate-limited) and stays a no-op with no limiter or no
// Hub wired - without the early return resetDMForPeer would dereference a
// nil limiter / nil Hub, so panic is the only failure mode of those two arms.
// Folds the former TestOnInboundDM_NilGuard.
func TestOnInboundDM(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		{name: "NilLimiterNoPanic", fn: func(t *testing.T, _ string) {
			tool, _ := newTestLanChatTool(t)
			tool.rateLimiter = nil
			tool.OnInboundDM("node-bob")
		}},
		{name: "NilHubNoPanic", fn: func(t *testing.T, _ string) {
			tool, _ := newTestLanChatTool(t)
			tool.Hub = nil
			tool.OnInboundDM("node-bob")
		}},
		{name: "ResetsPairCooldown", fn: func(t *testing.T, name string) {
			tool, hub := newTestLanChatTool(t)
			self := hub.NodeID()
			tool.rateLimiter.recordDM(self, "node-bob")
			if blk := tool.rateLimiter.checkDMBlock(self, "node-bob", tool.dmCooldown); blk.dimension != "pair" {
				t.Fatalf("%s: precondition: bob must be in the pair cooldown, got %q", name, blk.dimension)
			}
			tool.OnInboundDM("node-bob")
			if blk := tool.rateLimiter.checkDMBlock(self, "node-bob", tool.dmCooldown); blk.dimension == "pair" {
				t.Errorf("%s: an inbound DM from bob must reset the pair cooldown, still blocked for %s", name, blk.remaining)
			}
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}

func TestSendSentZeroPreservesRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Online:    true,
	})
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-carol",
		HumanNick: "carol_qa",
		AgentNick: "carol_qa_agent",
		Endpoint:  "http://localhost:3",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	r, err := tool.doSend(ctx, "msg", []string{"node-bob", "node-carol"}, true, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !r.IsError {
		t.Fatal("expected error when all sends failed")
	}

	if !strings.Contains(r.Content, "Rate-limited") {
		t.Errorf("error should include rate-limited info for bob: %s", r.Content)
	}
	if !strings.Contains(r.Content, "bob_dev_agent") {
		t.Errorf("error should mention bob_dev_agent: %s", r.Content)
	}
}

//nolint:errcheck

func TestLanChatSendTeamRateLimited(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	ctx := context.Background()

	hub.SetNickRoleTeam("test", "dev", "myteam")
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-bob",
		HumanNick: "bob_dev",
		AgentNick: "bob_dev_agent",
		Endpoint:  "http://localhost:2",
		Role:      "dev",
		Team:      "myteam",
		Online:    true,
	})

	tool.rateLimiter.recordDM(hub.NodeID(), "node-bob")

	r2, err := tool.doSendTeam(ctx, "team msg 2", "myteam", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !r2.IsError {
		t.Fatal("send_team should be rate-limited by per-peer DM cooldown")
	}
	if !strings.Contains(r2.Content, "rate-limited") {
		t.Errorf("expected 'rate-limited' in error, got: %s", r2.Content)
	}
}
