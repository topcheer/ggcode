package main

import (
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// FR-001: every local TUI2 child factory snapshots the parent permission
// policy. The child must not get the parent's approval handler; that handler
// belongs to the parent's interactive turn and a child Ask has to fail closed.
func TestOpenTUIChildFactoriesInheritParentPolicy(t *testing.T) {
	parent := agent.NewAgent(nil, nil, "parent", 0)
	parent.SetWorkingDir(t.TempDir())
	parentPolicy := permission.NewConfigPolicyWithMode(map[string]permission.Decision{
		"write_file": permission.Ask,
	}, []string{parent.WorkingDir()}, permission.SupervisedMode)
	parent.SetPermissionPolicy(parentPolicy)

	registry := toolpkg.NewRegistry()
	subFactory := openTUISubagentFactory(parent, registry)
	swarmFactory := openTUISwarmAgentFactory(parent, registry)

	tests := []struct {
		name    string
		factory func() *agent.Agent
	}{
		{
			name: "subagent factory",
			factory: func() *agent.Agent {
				return subFactory(nil, nil, "child", 3).(*agent.Agent)
			},
		},
		{
			name: "swarm factory",
			factory: func() *agent.Agent {
				return swarmFactory(nil, nil, "child", 3).(*agent.Agent)
			},
		},
	}
	for _, tt := range tests {
		child := tt.factory()
		if child == nil {
			t.Fatalf("%s: nil child", tt.name)
		}
		if got := child.PermissionPolicy(); got != parentPolicy {
			t.Fatalf("%s: child policy = %#v, want the parent snapshot %#v", tt.name, got, parentPolicy)
		}
		if child.ApprovalHandler() != nil {
			t.Fatalf("%s: child must not inherit an approval handler", tt.name)
		}
		if got, want := child.WorkingDir(), parent.WorkingDir(); got != want {
			t.Fatalf("%s: child working dir = %q, want %q", tt.name, got, want)
		}
	}
}

// A parent without a policy leaves the child ungated in the current wiring;
// this pins the documented TUI2 invariant that the parent always installs one
// before any spawn happens (a nil parent must not panic the factory).
func TestOpenTUIChildFactoryNilParentDoesNotPanic(t *testing.T) {
	factory := openTUISubagentFactory(nil, toolpkg.NewRegistry())
	child := factory(nil, nil, "child", 1).(*agent.Agent)
	if child.PermissionPolicy() != nil {
		t.Fatal("nil parent must not invent a policy")
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("nil parent child must not have an approval handler")
	}
}

// FR-001/T009: skill forks and trial forks are registered before the TUI2
// runtime exists, with a factory that has no parent. rebindOpenTUIChildFactories
// must retarget them at the policy-inheriting factory without losing their
// other wiring.
func TestRebindOpenTUIChildFactoriesRetargetsSkillAndTrialFork(t *testing.T) {
	parent := agent.NewAgent(nil, nil, "parent", 0)
	parentPolicy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	parent.SetPermissionPolicy(parentPolicy)

	registry := toolpkg.NewRegistry()
	oldFactory := func(provider.Provider, interface{}, string, int) subagent.AgentRunner { return nil }
	if err := registry.Register(toolpkg.SkillTool{AgentFactory: oldFactory, Tools: registry, WorkingDir: "old"}); err != nil {
		t.Fatalf("register skill: %v", err)
	}
	if err := registry.Register(&toolpkg.TrialForkTool{AgentFactory: oldFactory, Tools: registry, WorkingDir: "old"}); err != nil {
		t.Fatalf("register trial_fork: %v", err)
	}

	rebindOpenTUIChildFactories(registry, openTUISubagentFactory(parent, registry), "/new/workdir")

	skillTool, ok := registry.Get("skill")
	if !ok {
		t.Fatal("skill disappeared after rebind")
	}
	skill := skillTool.(toolpkg.SkillTool)
	if skill.WorkingDir != "/new/workdir" {
		t.Fatalf("skill working dir = %q, want /new/workdir", skill.WorkingDir)
	}
	skillChild := skill.AgentFactory(nil, registry, "child", 1).(*agent.Agent)
	if got := skillChild.PermissionPolicy(); got != parentPolicy {
		t.Fatal("rebound skill fork factory did not inherit the parent policy")
	}

	trialTool, ok := registry.Get("trial_fork")
	if !ok {
		t.Fatal("trial_fork disappeared after rebind")
	}
	trial := trialTool.(*toolpkg.TrialForkTool)
	if trial.WorkingDir != "/new/workdir" {
		t.Fatalf("trial_fork working dir = %q, want /new/workdir", trial.WorkingDir)
	}
	trialChild := trial.AgentFactory(nil, registry, "child", 1).(*agent.Agent)
	if got := trialChild.PermissionPolicy(); got != parentPolicy {
		t.Fatal("rebound trial fork factory did not inherit the parent policy")
	}
}

// FR-011: AutoRestoreSessionTeams must run after every swarm setter, or a
// restored teammate is constructed without policy/refusal/usage/prompt
// (#5464 regression).
func TestOpenTUIRestoreRunsAfterSwarmSetters(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	restore := strings.Index(string(src), "AutoRestoreSessionTeams()")
	if restore < 0 {
		t.Fatal("AutoRestoreSessionTeams call not found")
	}
	for _, setter := range []string{
		"SetPermissionPolicyGetter(",
		"SetRefusalRuleGetter(",
		"SetUsageHandler(",
		"SetSystemPromptBuilder(",
	} {
		idx := strings.Index(string(src), setter)
		if idx < 0 {
			t.Fatalf("swarm setter %s not found", setter)
		}
		if idx > restore {
			t.Fatalf("swarm setter %s is registered after AutoRestoreSessionTeams", setter)
		}
	}
}
