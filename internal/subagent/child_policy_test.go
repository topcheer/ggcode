package subagent_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

type askProbeTool struct {
	calls int32
}

func (p *askProbeTool) Name() string { return "probe_write" }

func (p *askProbeTool) Description() string { return "test-only write probe" }

func (p *askProbeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (p *askProbeTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	atomic.AddInt32(&p.calls, 1)
	return tool.Result{Content: "PROBE_EXECUTED"}, nil
}

// askProbeProvider scripts one tool call, then echoes the tool result so the
// sub-agent's final text proves what the permission gate returned.
type askProbeProvider struct {
	calls int32
}

func (p *askProbeProvider) Name() string { return "ask-probe" }

func (p *askProbeProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, nil
}

func (p *askProbeProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 1, nil
}

func (p *askProbeProvider) ChatStream(_ context.Context, messages []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 4)
	if atomic.AddInt32(&p.calls, 1) == 1 {
		ch <- provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "call-1", Name: "probe_write", Arguments: []byte(`{}`)},
		}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
		close(ch)
		return ch, nil
	}
	ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "observed:" + lastToolOutput(messages)}
	ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	close(ch)
	return ch, nil
}

func lastToolOutput(messages []provider.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		for _, b := range messages[i].Content {
			if b.Type == "tool_result" {
				return b.Output
			}
		}
	}
	return ""
}

// FR-001/FR-002: a child inherits the parent policy snapshot and has no
// approval handler, so a policy Ask is denied without executing the tool.
func TestChildAgentAskFailsClosedWithoutApprovalHandler(t *testing.T) {
	parentPolicy := permission.NewConfigPolicyWithMode(map[string]permission.Decision{
		"probe_write": permission.Ask,
	}, nil, permission.SupervisedMode)

	probe := &askProbeTool{}
	reg := tool.NewRegistry()
	if err := reg.Register(probe); err != nil {
		t.Fatalf("register probe: %v", err)
	}

	var child *agent.Agent
	factory := func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
		child = agent.NewAgent(prov, tools.(*tool.Registry), systemPrompt, maxTurns)
		child.SetPermissionPolicy(parentPolicy)
		return child
	}

	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 10 * time.Second})
	defer mgr.Shutdown()
	id := mgr.Spawn("probe", "call probe_write", "call probe_write", nil, context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	subagent.Run(ctx, subagent.RunnerConfig{
		Provider:   &askProbeProvider{},
		AllTools:   []subagent.ToolInfo{probe},
		Task:       "call probe_write",
		Manager:    mgr,
		SubAgentID: id,
		AgentFactory: func(prov provider.Provider, tools interface{}, systemPrompt string, maxTurns int) subagent.AgentRunner {
			return factory(prov, tools, systemPrompt, maxTurns)
		},
		BuildToolSet: func([]string, []subagent.ToolInfo) interface{} { return reg },
	})

	result, err := subagent.Wait(ctx, mgr, id)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if got := atomic.LoadInt32(&probe.calls); got != 0 {
		t.Fatalf("Ask-gated tool executed %d time(s); must fail closed", got)
	}
	if !strings.Contains(result, "No approval handler available") {
		t.Fatalf("result %q does not carry the fail-closed denial", result)
	}
	if child == nil {
		t.Fatal("AgentFactory was not called")
	}
	if got := child.PermissionPolicy(); got != parentPolicy {
		t.Fatalf("child policy = %#v, want the inherited parent policy", got)
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("child must not have an approval handler")
	}
}
