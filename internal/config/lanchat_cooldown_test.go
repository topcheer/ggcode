package config

import (
	"testing"
	"time"
)

func TestLanChatEffectiveDMCooldown(t *testing.T) {
	if DefaultLanChatDMCooldown != 30*time.Second {
		t.Fatalf("default lanchat agent-DM cooldown = %s, want 30s", DefaultLanChatDMCooldown)
	}
	if got := (LanChatConfig{}).EffectiveDMCooldown(); got != 30*time.Second {
		t.Fatalf("unset dm_cooldown: got %s, want the 30s default", got)
	}
	if got := (LanChatConfig{DMCooldown: -time.Second}).EffectiveDMCooldown(); got != 30*time.Second {
		t.Fatalf("negative dm_cooldown: got %s, want the 30s default", got)
	}
	if got := (LanChatConfig{DMCooldown: 3 * time.Minute}).EffectiveDMCooldown(); got != 3*time.Minute {
		t.Fatalf("an explicit dm_cooldown must win: got %s", got)
	}
}
