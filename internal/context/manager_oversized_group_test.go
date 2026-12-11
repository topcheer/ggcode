package context

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// addToolTurn appends one interaction group: a user request followed by
// exchanges read_file exchanges (one call, one result) of roughly
// tokensPerExchange tokens each.
func addToolTurn(cm *Manager, request string, exchanges, tokensPerExchange int) {
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock(request)}})
	for i := 0; i < exchanges; i++ {
		id := fmt.Sprintf("call-%d", i)
		cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{
			Type: "tool_use", ToolID: id, ToolName: "read_file", Input: json.RawMessage(`{"path":"a.go"}`),
		}}})
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultBlock(id, strings.Repeat("r", tokensPerExchange*4), false),
		}})
	}
}

// addTextTurns appends n short interaction groups of roughly tokensPerTurn
// tokens each.
func addTextTurns(cm *Manager, n, tokensPerTurn int) {
	for i := 0; i < n; i++ {
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock(fmt.Sprintf("turn-%d %s", i, strings.Repeat("e", tokensPerTurn*4))),
		}})
		cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}})
	}
}

// assertToolPairsClosed fails when a message list holds a tool call whose
// result is not in the same list, or a result whose call is not.
func assertToolPairsClosed(t *testing.T, msgs []provider.Message) {
	t.Helper()
	calls, results := map[string]bool{}, map[string]bool{}
	for _, msg := range msgs {
		for _, b := range msg.Content {
			switch b.Type {
			case "tool_use":
				calls[b.ToolID] = true
			case "tool_result":
				results[b.ToolID] = true
			}
		}
	}
	for id := range calls {
		if !results[id] {
			t.Fatalf("tool call %q has no result in the same message list", id)
		}
	}
	for id := range results {
		if !calls[id] {
			t.Fatalf("tool result %q has no call in the same message list", id)
		}
	}
}

func textOf(msg provider.Message) string {
	if len(msg.Content) == 0 {
		return ""
	}
	return msg.Content[0].Text
}

// One long turn is one interaction group. Keeping it whole made compaction a
// no-op whenever the turn was most of the context: only the already tiny part
// in front of it could be summarized.
func TestBuildSummaryPlan_BoundsOversizedLastGroup(t *testing.T) {
	cm := NewManager(100000) // recent budget: 15% = 15,000 tokens
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
	addTextTurns(cm, 10, 4000) // ~44K tokens before the turn, so the half-of-conversation cap stays above the 15K budget
	addToolTurn(cm, "FINAL VERBATIM TASK: fix the flaky login test", 30, 2000)
	newestGroupTokens := estimateMessagesTokens(cm.Messages()[21:])
	if newestGroupTokens <= 15000 {
		t.Fatalf("test needs an oversized newest group, got ~%d tokens", newestGroupTokens)
	}

	plan, ok := cm.buildSummaryPlan()
	if !ok {
		t.Fatal("buildSummaryPlan returned ok=false")
	}

	// The request itself stays verbatim, in front of the retained tail.
	if len(plan.recentMsgs) < 2 || plan.recentMsgs[0].Role != "user" || !strings.Contains(textOf(plan.recentMsgs[0]), "FINAL VERBATIM TASK") {
		t.Fatalf("recentMsgs must start with the verbatim request, got %v", plan.recentMsgs)
	}
	if plan.recentMsgs[1].Role != "assistant" {
		t.Fatalf("retained tail must start at an assistant message, got %s", plan.recentMsgs[1].Role)
	}

	// The tail is bounded by the budget and actually uses it.
	recentTokens := estimateMessagesTokens(plan.recentMsgs)
	if recentTokens > 15000 {
		t.Fatalf("verbatim tail is ~%d tokens, over the 15000 budget", recentTokens)
	}
	if recentTokens < 12000 {
		t.Fatalf("verbatim tail is only ~%d tokens: the budget is not being used", recentTokens)
	}

	// The start of the same turn goes to the summary, ending on a tool result.
	tailExchanges := (len(plan.recentMsgs) - 1) / 2
	if tailExchanges < 5 || tailExchanges >= 30 {
		t.Fatalf("expected the turn to be cut inside it, got %d of 30 exchanges kept", tailExchanges)
	}
	if want := 20 + 2*(30-tailExchanges); len(plan.oldMsgs) != want {
		t.Fatalf("expected the 20 earlier messages + %d summarized messages of the turn, got %d", 2*(30-tailExchanges), len(plan.oldMsgs))
	}
	lastOld := plan.oldMsgs[len(plan.oldMsgs)-1]
	if !isToolResultCarrier(lastOld) || lastOld.Content[0].ToolID != fmt.Sprintf("call-%d", 30-tailExchanges-1) {
		t.Fatalf("the summarized part of the turn must end on the last complete exchange, got role=%s", lastOld.Role)
	}

	assertToolPairsClosed(t, plan.oldMsgs)
	assertToolPairsClosed(t, plan.recentMsgs)
}

// Everything the plan keeps must survive Summarize unchanged, right after the
// summary, and the result has to be far below where it started.
func TestSummarize_OversizedLastTurnShrinksContext(t *testing.T) {
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
	addTextTurns(cm, 10, 4000)
	addToolTurn(cm, "FINAL VERBATIM TASK: fix the flaky login test", 30, 2000)
	before := cm.TokenCount()

	if err := cm.Summarize(context.Background(), &mockProvider{}); err != nil {
		t.Fatalf("summarize failed: %v", err)
	}

	msgs := cm.Messages()
	after := cm.TokenCount()
	if msgs[0].Role != "system" {
		t.Fatalf("first message must stay the system prompt, got %s", msgs[0].Role)
	}
	if !containsSummaryMarker(msgs[1]) {
		t.Fatal("second message must be the summary")
	}
	// Right after the summary block(s): the request itself, verbatim.
	k := 2
	for k < len(msgs) && msgs[k].Role == "system" {
		k++
	}
	if msgs[k].Role != "user" || !strings.Contains(textOf(msgs[k]), "FINAL VERBATIM TASK") {
		t.Fatalf("first non-system message after the summary must be the verbatim request, got role=%s text=%q", msgs[k].Role, textOf(msgs[k]))
	}
	last := msgs[len(msgs)-1]
	if len(last.Content) == 0 || last.Content[0].Type != "tool_result" || !strings.HasPrefix(last.Content[0].Output, strings.Repeat("r", 100)) {
		t.Fatalf("the newest tool result must be kept verbatim, got %v", last)
	}
	if messageContainsTextInList(msgs[k:], "turn-") {
		t.Fatal("no summarized turn may reappear in the verbatim tail")
	}
	assertToolPairsClosed(t, msgs)
	if after*2 >= before {
		t.Fatalf("compaction must remove at least half of the context: %d -> %d", before, after)
	}
}

// The budget is a cap over several turns, not only over the newest one: the
// tail is "summary plus the last few turns", as long as those turns fit.
func TestBuildSummaryPlan_KeepsSeveralTurnsWithinBudget(t *testing.T) {
	t.Run("window budget", func(t *testing.T) {
		cm := NewManager(100000) // 15% = 15,000 tokens; half of the ~60k conversation is above it
		cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
		addTextTurns(cm, 60, 1000)

		plan, ok := cm.buildSummaryPlan()
		if !ok {
			t.Fatal("buildSummaryPlan returned ok=false")
		}
		recentTokens := estimateMessagesTokens(plan.recentMsgs)
		if recentTokens > 15000 {
			t.Fatalf("verbatim tail is ~%d tokens, over the 15000 budget", recentTokens)
		}
		if budget := min(15000, conversationTokens(t, cm)/2); recentTokens <= budget-2*turnTokens(plan) {
			t.Fatalf("verbatim tail is only ~%d tokens with a %d budget: older turns that fit must be kept", recentTokens, budget)
		}
		assertTailIsWholeTurns(t, plan, 60)
	})

	t.Run("half of the conversation", func(t *testing.T) {
		cm := NewManager(100000)
		cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
		addTextTurns(cm, 25, 1000) // well under 2x the 15k window budget

		plan, ok := cm.buildSummaryPlan()
		if !ok {
			t.Fatal("buildSummaryPlan returned ok=false")
		}
		recentTokens := estimateMessagesTokens(plan.recentMsgs)
		half := conversationTokens(t, cm) / 2
		if half >= 15000 {
			t.Fatalf("test needs half of the conversation (%d) below the window budget", half)
		}
		if recentTokens > half {
			t.Fatalf("verbatim tail is ~%d tokens: a compaction may not keep half of the conversation", recentTokens)
		}
		if recentTokens <= half-2*turnTokens(plan) {
			t.Fatalf("verbatim tail is only ~%d tokens with a %d budget: the tail should use half of the conversation", recentTokens, half)
		}
		assertTailIsWholeTurns(t, plan, 25)
	})
}

func conversationTokens(t *testing.T, cm *Manager) int {
	t.Helper()
	msgs := cm.Messages()
	return estimateMessagesTokens(msgs[1:]) // everything but the system prompt
}

// turnTokens is the average size of one retained interaction group.
func turnTokens(plan summaryPlan) int {
	return estimateMessagesTokens(plan.recentMsgs) / (len(plan.recentMsgs) / 2)
}

// assertTailIsWholeTurns checks that the verbatim tail is the contiguous
// suffix of the n text turns added by addTextTurns, newest last.
func assertTailIsWholeTurns(t *testing.T, plan summaryPlan, n int) {
	t.Helper()
	if len(plan.oldMsgs) == 0 || len(plan.recentMsgs) == 0 || len(plan.recentMsgs)%2 != 0 {
		t.Fatalf("plan must summarize something and keep whole turns: old=%d recent=%d", len(plan.oldMsgs), len(plan.recentMsgs))
	}
	first := n - len(plan.recentMsgs)/2
	for i, msg := range plan.recentMsgs {
		want := fmt.Sprintf("turn-%d ", first+i/2)
		if i%2 == 1 {
			want = "done"
		}
		if !strings.Contains(textOf(msg), want) {
			t.Fatalf("recent[%d] = %s %q, want %q", i, msg.Role, textOf(msg), want)
		}
	}
}

// A context that is one interaction group is still summarized as a whole.
func TestBuildSummaryPlan_SingleGroupSummarizedWhole(t *testing.T) {
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
	addToolTurn(cm, "only task", 30, 2000)

	plan, ok := cm.buildSummaryPlan()
	if !ok || plan.recentMsgs != nil {
		t.Fatalf("a single group must be summarized whole: ok=%t recent=%d", ok, len(plan.recentMsgs))
	}
	if !plan.hasSystem || len(plan.oldMsgs) != 61 {
		t.Fatalf("expected system + 61 summarized messages, got hasSystem=%t old=%d", plan.hasSystem, len(plan.oldMsgs))
	}
}

// With no structurally valid cut inside the oversized group it is kept whole,
// as before: the newest request is never summarized away (issue #324).
func TestBuildSummaryPlan_UncuttableOversizedGroupKeptWhole(t *testing.T) {
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
	addTextTurns(cm, 10, 4000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
		provider.TextBlock("FINAL VERBATIM TASK: " + strings.Repeat("q", 80000)),
	}})

	plan, ok := cm.buildSummaryPlan()
	if !ok {
		t.Fatal("buildSummaryPlan returned ok=false")
	}
	if len(plan.recentMsgs) != 1 || plan.recentMsgs[0].Role != "user" || !strings.Contains(textOf(plan.recentMsgs[0]), "FINAL VERBATIM TASK") {
		t.Fatalf("the oversized single-message group must be kept whole, got %v", plan.recentMsgs)
	}
	if len(plan.oldMsgs) != 20 {
		t.Fatalf("the earlier turns must still be summarized, got %d old msgs", len(plan.oldMsgs))
	}
}

// A cut must never land between a tool call and its result. With two calls per
// round the tail can only start at an assistant message that opens a round,
// so it always holds whole exchanges and both sides keep closed tool pairs.
func TestBuildSummaryPlan_TailStartsWhereNoToolCallIsPending(t *testing.T) {
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
	addTextTurns(cm, 10, 4000)
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("FINAL TASK: two calls per round")}})
	for i := 0; i < 20; i++ {
		a, b := fmt.Sprintf("a-%d", i), fmt.Sprintf("b-%d", i)
		cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			{Type: "tool_use", ToolID: a, ToolName: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)},
			{Type: "tool_use", ToolID: b, ToolName: "read_file", Input: json.RawMessage(`{"path":"b.go"}`)},
			provider.TextBlock(strings.Repeat("n", 6000)),
		}})
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultBlock(a, strings.Repeat("r", 2000), false),
			provider.ToolResultBlock(b, strings.Repeat("s", 2000), false),
		}})
	}

	plan, ok := cm.buildSummaryPlan()
	if !ok {
		t.Fatal("buildSummaryPlan returned ok=false")
	}
	if len(plan.recentMsgs) < 3 || plan.recentMsgs[0].Role != "user" || plan.recentMsgs[1].Role != "assistant" {
		t.Fatalf("expected request + assistant-led tail, got %v", plan.recentMsgs)
	}
	if recentTokens := estimateMessagesTokens(plan.recentMsgs); recentTokens > 15000 {
		t.Fatalf("verbatim tail is ~%d tokens, over the 15000 budget", recentTokens)
	}
	if len(plan.recentMsgs)%2 != 1 {
		t.Fatalf("tail must hold whole exchanges (assistant + results), got %d msgs", len(plan.recentMsgs))
	}
	assertToolPairsClosed(t, plan.oldMsgs)
	assertToolPairsClosed(t, plan.recentMsgs)
}

func TestCompactGain(t *testing.T) {
	t.Run("positive while there is a turn to summarize", func(t *testing.T) {
		cm := NewManager(100000)
		cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
		addTextTurns(cm, 10, 4000)
		addToolTurn(cm, "FINAL VERBATIM TASK: fix the flaky login test", 30, 2000)
		if gain := cm.CompactGain(); gain < 40000 {
			t.Fatalf("expected a large gain (earlier turns + start of the big turn), got %d", gain)
		}
	})

	t.Run("zero when the tail is the whole context", func(t *testing.T) {
		// One giant exchange that cannot be cut: everything outside the tail
		// is two tiny messages, less than the summary would cost.
		cm := NewManager(100000)
		cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
		addTextTurns(cm, 1, 100)
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("FINAL TASK")}})
		cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			{Type: "tool_use", ToolID: "c1", ToolName: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)},
		}})
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultBlock("c1", strings.Repeat("r", 400000), false),
		}})
		if cm.TokenCount() < cm.AutoCompactThreshold() {
			t.Fatalf("test needs the context over the threshold, got %d < %d", cm.TokenCount(), cm.AutoCompactThreshold())
		}
		if gain := cm.CompactGain(); gain > 0 {
			t.Fatalf("compaction cannot shrink this context, expected gain <= 0, got %d", gain)
		}
	})
}

// The background precompact path: the plan runs on a snapshot while the turn
// keeps going. The result must apply on top of the live context with the
// exchanges that arrived meanwhile appended after the retained tail.
func TestCompactSnapshot_OversizedTurnWithMessagesArrivingDuringCompaction(t *testing.T) {
	cm := NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("sys")}})
	addTextTurns(cm, 10, 4000)
	addToolTurn(cm, "FINAL TASK", 30, 2000)

	snapshot := cm.CompactSnapshot()
	result, err := snapshot.Compact(context.Background(), &mockProvider{})
	if err != nil {
		t.Fatalf("snapshot compaction failed: %v", err)
	}
	if !result.Changed {
		t.Fatal("snapshot compaction must change the context")
	}

	// Two more exchanges arrive while the summary is being generated.
	for i := 30; i < 32; i++ {
		id := fmt.Sprintf("call-%d", i)
		cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			{Type: "tool_use", ToolID: id, ToolName: "read_file", Input: json.RawMessage(`{"path":"late.go"}`)},
		}})
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultBlock(id, strings.Repeat("n", 8000), false),
		}})
	}
	before := cm.TokenCount()

	applied, after := cm.ApplyCompactResult(snapshot, result)
	if !applied {
		t.Fatalf("result must apply, reject reason %v", cm.LastCompactRejectReason())
	}
	if after*2 >= before {
		t.Fatalf("compaction must remove at least half of the context: %d -> %d", before, after)
	}

	msgs := cm.Messages()
	k := 1
	for k < len(msgs) && msgs[k].Role == "system" {
		k++
	}
	if msgs[k].Role != "user" || !strings.Contains(textOf(msgs[k]), "FINAL TASK") {
		t.Fatalf("first non-system message after the summary must be the verbatim request, got role=%s", msgs[k].Role)
	}
	// The late exchanges are the newest messages, after the retained tail.
	if len(msgs) < 5 || msgs[len(msgs)-4].Role != "assistant" || msgs[len(msgs)-4].Content[0].ToolID != "call-30" ||
		msgs[len(msgs)-2].Content[0].ToolID != "call-31" {
		t.Fatalf("the exchanges that arrived during compaction must be appended last, got %v", msgs[len(msgs)-4:])
	}
	assertToolPairsClosed(t, msgs)
}
