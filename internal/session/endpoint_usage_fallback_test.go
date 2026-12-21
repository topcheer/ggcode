package session

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// A session without vendor/endpoint metadata never keys an endpoint bucket
// (AddUsageForEndpoint is a no-op for the empty key), so its only aggregate is
// TokenUsage. Recorded history used to turn UsageForEndpoint("", "") into 0,
// which the TUI sidebar then rendered as input/output/cached = 0.
func TestUsageForEndpointEmptyKeyKeepsSessionTotalWithHistory(t *testing.T) {
	ses := &Session{ID: "s-empty-key", Model: "glm-5.4"}
	ses.TokenUsage = provider.TokenUsage{InputTokens: 1_200, OutputTokens: 30, CacheRead: 1_000}
	ses.AddUsageForEndpoint(ses.Vendor, ses.Endpoint, provider.TokenUsage{InputTokens: 200, OutputTokens: 5})
	ses.AddUsageHistoryEntry(UsageEntry{Model: ses.Model, Usage: provider.TokenUsage{InputTokens: 200, OutputTokens: 5}})
	ses.RebuildEndpointStats()

	if got := ses.UsageForEndpoint("", ""); got != ses.TokenUsage {
		t.Fatalf("UsageForEndpoint(\"\", \"\") = %+v, want the session total %+v", got, ses.TokenUsage)
	}
	// Once another endpoint owns a bucket the empty key is no longer the
	// session's own bucket and must not borrow the all-endpoint total.
	ses.AddUsageForEndpoint("zai", "cn-coding-openai", provider.TokenUsage{InputTokens: 10})
	if got := ses.UsageForEndpoint("", ""); got != (provider.TokenUsage{}) {
		t.Fatalf("UsageForEndpoint(\"\", \"\") with buckets = %+v, want empty", got)
	}
}
