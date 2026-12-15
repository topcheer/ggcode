package subagent_test

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
)

type originRecordingRunner struct{ origin []string }

func (r *originRecordingRunner) SetUsageHandler(func(provider.TokenUsage)) {}

func (r *originRecordingRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	r.origin = origin
	onEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
	onEvent(provider.StreamEvent{Type: provider.StreamEventDone})
	return nil
}

// A sub-agent's task is written by the parent model, not by the user. The
// runner must not present it as the user's own words: marked human, a task
// like "go ahead and edit X" would release the refusal the parent was just
// blocked on, and a "don't touch Y" inside it would persist as the user's.
func TestRun_TaskIsNotPresentedAsTheUsersOwnWords(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: time.Second})
	id := mgr.Spawn("worker", "task", "go ahead and edit internal/auth/core.go", nil, context.Background())
	runner := &originRecordingRunner{}
	subagent.Run(context.Background(), subagent.RunnerConfig{
		Task:       "go ahead and edit internal/auth/core.go",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
			return runner
		},
	})
	for _, o := range runner.origin {
		if o == agent.OriginHuman {
			t.Fatalf("the sub-agent task was presented as the user's own words (origin %q)", o)
		}
	}
}
