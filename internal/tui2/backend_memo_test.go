package tui2

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// countingGlob stands in for the read-only glob tool the agent memoizes (glob
// is in its speculative-safe set) and counts its executions.
type countingGlob struct{ calls atomic.Int32 }

func (g *countingGlob) Name() string        { return "glob" }
func (g *countingGlob) Description() string { return "Counting glob stand-in" }
func (g *countingGlob) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`)
}
func (g *countingGlob) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	g.calls.Add(1)
	return tool.Result{Content: "a.txt\nb.txt"}, nil
}

// undoOnSecondStream runs fn during the provider's second ChatStream call of
// the turn - after the first tool result was memoized and before the model's
// repeat call reaches the memo - the moment a /undo lands between two calls
// of one run.
type undoOnSecondStream struct {
	scriptedProvider
	calls atomic.Int32
	fn    func()
}

func (p *undoOnSecondStream) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	if p.calls.Add(1) == 2 && p.fn != nil {
		p.fn()
	}
	return p.scriptedProvider.ChatStream(ctx, messages, tools)
}

// A /undo restores files behind the agent's back, so the tool memo, the
// speculative cache and the command cache are dropped with it: a memoised
// read that would have answered from the pre-undo content runs again (audit
// follow-up 7 - agent.InvalidateToolCaches had no caller).
func TestUndoInvalidatesToolMemo(t *testing.T) {
	glob := &countingGlob{}
	registry := tool.NewRegistry()
	if err := registry.Register(glob); err != nil {
		t.Fatal(err)
	}
	// One turn, three provider calls: the model lists the files twice, then
	// answers. The second listing is a memo hit - unless an undo landed in
	// between.
	toolCall := []provider.StreamEvent{
		{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "glob", Arguments: json.RawMessage(`{"pattern":"*.txt"}`)}},
		{Type: provider.StreamEventDone},
	}
	prov := &undoOnSecondStream{scriptedProvider: scriptedProvider{streams: [][]provider.StreamEvent{
		toolCall, toolCall, {{Type: provider.StreamEventText, Text: "listed"}, {Type: provider.StreamEventDone}},
	}}}
	dir := t.TempDir()
	ag := agent.NewAgent(prov, registry, dir, 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)

	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	cm := checkpoint.NewManager(10)
	ag.SetCheckpointManager(cm)
	cm.SaveWithExistence(path, "old", "new", "write_file", true)
	prov.fn = func() {
		if _, err := backend.UndoLastCheckpoint(); err != nil {
			t.Errorf("UndoLastCheckpoint during the turn: %v", err)
		}
	}
	if err := backend.RunTurn(context.Background(), "list the files twice", TurnRequest{}); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if got := glob.calls.Load(); got != 2 {
		t.Fatalf("glob executions = %d, want 2 (the memo was invalidated by the undo)", got)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
		t.Fatalf("notes.txt after undo = %q, %v; want the old content", data, err)
	}

	// Control: without an undo in between, the second listing is a memo hit.
	glob.calls.Store(0)
	plain := &scriptedProvider{streams: [][]provider.StreamEvent{toolCall, toolCall, {{Type: provider.StreamEventText, Text: "listed"}, {Type: provider.StreamEventDone}}}}
	ag2 := agent.NewAgent(plain, registry, dir, 5)
	ag2.SetPermissionPolicy(pol)
	if err := NewAgentBackend(ag2, pol).RunTurn(context.Background(), "list the files twice", TurnRequest{}); err != nil {
		t.Fatalf("RunTurn (control): %v", err)
	}
	if got := glob.calls.Load(); got != 1 {
		t.Fatalf("control: glob executions = %d, want 1 (the repeat call is a memo hit)", got)
	}
}
