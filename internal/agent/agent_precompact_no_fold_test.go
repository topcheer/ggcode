package agent

import (
	"encoding/json"
	"strings"
	"testing"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// foldableWindow seeds a conversation that the removed pre-compact pass would
// have folded: a file read superseded by a later read of the same file, a
// command run twice, and a long reasoning block from an earlier assistant
// turn. Every output is well over the old 200-char fold threshold.
func foldableWindow(a *Agent, t *testing.T) {
	t.Helper()
	large := strings.Repeat("x", 400)
	use := func(id, name, input string) {
		a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{
			Type: "tool_use", ToolID: id, ToolName: name, Input: json.RawMessage(input),
		}}})
	}
	result := func(id string) {
		a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultBlock(id, large, false),
		}})
	}
	use("t1", "read_file", `{"path":"a.go"}`)
	result("t1")
	use("t2", "read_file", `{"path":"a.go"}`)
	result("t2")
	use("c1", "run_command", `{"command":"make test"}`)
	result("c1")
	use("c2", "run_command", `{"command":"make test"}`)
	result("c2")
	a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{
		Type: "text", Text: "thinking it through", ReasoningContent: large,
	}}})
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("go on")}})
	a.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}})
	a.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("continue")}})
}

func liveState(t *testing.T, a *Agent) (string, int, int) {
	t.Helper()
	raw, err := json.Marshal(a.ContextManager().Messages())
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	archive := -1
	if m, ok := a.ContextManager().(*ctxpkg.Manager); ok {
		archive = m.CompactedArchiveSize()
	}
	return string(raw), a.ContextManager().TokenCount(), archive
}

// The pre-compact pass must leave the live context alone. It used to fold the
// window above in place before deciding whether the LLM summary was needed;
// each fold moved the prompt prefix and made the next request a full-price
// cache miss, and because the context grew straight back over the threshold it
// repeated on every turn near the limit.
func TestPreCompactDoesNotFoldLiveContext(t *testing.T) {
	mp := newBlockingSummaryProvider()
	a := NewAgent(mp, tool.NewRegistry(), "", 1)
	defer a.Close()
	a.ContextManager().SetContextWindow(80)
	foldableWindow(a, t)

	before, tokensBefore, archiveBefore := liveState(t, a)
	if a.ContextManager().AutoCompactThreshold() <= 0 {
		t.Fatal("test needs a positive auto-compact threshold")
	}

	a.StartPreCompact()

	after, tokensAfter, archiveAfter := liveState(t, a)
	if after != before {
		t.Fatal("StartPreCompact rewrote the live context instead of leaving it to the LLM summary")
	}
	if tokensAfter != tokensBefore {
		t.Fatalf("StartPreCompact changed the token count: before=%d after=%d", tokensBefore, tokensAfter)
	}
	if archiveAfter != archiveBefore {
		t.Fatalf("StartPreCompact archived tool output: before=%d after=%d", archiveBefore, archiveAfter)
	}
	if a.PreCompactStatus().Running != true {
		t.Fatal("expected the background LLM summary to be scheduled for an over-threshold context")
	}
}

// Same contract for the manual request: below the threshold it reports the
// state and touches nothing (it used to drop superseded reads on the way).
func TestRequestAutoCompactDoesNotFoldLiveContext(t *testing.T) {
	a := newCompactTestAgent(t)
	a.SetContextManager(ctxpkg.NewManager(200000))
	foldableWindow(a, t)

	before, tokensBefore, archiveBefore := liveState(t, a)
	got := a.RequestAutoCompact("")

	after, tokensAfter, archiveAfter := liveState(t, a)
	if after != before {
		t.Fatalf("RequestAutoCompact rewrote the live context: %q", got)
	}
	if tokensAfter != tokensBefore || archiveAfter != archiveBefore {
		t.Fatalf("RequestAutoCompact changed the context: tokens %d -> %d, archive %d -> %d",
			tokensBefore, tokensAfter, archiveBefore, archiveAfter)
	}
	if strings.Contains(got, "Mechanical reclaim") {
		t.Fatalf("status must not advertise a mechanical reclaim: %q", got)
	}
	if !strings.Contains(got, "below the auto-compact threshold") {
		t.Fatalf("expected below-threshold status, got: %q", got)
	}
}
