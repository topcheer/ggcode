package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func newValidationAgent() *Agent {
	return NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
}

func TestEnsureMessagesSendableReordersInBatchGuidance(t *testing.T) {
	a := newValidationAgent()

	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("do the task")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t1", "read_file", []byte(`{"path":"a.go"}`)),
		}},

		{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock("[Reversibility] think twice before this destructive action"),
		}},
		{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultNamedBlock("t1", "read_file", "file contents", false),
		}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}},
	}

	out := a.ensureMessagesSendable(msgs)

	if len(out) != 4 {
		t.Fatalf("expected 4 messages after repair, got %d: %#v", len(out), out)
	}

	if out[1].Role != "assistant" || len(out[1].Content) != 1 || out[1].Content[0].Type != "tool_use" {
		t.Fatalf("out[1] should be the assistant tool_use message, got %#v", out[1])
	}
	if out[2].Role != "user" || len(out[2].Content) == 0 || out[2].Content[0].Type != "tool_result" || out[2].Content[0].ToolID != "t1" {
		t.Fatalf("out[2] must start with the tool_result for t1, got %#v", out[2])
	}

	if len(out[2].Content) != 2 || out[2].Content[1].Type != "text" ||
		!strings.Contains(out[2].Content[1].Text, "[Reversibility]") {
		t.Fatalf("guidance text must follow the tool_result block in out[2], got %#v", out[2])
	}
	if out[3].Role != "assistant" || !strings.Contains(out[3].Content[0].Text, "done") {
		t.Fatalf("out[3] should be the final assistant message, got %#v", out[3])
	}
}

func TestEnsureMessagesSendableFlushesGuidanceWhenNeverClosed(t *testing.T) {
	a := newValidationAgent()

	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hi")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t1", "read_file", []byte(`{"path":"a.go"}`)),
		}},

		{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock("[Scope Narrow] you dropped a requirement"),
		}},
	}

	out := a.ensureMessagesSendable(msgs)

	if len(out) != 3 {
		t.Fatalf("expected 3 messages, got %d: %#v", len(out), out)
	}
	last := out[len(out)-1]
	if last.Role != "user" || len(last.Content) != 2 ||
		last.Content[0].Type != "tool_result" || last.Content[0].ToolID != "t1" ||
		last.Content[1].Type != "text" || !strings.Contains(last.Content[1].Text, "[Scope Narrow]") {
		t.Fatalf("deferred guidance must be flushed after synthetic tool_results, got %#v", last)
	}
}

func TestEnsureMessagesSendableKeepsCleanSequenceUnchanged(t *testing.T) {
	a := newValidationAgent()

	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hi")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t1", "read_file", []byte(`{"path":"a.go"}`)),
		}},
		{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultNamedBlock("t1", "read_file", "contents", false),
		}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}},
	}

	out := a.ensureMessagesSendable(msgs)

	if len(out) != len(msgs) {
		t.Fatalf("clean sequence must pass through unchanged, got %d messages: %#v", len(out), out)
	}
	for i := range out {
		if out[i].Role != msgs[i].Role || len(out[i].Content) != len(msgs[i].Content) {
			t.Fatalf("message %d mutated: %#v vs %#v", i, out[i], msgs[i])
		}
	}
}

func TestTokenWasteBudgetOriginalLenDrivesMetering(t *testing.T) {
	s := newTokenWasteBudgetState()

	polluted := strings.Repeat("x", 100)
	s.recordToolResultLen("read_file", polluted, 10, false, false, nil)

	if len(s.entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(s.entries))
	}
	want := estimateTokensLen(polluted, 10)
	if s.entries[0].tokens != want {
		t.Fatalf("metering must use originalLen: want %d tokens, got %d", want, s.entries[0].tokens)
	}
	if want >= estimateTokensLen(polluted, 100) {
		t.Fatalf("sanity: originalLen-derived tokens (%d) should be smaller than polluted (%d)",
			want, estimateTokensLen(polluted, 100))
	}
	if s.entries[0].category != wasteNone {
		t.Fatalf("substantive non-error result must be productive, got %v", s.entries[0].category)
	}
}

func TestSyncVerifyAndGateReturnContract(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)

	shouldContinue, passed := a.syncVerifyAndGate(context.Background(), &RunStats{}, 0)
	if shouldContinue {
		t.Fatal("expected shouldContinue=false when verification cannot run")
	}
	if passed {
		t.Fatal("expected passed=false when verification cannot run (not a pass)")
	}
}
