package tool

import (
	"context"
	"encoding/json"
	"testing"
)

type markedBlockedTool struct{ name string }

func (m markedBlockedTool) Name() string                { return m.name }
func (m markedBlockedTool) Description() string         { return "acts on the orchestrating session" }
func (m markedBlockedTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (m markedBlockedTool) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{}, nil
}
func (m markedBlockedTool) SubAgentBlocked() bool { return true }

type unmarkedSiblingTool struct{}

func (unmarkedSiblingTool) Name() string                { return "plain_sibling" }
func (unmarkedSiblingTool) Description() string         { return "harmless" }
func (unmarkedSiblingTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (unmarkedSiblingTool) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{}, nil
}

// The static list cannot know a tool that did not exist when it was written.
// A tool that marks itself SubAgentBlockedTool is removed from every
// sub-agent clone from the day it is registered - the same blockSubAgentTools
// call spawn_agent, use_named_agent and fork-mode skills run on their clones.
func TestSubAgentBlockedTools_MarkedToolBlockedWithoutListEntry(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(markedBlockedTool{name: "new_dangerous"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(unmarkedSiblingTool{}); err != nil {
		t.Fatal(err)
	}
	if sliceContains(subAgentBlockedTools, "new_dangerous") {
		t.Fatal("test premise: new_dangerous must not be in the static list")
	}

	cloned := reg.Clone()
	blockSubAgentTools(cloned)
	if _, exists := cloned.tools["new_dangerous"]; exists {
		t.Error("a tool marked SubAgentBlockedTool must be removed from the sub-agent clone without a list entry")
	}
	if _, exists := cloned.tools["plain_sibling"]; !exists {
		t.Error("an unmarked tool must survive the blocklist")
	}
	if _, exists := cloned.tools["ask_user"]; exists {
		t.Error("the static list must still be applied")
	}
	if _, exists := reg.tools["new_dangerous"]; !exists {
		t.Error("the parent registry must keep the tool: sub-agents only lose it in their clone")
	}
	if got := subAgentBlockedNames(reg); !sliceContains(got, "new_dangerous") || !sliceContains(got, "spawn_agent") {
		t.Errorf("subAgentBlockedNames must merge static list and markers, got %v", got)
	}
}

// The production path: blockSubAgentTools on a clone of the full built-in
// registry must drop every static-list name the clone carries and keep the
// plain file tools. (The marker path is covered above; the skill-fork entry
// point in skill_fork_tools_test.go.)
func TestSubAgentBlockedTools_RemovedFromClone(t *testing.T) {
	reg := NewRegistry()
	_ = RegisterBuiltinTools(reg, nil, "/tmp/test", nil, nil)

	cloned := reg.Clone()
	// Precondition so the absence checks below cannot pass vacuously.
	if _, exists := cloned.tools["ask_user"]; !exists {
		t.Fatal("test premise: ask_user must be registered before the blocklist runs")
	}

	blockSubAgentTools(cloned)

	for _, blocked := range subAgentBlockedTools {
		if _, exists := cloned.tools[blocked]; exists {
			t.Errorf("blocked tool %q should not be in cloned registry", blocked)
		}
	}

	if _, exists := cloned.tools["read_file"]; !exists {
		t.Error("read_file should still be present after blocklist removal")
	}
	if _, exists := cloned.tools["write_file"]; !exists {
		t.Error("write_file should still be present after blocklist removal")
	}
	if _, ok := reg.Get("ask_user"); !ok {
		t.Error("the parent registry must keep ask_user: blocking only touches the clone")
	}
}

func TestSkillToolClonePreservesSystemPromptBuilder(t *testing.T) {
	builder := func(task, agentType string) string { return "test-prompt" }
	st := SkillTool{
		SystemPromptBuilder: builder,
	}
	cloned := st.Clone()
	clonedSkill, ok := cloned.(SkillTool)
	if !ok {
		t.Fatalf("Clone() should return SkillTool, got %T", cloned)
	}
	if clonedSkill.SystemPromptBuilder == nil {
		t.Fatal("Clone() should preserve SystemPromptBuilder field")
	}

	result := clonedSkill.SystemPromptBuilder("task", "Explore")
	if result != "test-prompt" {
		t.Errorf("cloned SystemPromptBuilder returned %q, expected %q", result, "test-prompt")
	}
}

func TestSubAgentBlockedTools(t *testing.T) {
	expected := map[string]bool{
		"ask_user":    true,
		"spawn_agent": true,

		"best_of_n": true,

		"compact_context":   true,
		"set_goal":          true,
		"remember_refusal":  true,
		"forget_refusal":    true,
		"wait_agent":        true,
		"list_agents":       true,
		"cancel_agent":      true,
		"teammate_spawn":    true,
		"teammate_shutdown": true,
		"team_create":       true,
		"team_delete":       true,

		"swarm_task_create":   true,
		"swarm_task_claim":    true,
		"swarm_task_complete": true,
		"swarm_task_list":     true,
		"teammate_results":    true,
		"teammate_list":       true,
		"leader_inbox":        true,
		"send_message":        true,
		"lanchat":             true,

		"workflow_run":  true,
		"a2a_remote":    true,
		"a2a_send_task": true,
	}
	for _, name := range subAgentBlockedTools {
		if !expected[name] {
			t.Errorf("unexpected entry in subAgentBlockedTools: %q", name)
		}
	}
	if len(subAgentBlockedTools) != len(expected) {
		t.Errorf("subAgentBlockedTools has %d entries, expected %d", len(subAgentBlockedTools), len(expected))
	}
}

func TestSubAgentBlockedTools_SurvivesAllowedFilter(t *testing.T) {
	reg := NewRegistry()
	_ = RegisterBuiltinTools(reg, nil, "/tmp/test", nil, nil)

	cloned := reg.Clone()
	for _, name := range subAgentBlockedTools {
		cloned.Unregister(name)
	}

	allowed := []string{"ask_user", "spawn_agent", "read_file"}
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = true
	}
	all := cloned.ToolNames()
	for _, name := range all {
		if !allowedSet[name] {
			cloned.Unregister(name)
		}
	}

	for _, blocked := range subAgentBlockedTools {
		if _, exists := cloned.tools[blocked]; exists {
			t.Errorf("blocked tool %q survived allowlist filter — blocklist not applied first", blocked)
		}
	}

	if _, exists := cloned.tools["read_file"]; !exists {
		t.Error("read_file should survive both blocklist and allowlist filter")
	}
}
