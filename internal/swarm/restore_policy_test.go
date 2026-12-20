package swarm

import (
	"context"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

type restoreRecordingRunner struct {
	mu       sync.Mutex
	policy   permission.PermissionPolicy
	prompt   string
	usage    func(provider.TokenUsage)
	refusals []session.RefusalRule
	files    []string
}

func (r *restoreRecordingRunner) RunStream(context.Context, string, func(provider.StreamEvent), ...string) error {
	return nil
}

func (r *restoreRecordingRunner) SetPermissionPolicy(p permission.PermissionPolicy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.policy = p
}

func (r *restoreRecordingRunner) SetUsageHandler(fn func(provider.TokenUsage)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usage = fn
}

func (r *restoreRecordingRunner) InheritRefusalRuleList(rules []session.RefusalRule, files []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refusals = rules
	r.files = files
}

type restoreNoopRunner struct{}

func (restoreNoopRunner) RunStream(context.Context, string, func(provider.StreamEvent), ...string) error {
	return nil
}

// FR-011/FR-012: a restored teammate is built through constructTeammateAgent
// at restore time, so the policy/refusal/usage/prompt getters must already be
// installed. This pins the state the TUI2 ordering fix is meant to produce.
func TestAutoRestoreTeammateReceivesSetters(t *testing.T) {
	root := t.TempDir()
	const sid = "sess-restore-policy"

	m1 := NewManager(config.SwarmConfig{MaxTeammatesPerTeam: 4}, sid, nil,
		func(provider.Provider, interface{}, string, int) AgentRunner {
			return restoreNoopRunner{}
		}, nil)
	m1.BoardRoot = root
	m1.JournalsEnabled = true
	team := m1.CreateTeam("ops", "leader")
	if _, err := m1.SpawnTeammate(team.ID, "worker", "", nil); err != nil {
		t.Fatalf("spawn teammate: %v", err)
	}
	m1.Shutdown()

	runner := &restoreRecordingRunner{}
	m2 := NewManager(config.SwarmConfig{MaxTeammatesPerTeam: 4}, sid, nil,
		func(_ provider.Provider, _ interface{}, prompt string, _ int) AgentRunner {
			runner.mu.Lock()
			runner.prompt = prompt
			runner.mu.Unlock()
			return runner
		}, nil)
	m2.BoardRoot = root
	m2.JournalsEnabled = true
	defer m2.Shutdown()

	policy := stubPolicy{}
	m2.SetPermissionPolicyGetter(func() permission.PermissionPolicy { return policy })
	m2.SetRefusalRuleGetter(func() ([]session.RefusalRule, []string) {
		return []session.RefusalRule{{ID: 1, Rule: "do not touch prod"}}, []string{"prod.conf"}
	})
	m2.SetUsageHandler(func(provider.TokenUsage) {})
	m2.SetSystemPromptBuilder(func(name, teamName, teamID, wd string) string {
		return "CUSTOM TEAM PROMPT"
	})

	restored := m2.AutoRestoreSessionTeams()
	if len(restored) != 1 || len(restored[0].Teammates) != 1 {
		t.Fatalf("restored = %+v, want one team with one teammate", restored)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.policy == nil {
		t.Fatal("restored teammate has no permission policy")
	}
	if runner.prompt != "CUSTOM TEAM PROMPT" {
		t.Fatalf("restored teammate prompt = %q, want the configured builder output", runner.prompt)
	}
	if runner.usage == nil {
		t.Fatal("restored teammate has no usage handler")
	}
	if len(runner.refusals) != 1 || len(runner.files) != 1 {
		t.Fatalf("restored refusal rules = %v / %v, want one rule and one file", runner.refusals, runner.files)
	}
}
