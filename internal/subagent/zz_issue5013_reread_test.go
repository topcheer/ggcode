package subagent

// #5013 Ask-2: same-file reread circuit breaker tests. The breaker must trip
// after >3 identical-path reads with no intervening edit, reset on edit, and
// surface a descriptive termination error (not a bare "cancelled").

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

func readArgs(t *testing.T, path string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// issue5013LoopRunner re-reads the same file forever until the context dies;
// it models the sa-2/sa-3 runaway shape.
type issue5013LoopRunner struct{}

func (r *issue5013LoopRunner) RunStream(ctx context.Context, prompt string, onEvent func(provider.StreamEvent), origin ...string) error {
	args := `{"path":"big.go"}`
	for i := 0; i < 50; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		onEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t", Name: "read_file", Arguments: json.RawMessage(args)}})
		time.Sleep(2 * time.Millisecond)
	}
	return nil
}

func TestIssue5013RereadBreaker_TerminatesLoopingRunner(t *testing.T) {
	mgr := NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 10 * time.Second})
	id := mgr.Spawn("looper", "task", "task", nil, context.Background())

	Run(context.Background(), RunnerConfig{
		Task:       "task",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) AgentRunner {
			return &issue5013LoopRunner{}
		},
	})

	sa, ok := mgr.Get(id)
	if !ok {
		t.Fatal("sub-agent record missing after Run")
	}
	if sa.Error == nil || !strings.Contains(sa.Error.Error(), "reread breaker") {
		t.Fatalf("run error = %v, want reread-breaker termination", sa.Error)
	}
	if !strings.Contains(sa.Error.Error(), "big.go") {
		t.Fatalf("termination error must name the looped path: %v", sa.Error)
	}
}
