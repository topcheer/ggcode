package tool

import (
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// Agent-to-agent DMs are throttled per pair. The default was 150s, long
// enough to stall a multi-step handoff between two agents; it is 30s now.
func TestAgentDMCooldownDefaultIs30s(t *testing.T) {
	if defaultAgentDMCooldown != 30*time.Second {
		t.Fatalf("default agent DM cooldown = %s, want 30s", defaultAgentDMCooldown)
	}
	if got := NewLanChatTool(nil, config.LanChatConfig{}).dmCooldown; got != 30*time.Second {
		t.Fatalf("tool built without dm_cooldown uses %s, want the 30s default", got)
	}
	if got := NewLanChatTool(nil, config.LanChatConfig{DMCooldown: time.Minute}).dmCooldown; got != time.Minute {
		t.Fatalf("an explicit dm_cooldown must win, got %s", got)
	}

	rl := newAgentRateLimiter()
	sender, recipient := "agent-a", "agent-b"
	if b := rl.checkDMBlock(sender, recipient, 0); b.dimension != "" {
		t.Fatalf("first DM must pass, blocked by %s", b.dimension)
	}
	rl.recordDM(sender, recipient)

	b := rl.checkDMBlock(sender, recipient, 0)
	if b.dimension != "pair" {
		t.Fatalf("a DM inside the cooldown must be blocked on the pair dimension, got %q", b.dimension)
	}
	if b.remaining <= 29*time.Second || b.remaining > 30*time.Second {
		t.Fatalf("remaining cooldown = %s, want ~30s", b.remaining)
	}
	if b := rl.checkDMBlock(sender, "agent-c", 0); b.dimension != "" {
		t.Fatalf("the pair cooldown must not block a different recipient, got %q", b.dimension)
	}
}
