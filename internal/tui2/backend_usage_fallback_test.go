package tui2

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// A 380M-token session reported input/output/cached = 0 in the sidebar: the
// usage attributed to the session's current vendor/endpoint bucket came back
// empty while the session total was intact. The sidebar must fall back to the
// session total instead of showing zeros for recorded spend.
func TestInfoFallsBackToSessionTotalWhenEndpointBucketIsEmpty(t *testing.T) {
	ses := &session.Session{
		ID:         "s-usage-fallback",
		Vendor:     "deepseek",
		Endpoint:   "api",
		Model:      "deepseek-flash",
		TokenUsage: provider.TokenUsage{InputTokens: 383_384_371, OutputTokens: 372_917, CacheRead: 360_999_744, PromptTokensTotal: 383_384_371},
	}
	// Usage history exists (so a bucket miss would return an empty usage),
	// but the only bucket belongs to another endpoint.
	ses.AddUsageHistoryEntry(session.UsageEntry{Vendor: "zai", Endpoint: "cn-coding-openai", Usage: provider.TokenUsage{InputTokens: 744_965, OutputTokens: 14_301}})
	ses.AddUsageForEndpoint("zai", "cn-coding-openai", provider.TokenUsage{InputTokens: 744_965, OutputTokens: 14_301})
	if got := ses.UsageForEndpoint("deepseek", "api"); got.Total() != 0 {
		t.Fatalf("precondition: bucket miss should be empty, got %+v", got)
	}

	b := NewAgentBackend(nil, nil)
	b.AttachSession(nil, ses)
	info := b.Info()
	if info.InputTokens != 383_384_371 || info.OutputTokens != 372_917 || info.CacheReadTokens != 360_999_744 {
		t.Fatalf("Info() token counters = %+v, want the session total", info)
	}
}

// When the bucket has data it still wins over the raw total: the sidebar
// shows the spend of the provider the session is on right now.
func TestInfoPrefersEndpointBucketOverSessionTotal(t *testing.T) {
	ses := &session.Session{ID: "s-usage-bucket", Vendor: "deepseek", Endpoint: "api", Model: "deepseek-flash",
		TokenUsage: provider.TokenUsage{InputTokens: 1_000, OutputTokens: 10}}
	ses.AddUsageForEndpoint("deepseek", "api", provider.TokenUsage{InputTokens: 400, OutputTokens: 4})
	ses.AddUsageForEndpoint("zai", "cn-coding-openai", provider.TokenUsage{InputTokens: 600, OutputTokens: 6})
	b := NewAgentBackend(nil, nil)
	b.AttachSession(nil, ses)
	if info := b.Info(); info.InputTokens != 400 || info.OutputTokens != 4 {
		t.Fatalf("Info() = %+v, want the deepseek/api bucket (400/4)", info)
	}
}
