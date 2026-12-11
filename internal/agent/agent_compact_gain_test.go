package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func newCompactGainAgent(t *testing.T) *Agent {
	t.Helper()
	a := NewAgent(&fakeModelProvider{name: "glm-4"}, tool.NewRegistry(), "sys", 3)
	a.ContextManager().SetContextWindow(100000)
	return a
}

// fillOversizedTurn seeds ~44K tokens of earlier turns and then one long turn
// (~67K tokens: a request plus 30 tool exchanges) - the shape a long agentic
// run has when auto-compact fires.
func fillOversizedTurn(a *Agent) {
	for i := 0; i < 10; i++ {
		a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock(strings.Repeat("e", 16000)),
		}})
		a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}})
	}
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("FINAL TASK: one long turn")}})
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("c%d", i)
		a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			{Type: "tool_use", ToolID: id, ToolName: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)},
		}})
		a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultBlock(id, strings.Repeat("r", 8000), false),
		}})
	}
}

func requireOverThreshold(t *testing.T, a *Agent) {
	t.Helper()
	cm := a.ContextManager()
	if tokens, threshold := cm.TokenCount(), cm.AutoCompactThreshold(); tokens < threshold {
		t.Fatalf("test needs the context over the threshold: %d < %d", tokens, threshold)
	}
}

// The whole auto-compact path on a long turn: the background precompact
// summarizes the snapshot, the next run boundary applies it, and the live
// context must land far below the threshold. It used to stay where it was,
// because the turn was kept verbatim as one group.
func TestPreCompactOversizedTurnLandsBelowThreshold(t *testing.T) {
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{Message: provider.Message{
			Role:    "assistant",
			Content: []provider.ContentBlock{provider.TextBlock("compressed summary")},
		}},
		streamEvents: [][]provider.StreamEvent{streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
			Role:    "assistant",
			Content: []provider.ContentBlock{provider.TextBlock("done")},
		}})},
	}
	a := NewAgent(mp, tool.NewRegistry(), "", 1)
	defer a.Close()
	cm := a.ContextManager()
	cm.SetContextWindow(100000)
	fillOversizedTurn(a)
	requireOverThreshold(t, a)
	before, threshold := cm.TokenCount(), cm.AutoCompactThreshold()

	a.StartPreCompact()
	waitForPrecompactDone(t, a)
	if got := cm.TokenCount(); got != before {
		t.Fatalf("the background precompact must not touch the live context before a run boundary: %d -> %d", before, got)
	}

	var events []provider.StreamEvent
	if err := a.RunStream(context.Background(), "continue", func(e provider.StreamEvent) { events = append(events, e) }); err != nil {
		t.Fatalf("RunStream failed: %v", err)
	}

	after := cm.TokenCount()
	if after >= threshold {
		t.Fatalf("auto-compact left the context over the threshold: %d -> %d (threshold %d)", before, after, threshold)
	}
	if after*2 >= before {
		t.Fatalf("auto-compact must remove at least half of the context: %d -> %d", before, after)
	}
	joined := ""
	for _, e := range events {
		joined += e.Text
	}
	if !strings.Contains(joined, "[Auto-compressing context... done (") {
		t.Fatalf("expected the compaction to be announced as done, got %q", joined)
	}

	msgs := cm.Messages()
	k := 1
	for k < len(msgs) && msgs[k].Role == "system" {
		k++
	}
	if msgs[k].Role != "user" || !strings.Contains(msgs[k].Content[0].Text, "FINAL TASK") {
		t.Fatalf("first non-system message after the summary must be the verbatim request, got role=%s", msgs[k].Role)
	}
	if !messagesContainText(msgs[k:], "continue") {
		t.Fatal("the message sent after the compaction must follow the retained tail")
	}
}

// A long turn (one request plus hundreds of tool calls) is most of the context
// when auto-compact fires. It used to be kept whole, so the compaction could
// not shrink anything - now the start of that turn is summarizable and the
// background pre-compact must be scheduled for it.
func TestMaybeAutoCompactSchedulesForOversizedTurn(t *testing.T) {
	a := newCompactGainAgent(t)
	defer a.Close()
	fillOversizedTurn(a)
	requireOverThreshold(t, a)

	var warned bool
	if err := a.maybeAutoCompact(context.Background(), func(provider.StreamEvent) {}, &warned); err != nil {
		t.Fatalf("maybeAutoCompact: %v", err)
	}
	if !a.PreCompactStatus().Running {
		t.Fatal("the background pre-compact must be scheduled: the start of the oversized turn is summarizable")
	}
	a.CancelPreCompact()
}

// Above the threshold is not enough: when the verbatim tail is the whole
// context there is nothing to summarize, and the pass must not announce a
// compaction (nor burn a summarization request every cooldown) for it.
func TestMaybeAutoCompactSkipsWhenNothingToSummarize(t *testing.T) {
	a := newCompactGainAgent(t)
	defer a.Close()
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("first request")}})
	a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}})
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("FINAL TASK")}})
	a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{
		{Type: "tool_use", ToolID: "c1", ToolName: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)},
	}})
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{
		provider.ToolResultBlock("c1", strings.Repeat("r", 400000), false),
	}})
	requireOverThreshold(t, a)

	var events []provider.StreamEvent
	var warned bool
	if err := a.maybeAutoCompact(context.Background(), func(e provider.StreamEvent) { events = append(events, e) }, &warned); err != nil {
		t.Fatalf("maybeAutoCompact: %v", err)
	}
	if a.PreCompactStatus().Running {
		t.Fatal("no pre-compact may be scheduled when compaction cannot shrink the context")
	}
	if len(events) != 0 {
		t.Fatalf("no compaction may be announced when it cannot shrink the context, got %v", events)
	}
}
