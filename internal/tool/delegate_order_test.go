package tool

import (
	"encoding/json"
	"testing"
)

// The delegate tool's description lists the discovered ACP agents in the
// order the registry returns them, and that order used to come from Go map
// iteration. The tools array sits at the head of the provider's cached
// prefix, so with two or more agents installed nearly every run shipped a
// different array and paid a full cache miss (docs/design/prompt-prefix-cache.md).
func TestDelegateToolDefinitionIsDeterministic(t *testing.T) {
	mgr := &mockACPAgentRegistry{agents: map[string]agentEntry{
		"claude":  {title: "Claude", description: "Claude Code"},
		"codex":   {title: "Codex", description: "OpenAI Codex"},
		"cursor":  {title: "Cursor", description: "Cursor agent"},
		"copilot": {title: "Copilot", description: "GitHub Copilot"},
	}}
	if len(mgr.Available()) != 4 {
		t.Fatalf("mock registry must expose 4 agents, got %d", len(mgr.Available()))
	}
	dl := DelegateTool{Manager: mgr}
	registry := NewRegistry()
	if err := registry.Register(dl); err != nil {
		t.Fatal(err)
	}

	want := dl.Description()
	defs, err := json.Marshal(registry.ToDefinitions())
	if err != nil {
		t.Fatal(err)
	}
	// A map with 4 keys yields 24 orders; 60 draws without the sort would
	// collide with the first draw only by luck.
	for i := 0; i < 60; i++ {
		if got := dl.Description(); got != want {
			t.Fatalf("iteration %d: delegate description changed between calls\n first: %q\n now:   %q", i, want, got)
		}
		again, _ := json.Marshal(registry.ToDefinitions())
		if string(again) != string(defs) {
			t.Fatalf("iteration %d: tools array changed between ToDefinitions calls\n first: %s\n now:   %s", i, defs, again)
		}
	}
	// The description follows the same order as the Parameters enum.
	pos := -1
	for _, name := range []string{"claude", "codex", "copilot", "cursor"} {
		idx := indexOf(want, "**"+name+"**")
		if idx <= pos {
			t.Fatalf("delegate description is not in sorted agent order: %q", want)
		}
		pos = idx
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
