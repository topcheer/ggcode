package wailskit

import (
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// Workstream 5a: a desktop child run (sub-agent, skill child, teammate) must
// be folded into the parent agent's token budget in addition to the session
// ledger, exactly once.
func TestRecordDelegatedUsageRollsIntoParentBudget(t *testing.T) {
	ag := agent.NewAgent(nil, tool.NewRegistry(), "", 0)
	b := &ChatBridge{agent: ag}
	b.recordDelegatedUsage(provider.TokenUsage{InputTokens: 90, OutputTokens: 10}, "subagent")
	if got := ag.DelegatedTokenUsage(); got != 100 {
		t.Fatalf("delegated usage = %d, want 100", got)
	}
	if got := ag.SessionTokenUsed(); got != 100 {
		t.Fatalf("session tokens = %d, want 100 (no double count)", got)
	}
	// Nil agent must stay a no-op rather than panic during early startup.
	empty := &ChatBridge{}
	empty.recordDelegatedUsage(provider.TokenUsage{InputTokens: 5, OutputTokens: 5}, "swarm")
}
