package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// probeGroup is the concurrency counter shared by the probes of one batch.
type probeGroup struct {
	mu      sync.Mutex
	running int
	maxSeen int
}

func (g *probeGroup) enter() {
	g.mu.Lock()
	g.running++
	if g.running > g.maxSeen {
		g.maxSeen = g.running
	}
	g.mu.Unlock()
}

func (g *probeGroup) exit() {
	g.mu.Lock()
	g.running--
	g.mu.Unlock()
}

func (g *probeGroup) max() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.maxSeen
}

// batchProbeTool records how the batch scheduler ran it: concurrency, start
// and end times, execution count.
type batchProbeTool struct {
	name     string
	group    *probeGroup
	sleep    time.Duration
	untilCtx bool // run until the context is cancelled (cancellation pins)

	mu       sync.Mutex
	running  int
	maxSeen  int
	executed int
	started  []time.Time
	ended    []time.Time
}

func (t *batchProbeTool) Name() string                { return t.name }
func (t *batchProbeTool) Description() string         { return "batch probe tool" }
func (t *batchProbeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (t *batchProbeTool) Execute(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	t.mu.Lock()
	t.running++
	if t.running > t.maxSeen {
		t.maxSeen = t.running
	}
	t.executed++
	t.started = append(t.started, time.Now())
	t.mu.Unlock()
	if t.group != nil {
		t.group.enter()
	}
	defer func() {
		t.mu.Lock()
		t.running--
		t.ended = append(t.ended, time.Now())
		t.mu.Unlock()
		if t.group != nil {
			t.group.exit()
		}
	}()
	if t.untilCtx {
		<-ctx.Done()
		return tool.Result{Content: ctx.Err().Error(), IsError: true}, nil
	}
	if t.sleep > 0 {
		select {
		case <-time.After(t.sleep):
		case <-ctx.Done():
		}
	}
	return tool.Result{Content: t.name + " ok"}, nil
}

func (t *batchProbeTool) counts() (executed, maxSeen int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.executed, t.maxSeen
}

func (t *batchProbeTool) lastEnd() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.ended) == 0 {
		return time.Time{}
	}
	return t.ended[len(t.ended)-1]
}

func (t *batchProbeTool) firstStart() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.started) == 0 {
		return time.Time{}
	}
	return t.started[0]
}

func toolCallResponse(calls ...provider.ContentBlock) *provider.ChatResponse {
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: calls},
		Usage:   provider.TokenUsage{InputTokens: 5, OutputTokens: 2},
	}
}

func finalTextResponse() *provider.ChatResponse {
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "done"}}},
		Usage:   provider.TokenUsage{InputTokens: 5, OutputTokens: 1},
	}
}

// toolResultIDs returns the tool_result ids of the last user message that
// carries tool results, in transcript order.
func toolResultIDs(msgs []provider.Message) []string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		var ids []string
		for _, b := range msgs[i].Content {
			if b.Type == "tool_result" {
				ids = append(ids, b.ToolID)
			}
		}
		if len(ids) > 0 {
			return ids
		}
	}
	return nil
}

// toolResultTexts returns id -> output of the tool_result blocks of the last
// user message that carries tool results.
func toolResultTexts(msgs []provider.Message) map[string]string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		out := map[string]string{}
		for _, b := range msgs[i].Content {
			if b.Type == "tool_result" {
				out[b.ToolID] = b.Output
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// The calls of one LLM turn run concurrently (owner decision 2026-12-26) and
// their results are collected in call order: three 240 ms calls finish in
// well under the serial 720 ms, every tool executes exactly once, and the
// transcript (events and the next turn's tool_result message) keeps the
// call order.
func TestToolBatchRunsConcurrentlyAndCollectsInOrder(t *testing.T) {
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		toolCallResponse(
			provider.ToolUseBlock("c1", "slow", []byte(`{}`)),
			provider.ToolUseBlock("c2", "mid", []byte(`{}`)),
			provider.ToolUseBlock("c3", "fast", []byte(`{}`)),
		),
		finalTextResponse(),
	}}
	reg := tool.NewRegistry()
	group := &probeGroup{}
	slow := &batchProbeTool{name: "slow", group: group, sleep: 240 * time.Millisecond}
	mid := &batchProbeTool{name: "mid", group: group, sleep: 160 * time.Millisecond}
	fast := &batchProbeTool{name: "fast", group: group, sleep: 80 * time.Millisecond}
	for _, p := range []*batchProbeTool{slow, mid, fast} {
		if err := reg.Register(p); err != nil {
			t.Fatalf("register %s: %v", p.name, err)
		}
	}
	a := NewAgent(mp, reg, "", 4)

	var resultOrder, finishedOrder []string
	var seq []string // event kinds in arrival order: finished/result tags with the call id
	start := time.Now()
	err := a.RunStream(context.Background(), "run the batch", func(ev provider.StreamEvent) {
		switch ev.Type {
		case provider.StreamEventToolResult:
			resultOrder = append(resultOrder, ev.Tool.ID)
			seq = append(seq, "result:"+ev.Tool.ID)
		case provider.StreamEventToolFinished:
			finishedOrder = append(finishedOrder, ev.Tool.ID)
			seq = append(seq, "finished:"+ev.Tool.ID)
		}
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if elapsed >= 480*time.Millisecond {
		t.Fatalf("batch took %v: the calls did not overlap (serial would be ~480ms)", elapsed)
	}
	if group.max() != 3 {
		t.Fatalf("max concurrency seen = %d, want 3 (all calls in flight together)", group.max())
	}
	if e1, e2, e3 := slow.executed, mid.executed, fast.executed; e1 != 1 || e2 != 1 || e3 != 1 {
		t.Fatalf("executions = %d/%d/%d, want 1 each", e1, e2, e3)
	}
	want := []string{"c1", "c2", "c3"}
	if got := resultOrder; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("tool result events = %v, want call order %v", got, want)
	}
	// The completion notices come the moment each call returns - completion
	// order (fast, mid, slow) - and all of them before the first result, which
	// only starts after the whole batch finished.
	if got := finishedOrder; len(got) != 3 || got[0] != "c3" || got[1] != "c2" || got[2] != "c1" {
		t.Fatalf("tool finished events = %v, want completion order [c3 c2 c1]", got)
	}
	firstResult := -1
	for i, s := range seq {
		if strings.HasPrefix(s, "result:") {
			firstResult = i
			break
		}
	}
	if firstResult != 3 {
		t.Fatalf("event sequence = %v, want the three finished notices before any result", seq)
	}
	mp.mu.Lock()
	captured := append([]provider.Message(nil), mp.capturedMsgs[len(mp.capturedMsgs)-1]...)
	mp.mu.Unlock()
	if got := toolResultIDs(captured); len(got) != 3 || got[0] != "c1" || got[1] != "c2" || got[2] != "c3" {
		t.Fatalf("next-turn tool_result ids = %v, want call order [c1 c2 c3]", got)
	}
}

// A single-call turn announces nothing: its event sequence stays exactly the
// historical one (the result event is the only tool event after the call).
func TestToolBatchSingleCallEmitsNoFinishedNotice(t *testing.T) {
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		toolCallResponse(provider.ToolUseBlock("s1", "only", []byte(`{}`))),
		finalTextResponse(),
	}}
	reg := tool.NewRegistry()
	if err := reg.Register(&batchProbeTool{name: "only"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	a := NewAgent(mp, reg, "", 4)
	var seq []string
	if err := a.RunStream(context.Background(), "one call", func(ev provider.StreamEvent) {
		switch ev.Type {
		case provider.StreamEventToolResult:
			seq = append(seq, "result:"+ev.Tool.ID)
		case provider.StreamEventToolFinished:
			seq = append(seq, "finished:"+ev.Tool.ID)
		}
	}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(seq) != 1 || seq[0] != "result:s1" {
		t.Fatalf("tool events = %v, want exactly [result:s1]", seq)
	}
}

// Permission prompts are user-facing: concurrent calls take their turn at
// the user (never two dialogs at once) and every approved call still runs.
func TestToolBatchSerializesApprovals(t *testing.T) {
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		toolCallResponse(
			provider.ToolUseBlock("a1", "asked", []byte(`{}`)),
			provider.ToolUseBlock("a2", "asked", []byte(`{}`)),
			provider.ToolUseBlock("a3", "asked", []byte(`{}`)),
		),
		finalTextResponse(),
	}}
	// The same tool three times is not a dedup twin (not speculative-safe):
	// three approvals, one at a time.
	reg := tool.NewRegistry()
	probe := &batchProbeTool{name: "asked", sleep: 20 * time.Millisecond}
	if err := reg.Register(probe); err != nil {
		t.Fatalf("register: %v", err)
	}
	a := NewAgent(mp, reg, "", 4)
	a.policy = &stubAskPolicy{mode: permission.SupervisedMode}
	a.askThrottle = permission.NewAskThrottle()
	a.approvalMemory = permission.NewApprovalMemory()
	var inFlight, maxInFlight, prompts atomic.Int32
	a.onApproval = func(context.Context, string, string) permission.Decision {
		if n := inFlight.Add(1); n > maxInFlight.Load() {
			maxInFlight.Store(n)
		}
		prompts.Add(1)
		time.Sleep(40 * time.Millisecond)
		inFlight.Add(-1)
		return permission.Allow
	}

	err := a.RunStream(context.Background(), "ask for everything", func(provider.StreamEvent) {})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if maxInFlight.Load() != 1 {
		t.Fatalf("max concurrent approval prompts = %d, want 1", maxInFlight.Load())
	}
	if prompts.Load() != 3 {
		t.Fatalf("prompts = %d, want 3", prompts.Load())
	}
	if executed, _ := probe.counts(); executed != 3 {
		t.Fatalf("executed = %d, want 3 approved executions", executed)
	}
}

// The wait family (wait_agent / teammate_results) runs in the second wave so
// a spawn_agent earlier in the batch has run before the waits observe it.
func TestToolBatchWaitFamilyRunsAfterSpawns(t *testing.T) {
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		toolCallResponse(
			provider.ToolUseBlock("w1", "wait_agent", []byte(`{}`)),
			provider.ToolUseBlock("s1", "spawn_agent", []byte(`{}`)),
			provider.ToolUseBlock("r1", "read_x", []byte(`{}`)),
			provider.ToolUseBlock("w2", "wait_agent", []byte(`{"agent_id":"other"}`)),
		),
		finalTextResponse(),
	}}
	reg := tool.NewRegistry()
	wait := &batchProbeTool{name: "wait_agent"}
	spawn := &batchProbeTool{name: "spawn_agent", sleep: 120 * time.Millisecond}
	read := &batchProbeTool{name: "read_x"}
	for _, p := range []*batchProbeTool{wait, spawn, read} {
		if err := reg.Register(p); err != nil {
			t.Fatalf("register %s: %v", p.name, err)
		}
	}
	a := NewAgent(mp, reg, "", 4)
	var order []string
	err := a.RunStream(context.Background(), "spawn and wait", func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventToolResult {
			order = append(order, ev.Tool.ID)
		}
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if e, _ := wait.counts(); e != 2 {
		t.Fatalf("wait_agent executed %d times, want 2", e)
	}
	// Both waits are wait tools with identical args? No: w2 has different
	// args, and wait tools are not speculative-safe, so both run.
	if !wait.firstStart().After(spawn.lastEnd()) {
		t.Fatalf("first wait started at %v before the spawn ended at %v", wait.firstStart(), spawn.lastEnd())
	}
	// Results keep the batch's reorder contract (wait tools last, as the
	// serial loop already produced), and the waits only started after the
	// spawn ended.
	want := []string{"s1", "r1", "w1", "w2"}
	for i, id := range want {
		if len(order) != 4 || order[i] != id {
			t.Fatalf("tool result events = %v, want call order %v", order, want)
		}
	}
}

// Cancelling the run while a batch executes cancels the calls and still
// leaves one tool_result per tool_use in the transcript.
func TestToolBatchCancellationKeepsTranscriptBalanced(t *testing.T) {
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		toolCallResponse(
			provider.ToolUseBlock("k1", "blocker", []byte(`{}`)),
			provider.ToolUseBlock("k2", "blocker", []byte(`{"n":2}`)),
		),
		finalTextResponse(),
	}}
	reg := tool.NewRegistry()
	blocker := &batchProbeTool{name: "blocker", untilCtx: true}
	if err := reg.Register(blocker); err != nil {
		t.Fatalf("register: %v", err)
	}
	a := NewAgent(mp, reg, "", 4)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(120*time.Millisecond, cancel)
	err := a.RunStream(ctx, "block", func(provider.StreamEvent) {})
	if err != nil && err != context.Canceled {
		t.Fatalf("run: %v", err)
	}
	if executed, _ := blocker.counts(); executed != 2 {
		t.Fatalf("executed = %d, want both calls started", executed)
	}
	msgs := a.contextManager.Messages()
	if got := toolResultIDs(msgs); len(got) != 2 || got[0] != "k1" || got[1] != "k2" {
		t.Fatalf("tool_result ids = %v, want one per tool_use in call order", got)
	}
}

// A call that completed before the cancellation keeps its real result: the
// cancelled fill is for calls that never ran (reviewer repro for #6336 - the
// finalize stage used to report every call after the stop index as cancelled).
func TestToolBatchCancelKeepsCompletedResults(t *testing.T) {
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		toolCallResponse(
			provider.ToolUseBlock("k1", "blocker", []byte(`{"n":1}`)),
			provider.ToolUseBlock("k2", "quick", []byte(`{}`)),
		),
		finalTextResponse(),
	}}
	reg := tool.NewRegistry()
	if err := reg.Register(&batchProbeTool{name: "blocker", untilCtx: true}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := reg.Register(&batchProbeTool{name: "quick", sleep: 20 * time.Millisecond}); err != nil {
		t.Fatalf("register: %v", err)
	}
	a := NewAgent(mp, reg, "", 4)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	err := a.RunStream(ctx, "cancel", func(provider.StreamEvent) {})
	if err != nil && err != context.Canceled {
		t.Fatalf("run: %v", err)
	}
	texts := toolResultTexts(a.contextManager.Messages())
	if len(texts) != 2 {
		t.Fatalf("tool_result blocks = %v, want one per tool_use", texts)
	}
	if !strings.Contains(texts["k2"], "quick ok") {
		t.Fatalf("k2 completed before the cancel and must keep its result, got %q", texts["k2"])
	}
	if texts["k1"] == "" || texts["k1"] == "operation cancelled by user" {
		t.Fatalf("k1 ran until the cancellation and must carry its own result, got %q", texts["k1"])
	}
}

// A cache hit goes through the common post-result block like any executed call
// (reviewer P1 on #6336): the command cache stores the raw output, so a hit
// must be redacted before it reaches the transcript - and the tool must not
// execute.
func TestToolBatchCacheHitIsRedacted(t *testing.T) {
	args := json.RawMessage(`{"command":"make verify-ci","working_dir":"/tmp/repo"}`)
	token := "ghp_" + strings.Repeat("a", 36)
	marker := "[REDACTED:" + "github_token]"
	reg := tool.NewRegistry()
	probe := &batchProbeTool{name: "run_command"}
	if err := reg.Register(probe); err != nil {
		t.Fatalf("register: %v", err)
	}
	a := NewAgent(&mockProvider{}, reg, "", 4)
	a.policy = &stubDecisionPolicy{mode: permission.AutoMode, decision: permission.Allow}
	a.storeCommandResult("run_command", args, tool.Result{Content: "GITHUB_TOKEN=" + token})
	toolCalls := []provider.ToolCallDelta{{ID: "h1", Name: "run_command", Arguments: args}}
	action, err, _ := a.runToolBatch(context.Background(), func(provider.StreamEvent) {}, a.contextManager.Messages(), toolCalls, 0, "", 0, "cached", nil, nil, newRunStats("cached"), &loopState{detectorContinueBudget: 2})
	if err != nil || action != chatTurnContinue {
		t.Fatalf("batch action=%v err=%v, want a clean continue", action, err)
	}
	if executed, _ := probe.counts(); executed != 0 {
		t.Fatalf("tool executed %d times, want a cache hit", executed)
	}
	texts := toolResultTexts(a.contextManager.Messages())
	if strings.Contains(texts["h1"], token) || !strings.Contains(texts["h1"], marker) {
		t.Fatalf("cache hit reached the transcript unredacted: %q", texts["h1"])
	}
}

// The deferred close in the gate relies on close being idempotent and on a
// closed yield never re-locking (reviewer P1 3 on #6336).
func TestToolExecYieldCloseReleasesOnce(t *testing.T) {
	var mu sync.Mutex
	y := newToolExecYield(&mu)
	y.acquire()
	if mu.TryLock() {
		t.Fatal("acquire must hold the target")
	}
	y.close()
	y.close() // the deferred second call
	if !mu.TryLock() {
		t.Fatal("close must release the target exactly once")
	}
	mu.Unlock()
	y.reacquire()
	if !mu.TryLock() {
		t.Fatal("reacquire after close must not lock the target")
	}
	mu.Unlock()
}

// Identical read-only calls of one batch execute once; the twin reuses the
// first result (#in-turn dedup under concurrency). Pinned at the batch level
// so the streaming pre-execution cannot run the twin ahead of the plan.
func TestToolBatchDedupTwinReusesResult(t *testing.T) {
	reg := tool.NewRegistry()
	probe := &batchProbeTool{name: "read_file", sleep: 40 * time.Millisecond}
	if err := reg.Register(probe); err != nil {
		t.Fatalf("register: %v", err)
	}
	a := NewAgent(&mockProvider{}, reg, "", 4)
	var order []string
	toolCalls := []provider.ToolCallDelta{
		{ID: "d1", Name: "read_file", Arguments: json.RawMessage(`{"path":"/x"}`)},
		{ID: "d2", Name: "read_file", Arguments: json.RawMessage(`{"path":"/x"}`)},
	}
	action, err, _ := a.runToolBatch(context.Background(), func(ev provider.StreamEvent) {
		if ev.Type == provider.StreamEventToolResult {
			order = append(order, ev.Tool.ID)
		}
	}, a.contextManager.Messages(), toolCalls, 0, "", 0, "read twice", nil, nil, newRunStats("read twice"), &loopState{detectorContinueBudget: 2})
	if err != nil || action != chatTurnContinue {
		t.Fatalf("batch action=%v err=%v, want a clean continue", action, err)
	}
	if executed, _ := probe.counts(); executed != 1 {
		t.Fatalf("executed = %d, want the twin to reuse the first result", executed)
	}
	if len(order) != 2 || order[0] != "d1" || order[1] != "d2" {
		t.Fatalf("tool result events = %v, want both ids in call order", order)
	}
	if got := toolResultIDs(a.contextManager.Messages()); len(got) != 2 || got[0] != "d1" || got[1] != "d2" {
		t.Fatalf("tool_result ids = %v, want [d1 d2]", got)
	}
}
