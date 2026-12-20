package tool

import (
	"context"
	"errors"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
)

// failingForkRunner makes the forked run fail fast so the error return path is
// exercised without a real provider.
type failingForkRunner struct{ err error }

func (r failingForkRunner) RunStream(context.Context, string, func(provider.StreamEvent), ...string) error {
	return r.err
}

func managerWasShutDown(mgr *subagent.Manager) bool {
	if mgr == nil {
		return false
	}
	select {
	case <-mgr.RootContext().Done():
		return true
	default:
		return false
	}
}

// US4-1: the private manager of a fork-mode skill is shut down on both the
// success and failure return paths (watchdog/ticker goroutines stop).
func TestForkSkillShutsDownPrivateManager(t *testing.T) {
	cases := []struct {
		name   string
		runner subagent.AgentRunner
	}{
		{"success", fakeRunner{output: "forked result"}},
		{"failure", failingForkRunner{err: errors.New("forked run failed")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured *subagent.Manager
			orig := newForkSkillSubagentManager
			newForkSkillSubagentManager = func(cfg config.SubAgentConfig) *subagent.Manager {
				captured = subagent.NewManager(cfg)
				return captured
			}
			t.Cleanup(func() { newForkSkillSubagentManager = orig })

			calls := 0
			tl := forkSkillToolForChildTest(t, &calls)
			tl.AgentFactory = func(provider.Provider, interface{}, string, int) subagent.AgentRunner {
				calls++
				return tc.runner
			}

			res, err := tl.Execute(context.Background(), []byte(`{"skill":"deploy","description":"run"}`))
			if err != nil {
				t.Fatalf("Execute error: %v", err)
			}
			if tc.name == "success" && res.IsError {
				t.Fatalf("expected success, got %+v", res)
			}
			if tc.name == "failure" && !res.IsError {
				t.Fatalf("expected an error result, got %+v", res)
			}
			if calls != 1 {
				t.Fatalf("AgentFactory calls = %d, want 1", calls)
			}
			if !managerWasShutDown(captured) {
				t.Fatal("fork skill private manager was not shut down")
			}
		})
	}
}

// US4-2: the trial-fork manager is shut down on partial success and on the
// all-failed path.
func TestTrialForkShutsDownPrivateManager(t *testing.T) {
	cases := []struct {
		name       string
		strategies []string
		wantError  bool
	}{
		{"partial-success", []string{"direct-approach", "fail-now"}, false},
		{"all-failed", []string{"fail-now-1", "fail-now-2"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := initTrialRepo(t)
			tl := newTrialTool(root, nil)

			var captured *subagent.Manager
			orig := newTrialForkSubagentManager
			newTrialForkSubagentManager = func(cfg config.SubAgentConfig) *subagent.Manager {
				captured = subagent.NewManager(cfg)
				return captured
			}
			t.Cleanup(func() { newTrialForkSubagentManager = orig })

			res, err := tl.Execute(context.Background(), trialInput(t, TrialForkInput{
				Goal:           "add a marker",
				Strategies:     tc.strategies,
				TimeoutSeconds: 120,
			}))
			if err != nil {
				t.Fatalf("Execute error: %v", err)
			}
			if res.IsError != tc.wantError {
				t.Fatalf("IsError = %v, want %v (content: %s)", res.IsError, tc.wantError, res.Content)
			}
			if !managerWasShutDown(captured) {
				t.Fatal("trial-fork private manager was not shut down")
			}
		})
	}
}
