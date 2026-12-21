package provider

import "testing"

// cacheKeyProbe records the sticky-routing key forwarded to a chain member.
type cacheKeyProbe struct {
	*mockProvider
	key string
}

func (p *cacheKeyProbe) SetPromptCacheKey(k string) { p.key = k }
func (p *cacheKeyProbe) PromptCacheKey() string     { return p.key }

// The agent binds prompt_cache_key once per session. Behind a fallback chain
// the wrapper used to swallow the setter, so no member ever carried the key.
func TestFallbackProviderForwardsPromptCacheKey(t *testing.T) {
	a := &cacheKeyProbe{mockProvider: &mockProvider{name: "a"}}
	b := &cacheKeyProbe{mockProvider: &mockProvider{name: "b"}}
	f := NewCascadeProvider([]Provider{a, b}, "test chain")

	pcs, ok := Provider(f).(PromptCacheKeySetter)
	if !ok {
		t.Fatal("FallbackProvider must implement PromptCacheKeySetter")
	}
	pcs.SetPromptCacheKey("ggcode-sess")
	for name, p := range map[string]*cacheKeyProbe{"a": a, "b": b} {
		if p.key != "ggcode-sess" {
			t.Fatalf("chain member %s key = %q, want ggcode-sess (not forwarded)", name, p.key)
		}
	}
	if got := pcs.PromptCacheKey(); got != "ggcode-sess" {
		t.Fatalf("PromptCacheKey() = %q, want ggcode-sess (active member)", got)
	}
}
