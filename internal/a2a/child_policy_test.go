package a2a

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

type a2aSafeTool struct{}

func (a2aSafeTool) Name() string                { return "safe_read" }
func (a2aSafeTool) Description() string         { return "safe" }
func (a2aSafeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (a2aSafeTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "ok"}, nil
}

type a2aBlockedTool struct{}

func (a2aBlockedTool) Name() string                { return "session_control" }
func (a2aBlockedTool) Description() string         { return "sensitive" }
func (a2aBlockedTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (a2aBlockedTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Content: "executed"}, nil
}
func (a2aBlockedTool) SubAgentBlocked() bool { return true }

type a2aAskProbe struct{ calls int32 }

func (*a2aAskProbe) Name() string                { return "ask_probe" }
func (*a2aAskProbe) Description() string         { return "ask probe" }
func (*a2aAskProbe) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (p *a2aAskProbe) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	atomic.AddInt32(&p.calls, 1)
	return tool.Result{Content: "PROBE_EXECUTED"}, nil
}

type a2aProbeProvider struct{ calls int32 }

func (*a2aProbeProvider) Name() string { return "a2a-probe" }
func (*a2aProbeProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}
func (*a2aProbeProvider) CountTokens(context.Context, []provider.Message) (int, error) { return 1, nil }

func (p *a2aProbeProvider) ChatStream(_ context.Context, messages []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 4)
	if atomic.AddInt32(&p.calls, 1) == 1 {
		ch <- provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "call-1", Name: "ask_probe", Arguments: []byte(`{}`)},
		}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	} else {
		ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "observed:" + lastA2AToolOutput(messages)}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	}
	close(ch)
	return ch, nil
}

func lastA2AToolOutput(messages []provider.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		for _, b := range messages[i].Content {
			if b.Type == "tool_result" {
				return b.Output
			}
		}
	}
	return ""
}

func TestNewTaskChildAgentInheritsHostPolicy(t *testing.T) {
	reg := tool.NewRegistry()
	parent := agent.NewAgent(nil, reg, "host prompt", 0)
	parent.SetWorkingDir("/host/workspace")
	policy := permission.NewConfigPolicyWithMode(nil, []string{"/host/workspace"}, permission.SupervisedMode)
	parent.SetPermissionPolicy(policy)

	h := NewTaskHandler("/host/workspace", parent, reg)
	child, err := h.newTaskChildAgent(&SkillPermission{}, SkillFullTask)
	if err != nil {
		t.Fatalf("newTaskChildAgent: %v", err)
	}
	if got := child.PermissionPolicy(); got != policy {
		t.Fatalf("child policy = %#v, want the host snapshot %#v", got, policy)
	}
	if child.ApprovalHandler() != nil {
		t.Fatal("A2A child must not have an approval handler")
	}
}

// a2aEditProbeProvider scripts one edit_file call on path, then ends the run.
type a2aEditProbeProvider struct {
	path  string
	calls int32
}

func (*a2aEditProbeProvider) Name() string { return "a2a-edit-probe" }

func (p *a2aEditProbeProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (p *a2aEditProbeProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 1, nil
}

func (p *a2aEditProbeProvider) ChatStream(_ context.Context, _ []provider.Message, _ []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 4)
	if atomic.AddInt32(&p.calls, 1) == 1 {
		args, _ := json.Marshal(map[string]string{"file_path": p.path, "old_text": "host edits", "new_text": "task edits"})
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

// #6377 follow-up: the A2A task child owns no checkpoint manager; its edits
// record on the host's stack through the record sink, as they did through the
// global saver, so the host's undo_edit can revert them. A real edit_file run
// by the task child lands on the host's manager.
func TestTaskChildAgentRecordsEditsOnHostCheckpointStack(t *testing.T) {
	fp := filepath.Join(t.TempDir(), "task.txt")
	if err := os.WriteFile(fp, []byte("host edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := tool.NewRegistry()
	if err := reg.Register(tool.EditFile{}); err != nil {
		t.Fatal(err)
	}
	prov := &a2aEditProbeProvider{path: fp}
	parent := agent.NewAgent(prov, reg, "host prompt", 0)
	parent.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode))
	hostMgr := checkpoint.NewManager(50)
	parent.SetCheckpointManager(hostMgr)
	h := NewTaskHandler("/host/workspace", parent, reg)

	if _, err := h.executeAgent(context.Background(), &SkillPermission{MaxIterations: 3}, SkillFullTask, []Message{{
		Role:  "user",
		Parts: []Part{{Kind: "text", Text: "edit the file"}},
	}}); err != nil {
		t.Fatalf("executeAgent: %v", err)
	}
	if data, _ := os.ReadFile(fp); string(data) != "task edits\n" {
		t.Fatalf("the task child's edit must land, file=%q", data)
	}
	recorded := 0
	for _, cp := range hostMgr.List() {
		if cp.FilePath == fp {
			recorded++
		}
	}
	if recorded == 0 {
		t.Fatal("the task child's edit must record on the host's checkpoint stack")
	}
}

func TestNewTaskChildAgentRejectsNilHostPolicy(t *testing.T) {
	parent := agent.NewAgent(nil, tool.NewRegistry(), "host prompt", 0)
	h := NewTaskHandler("/host/workspace", parent, parent.ToolRegistry())

	child, err := h.newTaskChildAgent(&SkillPermission{}, SkillFullTask)
	if err == nil {
		t.Fatalf("expected refusal, got child %#v", child)
	}
	if !strings.Contains(err.Error(), "no permission policy") {
		t.Fatalf("error %q should explain the missing host policy", err)
	}
}

func TestChildRegistryFiltersChildDeniedTools(t *testing.T) {
	reg := tool.NewRegistry()
	if err := reg.Register(a2aSafeTool{}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(a2aBlockedTool{}); err != nil {
		t.Fatal(err)
	}
	parent := agent.NewAgent(nil, reg, "host prompt", 0)
	h := NewTaskHandler("/host/workspace", parent, reg)

	full := h.childRegistry(&SkillPermission{})
	if _, ok := full.Get("safe_read"); !ok {
		t.Fatal("full-task child lost a safe tool")
	}
	if _, ok := full.Get("session_control"); ok {
		t.Fatal("full-task child kept a SubAgentBlocked tool")
	}

	allowed := h.childRegistry(&SkillPermission{AllowedTools: []string{"safe_read", "session_control"}})
	if _, ok := allowed.Get("safe_read"); !ok {
		t.Fatal("allowlisted safe tool missing")
	}
	if _, ok := allowed.Get("session_control"); ok {
		t.Fatal("allowlist must not override the child tool boundary")
	}

	if _, ok := reg.Get("session_control"); !ok {
		t.Fatal("childRegistry mutated the host registry")
	}
}

// FR-009: the created A2A child runs under the inherited policy; a policy Ask
// has no approval channel and must not execute the tool.
func TestExecuteAgentAskFailsClosed(t *testing.T) {
	probe := &a2aAskProbe{}
	reg := tool.NewRegistry()
	if err := reg.Register(probe); err != nil {
		t.Fatal(err)
	}
	prov := &a2aProbeProvider{}
	parent := agent.NewAgent(prov, reg, "host prompt", 0)
	parent.SetPermissionPolicy(permission.NewConfigPolicyWithMode(map[string]permission.Decision{
		"ask_probe": permission.Ask,
	}, nil, permission.SupervisedMode))
	h := NewTaskHandler("/host/workspace", parent, reg)

	result, err := h.executeAgent(context.Background(), &SkillPermission{MaxIterations: 3}, SkillFullTask, []Message{{
		Role:  "user",
		Parts: []Part{{Kind: "text", Text: "run the probe"}},
	}})
	if err != nil {
		t.Fatalf("executeAgent: %v", err)
	}
	if got := atomic.LoadInt32(&probe.calls); got != 0 {
		t.Fatalf("Ask-gated A2A tool executed %d time(s)", got)
	}
	if !strings.Contains(result, "No approval handler available") {
		t.Fatalf("result %q does not carry the fail-closed denial", result)
	}
}
