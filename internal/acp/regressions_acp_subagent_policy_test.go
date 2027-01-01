// acp_subagent_policy regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_acp_subagent_policy_test.go ----

// subAgentFactoryOf returns the factory the session registered for its
// sub-agents; spawn_agent and the skill forks share it.
func subAgentFactoryOf(t *testing.T, rt *SessionRuntime) subagent.AgentFactory {
	t.Helper()
	raw, ok := rt.registry.Get("spawn_agent")
	if !ok {
		t.Fatal("the session's tool scope has no spawn_agent")
	}
	spawn, ok := raw.(tool.SpawnAgentTool)
	if !ok {
		t.Fatalf("spawn_agent is a %T, want tool.SpawnAgentTool", raw)
	}
	if spawn.AgentFactory == nil {
		t.Fatal("spawn_agent carries no agent factory")
	}
	return spawn.AgentFactory
}

// childAgentOf runs the factory the way a spawn does and returns the agent it
// built.
func childAgentOf(t *testing.T, factory subagent.AgentFactory, prov provider.Provider, tools *tool.Registry) *agent.Agent {
	t.Helper()
	runner := factory(prov, tools, "child", 3)
	child, ok := runner.(*agent.Agent)
	if !ok {
		t.Fatalf("the factory built a %T, want *agent.Agent", runner)
	}
	return child
}

// The provider is the runtime's hand-over point between the loop that owns the
// policy and the factory that spawns a child: it is nil-safe, replaceable and
// read on every spawn.
func TestSessionRuntimePermissionPolicyProvider(t *testing.T) {
	var nilRuntime *SessionRuntime
	nilRuntime.SetPermissionPolicyProvider(func() permission.PermissionPolicy {
		t.Error("a nil runtime must not store or call a provider")
		return nil
	})
	if got := nilRuntime.permissionPolicy(); got != nil {
		t.Fatalf("nil runtime policy = %v, want nil", got)
	}

	rt := &SessionRuntime{}
	if got := rt.permissionPolicy(); got != nil {
		t.Fatalf("runtime without a provider resolves %v, want nil", got)
	}

	first := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode)
	second := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.BypassMode)

	rt.SetPermissionPolicyProvider(func() permission.PermissionPolicy { return first })
	if got := rt.permissionPolicy(); got != first {
		t.Fatalf("policy = %v, want the provider's policy", got)
	}
	rt.SetPermissionPolicyProvider(func() permission.PermissionPolicy { return second })
	if got := rt.permissionPolicy(); got != second {
		t.Fatalf("replaced policy = %v, want the new provider's policy", got)
	}

	// A spawn reads the provider while a session may replace it; the mutex
	// keeps that safe (run this test with -race to prove it).
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if got := rt.permissionPolicy(); got == nil {
					t.Error("the provider vanished during a concurrent read")
					return
				}
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				rt.SetPermissionPolicyProvider(func() permission.PermissionPolicy { return first })
			}
		}()
	}
	wg.Wait()
}

// FR-001/FR-003: a session that has a loop gives its sub-agents that loop's
// policy, and the child gets no approval handler - a policy Ask fails closed.
func TestACPSubAgentInheritsSessionPolicy(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	rt := w.session().Runtime()
	loop := w.h.agentLoopForSession(w.session())
	t.Cleanup(loop.Dispose)

	policy := loop.agent.PermissionPolicy()
	if policy == nil {
		t.Fatal("the session's main agent has no policy")
	}
	if got := rt.permissionPolicy(); got != policy {
		t.Fatalf("the runtime resolves %v, want the main agent's policy", got)
	}

	child := childAgentOf(t, subAgentFactoryOf(t, rt), &parityProvider{}, tool.NewRegistry())
	if got := child.PermissionPolicy(); got != policy {
		t.Fatalf("child policy = %v, want the session's policy", got)
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("an ACP sub-agent must not get an approval handler: its Ask has to fail closed")
	}

	// Regression: building the child leaves the main agent as it was, client
	// approval bridge included.
	if got := loop.agent.PermissionPolicy(); got != policy {
		t.Fatalf("building a child changed the main agent's policy to %v", got)
	}
	if loop.agent.ApprovalHandler() == nil {
		t.Fatal("the main agent lost its client approval bridge")
	}
}

// FR-003: the provider is read when the child is created, so a mode switch
// reaches the sub-agents spawned afterwards.
func TestACPSubAgentFollowsModeSwitch(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	rt := w.session().Runtime()
	loop := w.h.agentLoopForSession(w.session())
	t.Cleanup(loop.Dispose)

	factory := subAgentFactoryOf(t, rt)
	before := childAgentOf(t, factory, &parityProvider{}, tool.NewRegistry())
	if got := before.PermissionPolicy().Mode(); got != permission.SupervisedMode {
		t.Fatalf("child policy mode = %s, want supervised before a switch", got)
	}

	resp, _ := w.call("session/set_mode", map[string]string{"sessionId": w.sessionID, "modeId": "bypass"})
	mustSucceed(t, resp)

	after := childAgentOf(t, factory, &parityProvider{}, tool.NewRegistry())
	if got := after.PermissionPolicy().Mode(); got != permission.BypassMode {
		t.Fatalf("child created after the switch has mode %s, want bypass", got)
	}
	if got := loop.agent.PermissionPolicy().Mode(); got != permission.BypassMode {
		t.Fatalf("main agent mode = %s, want bypass", got)
	}
}

// FR-004: before the session's first turn there is no policy to inherit; a
// spawn must not panic and keeps the legacy behavior (no agent-level policy).
func TestACPSubAgentWithoutPolicyProviderKeepsLegacyBehavior(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	rt := w.session().Runtime()
	if got := rt.permissionPolicy(); got != nil {
		t.Fatalf("a session that has not started a turn already resolves %v", got)
	}

	child := childAgentOf(t, subAgentFactoryOf(t, rt), &parityProvider{}, tool.NewRegistry())
	if got := child.PermissionPolicy(); got != nil {
		t.Fatalf("child policy = %v, want none (legacy behavior)", got)
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("a child must never get an approval handler")
	}
}

// #6377 follow-up: the checkpoint sink provider is the runtime's second
// hand-over point between the loop and the sub-agent factory - the loop owns
// the session's checkpoint manager, the factory hands it to a child as the
// stack its edits record on. Like the policy provider it is nil-safe,
// replaceable and read on every spawn.
func TestSessionRuntimeCheckpointSinkProvider(t *testing.T) {
	var nilRuntime *SessionRuntime
	nilRuntime.SetCheckpointSinkProvider(func() *checkpoint.Manager {
		t.Error("a nil runtime must not store or call a provider")
		return nil
	})
	if got := nilRuntime.checkpointSink(); got != nil {
		t.Fatalf("nil runtime sink = %v, want nil", got)
	}

	rt := &SessionRuntime{}
	if got := rt.checkpointSink(); got != nil {
		t.Fatalf("runtime without a provider resolves %v, want nil", got)
	}

	first, second := checkpoint.NewManager(50), checkpoint.NewManager(50)
	rt.SetCheckpointSinkProvider(func() *checkpoint.Manager { return first })
	if got := rt.checkpointSink(); got != first {
		t.Fatalf("sink = %v, want the provider's manager", got)
	}
	rt.SetCheckpointSinkProvider(func() *checkpoint.Manager { return second })
	if got := rt.checkpointSink(); got != second {
		t.Fatalf("replaced sink = %v, want the new provider's manager", got)
	}
}

// acpEditProbeProvider scripts one edit_file call on path, then ends the run.
type acpEditProbeProvider struct {
	path  string
	calls int32
}

func (*acpEditProbeProvider) Name() string { return "acp-edit-probe" }

func (p *acpEditProbeProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (p *acpEditProbeProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 1, nil
}

func (p *acpEditProbeProvider) ChatStream(_ context.Context, _ []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 4)
	if atomic.AddInt32(&p.calls, 1) == 1 {
		args, _ := json.Marshal(map[string]string{"file_path": p.path, "old_text": "session edits", "new_text": "sub-agent edits"})
		ch <- provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "call-1", Name: "edit_file", Arguments: args},
		}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	} else {
		ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "edited"}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	}
	close(ch)
	return ch, nil
}

// #6377 follow-up: a session that has a loop gives its sub-agents that loop's
// checkpoint stack as their record sink - their edits used to reach it through
// the global saver the loop registered. A real edit_file by the child lands on
// the session's stack, so the session's undo_edit can revert it, while the
// child owns no manager and keeps no undo rights of its own. Before the first
// turn there is no sink and a child records nowhere.
func TestACPSubAgentRecordsOnSessionCheckpointStack(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	rt := w.session().Runtime()
	if got := rt.checkpointSink(); got != nil {
		t.Fatalf("a session that has not started a turn already resolves a sink %v", got)
	}

	loop := w.h.agentLoopForSession(w.session())
	t.Cleanup(loop.Dispose)
	sessionMgr := loop.agent.CheckpointManager()
	if sessionMgr == nil {
		t.Fatal("the session's main agent has no checkpoint manager")
	}
	if got := rt.checkpointSink(); got != sessionMgr {
		t.Fatalf("the runtime resolves %v, want the session agent's manager", got)
	}
	// The edit must go through ungated: the child has no approval channel.
	rt.SetPermissionPolicyProvider(func() permission.PermissionPolicy {
		return permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode)
	})

	fp := filepath.Join(t.TempDir(), "subagent.txt")
	if err := os.WriteFile(fp, []byte("session edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := tool.NewRegistry()
	if err := reg.Register(tool.EditFile{}); err != nil {
		t.Fatal(err)
	}
	child := childAgentOf(t, subAgentFactoryOf(t, rt), &acpEditProbeProvider{path: fp}, reg)
	if child.CheckpointManager() != nil {
		t.Fatal("an ACP sub-agent must not own a checkpoint manager: the sink grants no undo rights")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := child.RunStream(ctx, "edit the file", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if data, _ := os.ReadFile(fp); string(data) != "sub-agent edits\n" {
		t.Fatalf("the sub-agent's edit must land, file=%q", data)
	}
	recorded := 0
	for _, cp := range sessionMgr.List() {
		if cp.FilePath == fp {
			recorded++
		}
	}
	if recorded == 0 {
		t.Fatal("the sub-agent's edit must record on the session's checkpoint stack")
	}
}

// acpPolicyProbeTool is a tool the model may call; the test proves that an
// Ask-gated call is denied before it runs.
type acpPolicyProbeTool struct {
	calls int32
}

func (p *acpPolicyProbeTool) Name() string { return "probe_write" }

func (p *acpPolicyProbeTool) Description() string { return "test-only write probe" }

func (p *acpPolicyProbeTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}

func (p *acpPolicyProbeTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	atomic.AddInt32(&p.calls, 1)
	return tool.Result{Content: "PROBE_EXECUTED"}, nil
}

// acpPolicyProbeProvider scripts one probe_write call, then echoes the tool
// result so the test sees what the permission gate returned.
type acpPolicyProbeProvider struct {
	calls          int32
	lastToolResult string
}

func (p *acpPolicyProbeProvider) Name() string { return "acp-policy-probe" }

func (p *acpPolicyProbeProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, nil
}

func (p *acpPolicyProbeProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 1, nil
}

func (p *acpPolicyProbeProvider) ChatStream(_ context.Context, messages []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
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
	p.lastToolResult = lastToolResultText(messages)
	ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "observed:" + p.lastToolResult}
	ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	close(ch)
	return ch, nil
}

func lastToolResultText(messages []provider.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		for _, b := range messages[i].Content {
			if b.Type == "tool_result" {
				return b.Output
			}
		}
	}
	return ""
}

// FR-003/SC-003: with the inherited policy asking for the tool and no
// approval handler on the child, the call is denied and never executes.
func TestACPSubAgentAskFailsClosed(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	rt := w.session().Runtime()

	askPolicy := permission.NewConfigPolicyWithMode(map[string]permission.Decision{
		"probe_write": permission.Ask,
	}, []string{"."}, permission.SupervisedMode)
	rt.SetPermissionPolicyProvider(func() permission.PermissionPolicy { return askPolicy })

	probe := &acpPolicyProbeTool{}
	reg := tool.NewRegistry()
	if err := reg.Register(probe); err != nil {
		t.Fatalf("register probe: %v", err)
	}

	prov := &acpPolicyProbeProvider{}
	child := childAgentOf(t, subAgentFactoryOf(t, rt), prov, reg)
	if got := child.PermissionPolicy(); got != askPolicy {
		t.Fatalf("child policy = %v, want the session's", got)
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("the child must not have an approval handler")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := child.RunStream(ctx, "call probe_write", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if got := atomic.LoadInt32(&probe.calls); got != 0 {
		t.Fatalf("the Ask-gated tool ran %d time(s); it must fail closed", got)
	}
	if !strings.Contains(prov.lastToolResult, "No approval handler available") {
		t.Fatalf("the tool result %q does not carry the fail-closed denial", prov.lastToolResult)
	}
}
