package tui2

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/go-opentui/opentui"
)

// S1#39 / S6#46: a running tool row shows the output streamed so far - the
// last line as a preview in the collapsed row, the tail in the expanded
// body instead of the waiting placeholder - and the final result replaces it.
func TestToolProgressStreamsIntoRunningRow(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	release := make(chan struct{})
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallChunk,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100"}`)},
		})
		select {
		case <-release:
		case <-ctx.Done():
		}
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
			Result: "done\n",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "tool-progress", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitForUI(t, app, "running tool row", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" && e.Tool.Running {
				return true
			}
		}
		return false
	})

	// Streamed output from the tool goroutine (any thread is allowed).
	go sh.ToolProgress("t1", "bash", "step 1\nstep 2\n")
	text := waitText(t, app, sim, "step 2")
	if !strings.Contains(text, "\u25b8 step 2") {
		t.Fatalf("the collapsed running row must preview the last streamed line:\n%s", text)
	}
	stored := uiEval(t, app, func() string {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool.Output
			}
		}
		return ""
	})
	if stored != "step 1\nstep 2\n" {
		t.Fatalf("stored output = %q", stored)
	}

	// Expanded: the tail shows instead of the waiting placeholder.
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				e.Tool.Expanded = true
				sh.refreshEntry(e)
			}
		}
		return true
	})
	expanded := waitText(t, app, sim, "step 1")
	if strings.Contains(expanded, "waiting for result") {
		t.Fatalf("the expanded running row must show the streamed tail, not the waiting placeholder:\n%s", expanded)
	}

	// The result replaces the streamed tail once the call finishes.
	go func() { sh.ToolProgress("t1", "bash", "step 1\nstep 2\nstep 3\n") }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	waitText(t, app, sim, "done")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	final := uiEval(t, app, func() string {
		var out string
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				out = e.Tool.Result
				if e.Tool.Running {
					out += " (still running)"
				}
			}
		}
		return out
	})
	if final != "done\n" {
		t.Fatalf("final tool state = %q", final)
	}
	// Progress arriving after the row finished is ignored (no revival).
	sh.ToolProgress("t1", "bash", "late\n")
	waitForUI(t, app, "nothing revives", func() bool { return true })
	if got := uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool.Running || e.Tool.Result != "done\n"
			}
		}
		return false
	}); got {
		t.Fatalf("a late progress update must not change a finished row")
	}
	// ...nor its stored tail (the ApplyToolProgress !Running guard)...
	if got := uiEval(t, app, func() string {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool.Output
			}
		}
		return ""
	}); strings.Contains(got, "late") {
		t.Fatalf("a late progress update must not overwrite a finished row's stored tail, got %q", got)
	}
	// ...and the expanded finished row shows the result, never the stale tail.
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				e.Tool.Expanded = true
				sh.refreshEntry(e)
			}
		}
		return true
	})
	finished := waitText(t, app, sim, "done")
	if strings.Contains(finished, "step 3") || strings.Contains(finished, "late") {
		t.Fatalf("the expanded finished row must show the result instead of the streamed tail:\n%s", finished)
	}
	// A finished row with no result must fall back to the "no output" item,
	// never to its stale streamed tail (review mutation M3).
	item := sh.toolBodyEmptyItem(&ToolState{Output: "step 3\n", Running: false})
	if item.text != sh.trUI("no output") {
		t.Fatalf("finished row empty body = %q, want the no-output item", item.text)
	}
}

// S1#49 / S6#45: verification leaves a progress row and an evidence row;
// a failure appends the (truncated) command output.
func TestVerifyProgressAndResultRows(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "verify-rows", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.VerifyProgress("Running verification\u2026")
	sh.VerifyResult(agent.VerifyResult{Passed: false, Command: "go test ./...", Output: strings.Repeat("x", 600)})
	waitText(t, app, sim, "Verification failed")
	rows := uiEval(t, app, func() []string {
		var out []string
		for _, e := range sh.entries {
			if (e.Kind == EntrySystem || e.Kind == EntryError) && e.Text != "" {
				out = append(out, e.Text)
			}
		}
		return out
	})
	joined := strings.Join(rows, "\n")
	for _, want := range []string{"Running verification\u2026", "\u274c [Verification failed: `go test ./...`]", util.Truncate(strings.Repeat("x", 600), 500)} {
		if !strings.Contains(joined, want) {
			t.Fatalf("verification rows must contain %q, got:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, strings.Repeat("x", 498)) {
		t.Fatalf("the failed command output must be truncated to 500 chars")
	}

	sh.VerifyResult(agent.VerifyResult{Passed: true, Command: "go vet ./..."})
	waitText(t, app, sim, "Verification passed")
}

func TestToolOutputHelpers(t *testing.T) {
	if got := toolOutputPreview("a\n\n  b  \n\n"); got != "b" {
		t.Fatalf("preview = %q, want the last non-empty trimmed line", got)
	}
	if got := toolOutputPreview(strings.Repeat("r", 70)); got != strings.Repeat("r", 60)+"\u2026" {
		t.Fatalf("long preview must be cut to 60 runes with an ellipsis, got %d runes", len([]rune(got)))
	}
	if got := toolOutputPreview("\n \n"); got != "" {
		t.Fatalf("blank output must preview nothing, got %q", got)
	}
	if got := toolOutputTail(strings.Repeat("y", maxToolOutput+10)); len(got) != maxToolOutput {
		t.Fatalf("tail must cap at %d bytes, got %d", maxToolOutput, len(got))
	}
	// A multi-byte tail starts on a rune boundary (review note: the byte cut
	// used to open a CJK tail with half a rune).
	cjk := strings.Repeat("中", maxToolOutput/3+4)
	tail := toolOutputTail(cjk)
	if !utf8.ValidString(tail) || len(tail)%3 != 0 || !strings.HasSuffix(cjk, tail) {
		t.Fatalf("cjk tail must start on a rune boundary and keep the end of the output: valid=%v len=%d", utf8.ValidString(tail), len(tail))
	}
}
