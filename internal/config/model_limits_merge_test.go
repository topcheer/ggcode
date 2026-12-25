package config

import "testing"

// MergeModelLimitRows is the one contract for per-model limit rows - the
// loader (#6304) and the web UI handler (#6310) both call it.
func TestMergeModelLimitRows(t *testing.T) {
	builtin := map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 170000, MaxTokens: 32000}}
	existing := map[string]ModelLimitConfig{
		"GLM-5.3":    {ContextWindow: 170000, MaxTokens: 32000},
		"user-model": {ContextWindow: 222222},
	}
	cases := []struct {
		name     string
		incoming map[string]ModelLimitConfig
		want     map[string]ModelLimitConfig
	}{
		{"empty is a no-op", map[string]ModelLimitConfig{}, existing},
		{"nil incoming is a no-op", nil, existing},
		{"a new row is added, the rest kept",
			map[string]ModelLimitConfig{"some-model": {ContextWindow: 999999, MaxTokens: 4096}},
			map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 170000, MaxTokens: 32000}, "user-model": {ContextWindow: 222222}, "some-model": {ContextWindow: 999999, MaxTokens: 4096}}},
		{"a row for the built-in model replaces that row",
			map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 111111}},
			map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 111111}, "user-model": {ContextWindow: 222222}}},
		{"a zero row clears a user row",
			map[string]ModelLimitConfig{"user-model": {}},
			map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 170000, MaxTokens: 32000}}},
		{"a zero row on the built-in model restores the built-in row",
			map[string]ModelLimitConfig{"GLM-5.3": {}},
			map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 170000, MaxTokens: 32000}, "user-model": {ContextWindow: 222222}}},
		{"a row with only retries is a row, not a clear",
			map[string]ModelLimitConfig{"user-model": {MaxRetries: 3}},
			map[string]ModelLimitConfig{"GLM-5.3": {ContextWindow: 170000, MaxTokens: 32000}, "user-model": {MaxRetries: 3}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := map[string]ModelLimitConfig{}
			for m, l := range existing {
				before[m] = l
			}
			got := MergeModelLimitRows(existing, tc.incoming, builtin)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for m, l := range tc.want {
				if got[m] != l {
					t.Errorf("row %s: got %+v, want %+v (all: %v)", m, got[m], l, got)
				}
			}
			for m, l := range before {
				if existing[m] != l {
					t.Fatalf("existing was mutated: %v", existing)
				}
			}
		})
	}
	if got := MergeModelLimitRows(nil, map[string]ModelLimitConfig{"x": {ContextWindow: 5}}, nil); len(got) != 1 || got["x"].ContextWindow != 5 {
		t.Errorf("nil existing: got %v", got)
	}
}
