package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// wait_before_spawn_* fakes: a spawn_agent that records the agent id, and a
// wait_agent that fails when its target has not been spawned yet.

type wbsSpawnTool struct{ spawned *sync.Map }

func (wbsSpawnTool) Name() string                { return "spawn_agent" }
func (wbsSpawnTool) Description() string         { return "spawn" }
func (wbsSpawnTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t wbsSpawnTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var a struct {
		AgentID string `json:"agent_id"`
	}
	_ = json.Unmarshal(input, &a)
	t.spawned.Store(a.AgentID, true)
	return tool.Result{Content: "spawned " + a.AgentID}, nil
}

type wbsWaitTool struct{ spawned *sync.Map }

func (wbsWaitTool) Name() string                { return "wait_agent" }
func (wbsWaitTool) Description() string         { return "wait" }
func (wbsWaitTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t wbsWaitTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var a struct {
		AgentID string `json:"agent_id"`
	}
	_ = json.Unmarshal(input, &a)
	if _, ok := t.spawned.Load(a.AgentID); !ok {
		return tool.Result{IsError: true, Content: "wait failed: sub-agent " + a.AgentID + " not found"}, nil
	}
	return tool.Result{Content: "result of " + a.AgentID}, nil
}

func wbsCall(id, name, args string) provider.ContentBlock {
	return provider.ToolUseBlock(id, name, []byte(args))
}

// runWaitSpawnBatch plays one assistant turn with the given tool calls and
// returns the tool_result blocks keyed by tool_use id.
func runWaitSpawnBatch(t *testing.T, calls ...provider.ContentBlock) map[string]provider.ContentBlock {
	t.Helper()
	// Relocate the process so nothing lands in the package dir; t.Chdir puts
	// the cwd back afterwards (later tests read source files relative to it).
	t.Chdir(t.TempDir())
	spawned := &sync.Map{}
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: calls}, Usage: provider.TokenUsage{InputTokens: 1, OutputTokens: 1}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}, Usage: provider.TokenUsage{InputTokens: 1, OutputTokens: 1}},
	}}
	registry := tool.NewRegistry()
	_ = registry.Register(wbsSpawnTool{spawned: spawned})
	_ = registry.Register(wbsWaitTool{spawned: spawned})
	a := NewAgent(mp, registry, "", 10)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run: %v", err)
	}
	results := map[string]provider.ContentBlock{}
	for _, m := range a.Messages() {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				results[b.ToolID] = b
			}
		}
	}
	return results
}

// Two wait_agent calls used to be pre-executed concurrently before the batch
// loop ran the spawn_agent calls of the same turn, so both waited on agents
// that did not exist yet.
func TestWaitAgentInSameBatchSeesSpawnedAgent(t *testing.T) {
	results := runWaitSpawnBatch(t,
		wbsCall("s1", "spawn_agent", `{"agent_id":"a1"}`),
		wbsCall("s2", "spawn_agent", `{"agent_id":"a2"}`),
		wbsCall("w1", "wait_agent", `{"agent_id":"a1"}`),
		wbsCall("w2", "wait_agent", `{"agent_id":"a2"}`),
	)
	for _, id := range []string{"w1", "w2"} {
		r, ok := results[id]
		if !ok {
			t.Fatalf("%s: no tool_result produced", id)
		}
		if r.IsError {
			t.Errorf("%s: wait_agent failed although spawn_agent ran in the same batch: %q", id, r.Output)
		}
	}
	if !strings.Contains(results["w1"].Output, "result of a1") || !strings.Contains(results["w2"].Output, "result of a2") {
		t.Errorf("wait results mismatch: w1=%q w2=%q", results["w1"].Output, results["w2"].Output)
	}
}

// A wait written before its spawn in the same batch is executed after the
// spawn (waits run last), and non-wait calls keep their relative order.
func TestWaitAgentBeforeSpawnInBatchIsReordered(t *testing.T) {
	results := runWaitSpawnBatch(t,
		wbsCall("w1", "wait_agent", `{"agent_id":"a1"}`),
		wbsCall("s1", "spawn_agent", `{"agent_id":"a1"}`),
		wbsCall("w2", "wait_agent", `{"agent_id":"a2"}`),
		wbsCall("s2", "spawn_agent", `{"agent_id":"a2"}`),
	)
	for _, id := range []string{"w1", "w2"} {
		if r := results[id]; r.IsError {
			t.Errorf("%s: wait_agent ran before its spawn_agent: %q", id, r.Output)
		}
	}
}

func TestPreExecuteWaitToolsSkippedWhenBatchSpawns(t *testing.T) {
	spawned := &sync.Map{}
	registry := tool.NewRegistry()
	_ = registry.Register(wbsSpawnTool{spawned: spawned})
	_ = registry.Register(wbsWaitTool{spawned: spawned})
	a := NewAgent(&mockProvider{}, registry, "", 1)
	calls := []provider.ToolCallDelta{
		{ID: "s1", Name: "spawn_agent", Arguments: json.RawMessage(`{"agent_id":"a1"}`)},
		{ID: "w1", Name: "wait_agent", Arguments: json.RawMessage(`{"agent_id":"a1"}`)},
		{ID: "w2", Name: "wait_agent", Arguments: json.RawMessage(`{"agent_id":"a1"}`)},
	}
	if got := a.preExecuteWaitTools(context.Background(), calls); got != nil {
		t.Fatalf("wait tools must not be pre-executed when the batch spawns agents, got %v", got)
	}
}

func TestOrderWaitToolsLast(t *testing.T) {
	mk := func(ids ...string) []provider.ToolCallDelta {
		var out []provider.ToolCallDelta
		for _, id := range ids {
			name := "spawn_agent"
			if strings.HasPrefix(id, "w") {
				name = "wait_agent"
			} else if strings.HasPrefix(id, "r") {
				name = "read_file"
			}
			out = append(out, provider.ToolCallDelta{ID: id, Name: name})
		}
		return out
	}
	ids := func(calls []provider.ToolCallDelta) string {
		var sb strings.Builder
		for _, c := range calls {
			sb.WriteString(c.ID + " ")
		}
		return strings.TrimSpace(sb.String())
	}

	in := mk("w1", "s1", "r1", "w2", "s2")
	out, perm := orderWaitToolsLast(in)
	if perm == nil {
		t.Fatal("expected a permutation for a mixed batch")
	}
	if got := ids(out); got != "s1 r1 s2 w1 w2" {
		t.Fatalf("reordered batch = %q, want s1 r1 s2 w1 w2", got)
	}
	for newIdx, oldIdx := range perm {
		if out[newIdx].ID != in[oldIdx].ID {
			t.Fatalf("perm[%d]=%d points at %s, not %s", newIdx, oldIdx, in[oldIdx].ID, out[newIdx].ID)
		}
	}
	// pre-executed results follow their call through the permutation
	results := map[int]preExecutedResult{0: {result: tool.Result{Content: "w1"}}}
	remapped := remapPreExecuted(results, perm)
	if got := remapped[3].result.Content; got != "w1" {
		t.Fatalf("remapped result for w1 = %q at index 3, want w1", got)
	}

	// already ordered: input slice returned untouched, no permutation
	ordered := mk("s1", "r1", "w1", "w2")
	same, p := orderWaitToolsLast(ordered)
	if p != nil || &same[0] != &ordered[0] {
		t.Fatalf("already-ordered batch must be returned as-is, got perm=%v", p)
	}
	// no waits at all
	none := mk("s1", "r1")
	same, p = orderWaitToolsLast(none)
	if p != nil || &same[0] != &none[0] {
		t.Fatalf("batch without waits must be returned as-is, got perm=%v", p)
	}
}
