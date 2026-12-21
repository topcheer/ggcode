package agent

import (
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

// cacheKeyProbe records the sticky-routing key the agent binds to a provider.
type cacheKeyProbe struct {
	*mockProvider
	key string
}

func (p *cacheKeyProbe) SetPromptCacheKey(k string) { p.key = k }
func (p *cacheKeyProbe) PromptCacheKey() string     { return p.key }

// SetSessionID binds prompt_cache_key to the provider that is current at the
// time. A model switch or a session provider swap replaces that provider, and
// the key used to be lost with it; the new provider must inherit it.
func TestSetProviderKeepsSessionPromptCacheKey(t *testing.T) {
	first := &cacheKeyProbe{mockProvider: &mockProvider{}}
	ag := NewAgent(first, tool.NewRegistry(), "You are a coding assistant.", 1)
	ag.SetSessionID("sess-1")
	if first.key != "ggcode-sess-1" {
		t.Fatalf("first provider key = %q, want ggcode-sess-1", first.key)
	}

	second := &cacheKeyProbe{mockProvider: &mockProvider{}}
	ag.SetProvider(second)
	if second.key != "ggcode-sess-1" {
		t.Fatalf("provider swapped in after SetSessionID has key %q, want ggcode-sess-1 (sticky routing lost)", second.key)
	}
}
