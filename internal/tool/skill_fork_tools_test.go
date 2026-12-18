package tool

import (
	"context"
	"encoding/json"
	"testing"
)

// Regression: a skill running with context=fork built its sub-agent's tool
// set from allowed-tools only (or, without allowed-tools, removed just three
// names), so subAgentBlockedTools such as ask_user, compact_context or
// team_create stayed reachable. The blocklist now always applies.
func TestForkedSkillToolSetRemovesSubAgentBlockedTools(t *testing.T) {
	reg := NewRegistry()
	_ = RegisterBuiltinTools(reg, nil, t.TempDir(), nil, nil)
	names := reg.ToolNames()
	if !sliceContains(names, "ask_user") {
		t.Fatal("precondition: ask_user should be registered in the parent set")
	}

	st := SkillTool{Tools: reg}

	for _, tc := range []struct {
		name    string
		allowed []string
	}{
		{"no allowed-tools", nil},
		{"allowed-tools lists blocked tools explicitly", []string{"read_file", "grep", "ask_user", "spawn_agent", "team_create", "compact_context"}},
		{"allowed-tools without blocked tools", []string{"read_file", "grep"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := st.forkedSkillToolSet(tc.allowed)
			present := map[string]bool{}
			for _, n := range got.ToolNames() {
				present[n] = true
			}
			for _, blocked := range subAgentBlockedTools {
				if present[blocked] {
					t.Errorf("blocked tool %q is visible to the forked skill sub-agent", blocked)
				}
			}
			if len(tc.allowed) > 0 {
				for n := range present {
					if !sliceContains(tc.allowed, n) {
						t.Errorf("tool %q outside the skill's allowed-tools is visible", n)
					}
				}
				if !present["read_file"] || !present["grep"] {
					t.Errorf("allowed tools missing: %v", present)
				}
			} else if !present["read_file"] {
				t.Errorf("read_file should remain available without allowed-tools: %v", present)
			}
			// the parent registry is untouched
			if _, ok := reg.Get("ask_user"); !ok {
				t.Error("parent registry lost ask_user")
			}
		})
	}
}

// Intersection semantics on a minimal registry: the fork gets parent ∩
// allowed, and a blocked name is dropped even when the skill lists it.
func TestForkedSkillToolSetIntersectsAllowedAndDropsBlocked(t *testing.T) {
	var sink string
	reg := NewRegistry()
	for _, name := range []string{"grep", "read_file", "ask_user"} {
		reg.Register(namedFakeRO{name: name, last: &sink})
	}
	st := SkillTool{Tools: reg}

	got := st.forkedSkillToolSet([]string{"grep", "ask_user", "not_registered"})
	present := map[string]bool{}
	for _, n := range got.ToolNames() {
		present[n] = true
	}
	if !present["grep"] || present["read_file"] || present["ask_user"] || present["not_registered"] {
		t.Errorf("fork tool set = %v, want only grep", got.ToolNames())
	}
}

// namedFakeRO is a read-only stand-in registered under an arbitrary name.
type namedFakeRO struct {
	name string
	last *string
}

func (f namedFakeRO) Name() string                { return f.name }
func (f namedFakeRO) Description() string         { return "" }
func (f namedFakeRO) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f namedFakeRO) Execute(ctx context.Context, in json.RawMessage) (Result, error) {
	*f.last = string(in)
	return Result{Content: ""}, nil
}
