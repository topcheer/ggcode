package subagent_test

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
)

type ruleRecordingRunner struct {
	rules []session.RefusalRule
	files []string
	runs  int
}

func (r *ruleRecordingRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	r.runs++
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	return nil
}

func (r *ruleRecordingRunner) InheritRefusalRuleList(rules []session.RefusalRule, protectedFiles []string) {
	r.rules, r.files = rules, protectedFiles
}

func runWithRunner(t *testing.T, runner *ruleRecordingRunner, source func() ([]session.RefusalRule, []string)) {
	t.Helper()
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: time.Second})
	id := mgr.Spawn("worker", "task", "edit internal/auth/core.go", nil, context.Background())
	subagent.Run(context.Background(), subagent.RunnerConfig{
		Task:         "edit internal/auth/core.go",
		Manager:      mgr,
		SubAgentID:   id,
		RefusalRules: source,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
			return runner
		},
	})
}

// The agent that runs a delegated task holds a read-only copy of the
// refusal rules of the session that delegated it, before its first turn.
func TestRun_HandsTheDelegatingSessionsRefusalRulesToTheAgent(t *testing.T) {
	rules := []session.RefusalRule{{ID: 1, Rule: "don't touch internal/auth", Targets: []session.RefusalTarget{
		{Kind: session.RefusalTargetPath, Value: "internal/auth"},
	}}}
	runner := &ruleRecordingRunner{}
	runWithRunner(t, runner, func() ([]session.RefusalRule, []string) { return rules, []string{"/tmp/sess.jsonl"} })
	if runner.runs != 1 || len(runner.rules) != 1 || runner.rules[0].Rule != "don't touch internal/auth" {
		t.Fatalf("the agent must hold the delegating session's rules before it runs: %+v", runner)
	}
	if len(runner.files) != 1 {
		t.Fatalf("the session file must be protected for the agent too: %+v", runner.files)
	}
}

func TestRun_DelegationWithoutRulesHandsNoneDown(t *testing.T) {
	runner := &ruleRecordingRunner{}
	runWithRunner(t, runner, nil)
	if runner.runs != 1 || len(runner.rules) != 0 || len(runner.files) != 0 {
		t.Fatalf("no rules must be handed down when the session has none: %+v", runner)
	}
}
