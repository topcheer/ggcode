package tool

import (
	"context"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
	"strings"
	"testing"
	"time"
)

type panickingAgentRegistry struct{ inner *mockACPAgentRegistry }

type panickingACPAgentClient struct{ mockACPAgentClient }

// #5825: poll via SnapshotByID (lock-safe). Reading sa.Status off the
// raw *SubAgent races Manager.SetCancel's write under sa.mu (full-package
// -race run).

func (p *panickingAgentRegistry) AgentInfo(name string) (string, string, bool) {
	return p.inner.AgentInfo(name)
}

func (p *panickingAgentRegistry) SetWorkingDir(dir string) { p.inner.SetWorkingDir(dir) }

func (p *panickingAgentRegistry) Get(ctx context.Context, name string) (ACPAgentClient, error) {
	return &panickingACPAgentClient{}, nil
}

func (c *panickingACPAgentClient) PromptStream(
	ctx context.Context,
	prompt string,
	onEvent func(ACPPromptEvent),
) (*ACPPromptResult, error) {
	panic("boom from stream")
}

func (p *panickingAgentRegistry) Available() []string { return p.inner.Available() }

func TestIssue4436DelegatePanicCompletesSubAgent(t *testing.T) {
	reg := &mockACPAgentRegistry{
		agents: map[string]agentEntry{
			"boom": {"Boom Agent", "panics on stream"},
		},
	}

	reg2 := &panickingAgentRegistry{inner: reg}

	mgr := subagent.NewManager(config.SubAgentConfig{})
	tool := DelegateTool{
		Manager:         reg2,
		SubAgentManager: mgr,
		WorkingDir:      "",
	}

	res, err := tool.Execute(context.Background(), []byte(`{"agent":"boom","prompt":"go"}`))
	if err != nil {
		t.Fatalf("execute returned err: %v", err)
	}
	if res.IsError {
		t.Fatalf("execute reported error: %s", res.Content)
	}

	fields := strings.Fields(res.Content)
	id := ""
	for i, f := range fields {
		if f == "agent_id" && i+1 < len(fields) {
			id = strings.Trim(fields[i+1], `"`)
			break
		}
	}
	if id == "" {
		t.Fatalf("no agent_id in output: %s", res.Content)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {

		if snap, ok := mgr.SnapshotByID(id); ok {
			if snap.Status != subagent.StatusRunning && snap.Status != subagent.StatusPending {

				if snap.Status == subagent.StatusFailed || snap.Status == subagent.StatusCompleted || snap.Status == subagent.StatusCancelled {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("sub-agent %q still running after panic (not completed)", id)
}
