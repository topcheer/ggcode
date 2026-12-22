package agent

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

// withToolProgress installs the text window callback and, only when the
// consumer wants it, the cumulative line-count callback - both pinned to the
// call's id - and leaves a context that already carries a source alone.
func TestWithToolProgressInstallsLinesCallbackPinnedToCall(t *testing.T) {
	a := &Agent{}
	var texts []string
	a.onToolProgress = func(id, _, out string) { texts = append(texts, id+":"+out) }

	ctx := a.withToolProgress(context.Background(), "call-1")
	if ctx.Value(tool.ToolProgressKey{}) == nil {
		t.Fatal("the text callback must be installed")
	}
	if ctx.Value(tool.ToolProgressLinesKey{}) != nil {
		t.Fatal("no line-count consumer: no line-count key")
	}

	var gotLines []string
	var gotCounts []int
	a.onToolProgressLines = func(id string, n int) {
		gotLines = append(gotLines, id)
		gotCounts = append(gotCounts, n)
	}
	ctx = a.withToolProgress(context.Background(), "call-1")
	lines, _ := ctx.Value(tool.ToolProgressLinesKey{}).(tool.ToolProgressLinesFunc)
	if lines == nil {
		t.Fatal("the line-count callback must be installed when set")
	}
	lines("", 42)
	text, _ := ctx.Value(tool.ToolProgressKey{}).(tool.ToolProgressFunc)
	// midToolInterruptCheckpoint on a zero agent is a no-op; only the id pin matters here.
	text("", "run_command", "[...] x")
	if len(gotLines) != 1 || gotLines[0] != "call-1" || gotCounts[0] != 42 {
		t.Fatalf("line count must carry the call id: %v %v", gotLines, gotCounts)
	}
	if len(texts) != 1 || texts[0] != "call-1:[...] x" {
		t.Fatalf("text window must carry the call id: %v", texts)
	}

	// A context that already carries a source keeps it (the first installer wins).
	nested := a.withToolProgress(ctx, "call-2")
	nestedLines, _ := nested.Value(tool.ToolProgressLinesKey{}).(tool.ToolProgressLinesFunc)
	nestedLines("", 7)
	if gotLines[len(gotLines)-1] != "call-1" {
		t.Fatalf("an existing source must be left alone, got id %q", gotLines[len(gotLines)-1])
	}

	// No text consumer at all: nothing installed.
	a.onToolProgress = nil
	if fresh := a.withToolProgress(context.Background(), "call-3"); fresh.Value(tool.ToolProgressKey{}) != nil || fresh.Value(tool.ToolProgressLinesKey{}) != nil {
		t.Fatal("without a text consumer nothing is installed")
	}
}
