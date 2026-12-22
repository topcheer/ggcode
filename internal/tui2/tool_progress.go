package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/util"
)

// ToolProgress feeds the partial output of a running tool into its row
// (tui2-retirement S1#39 / S6#46, legacy parity for the agent's
// SetToolProgressCallback). Safe from any goroutine: the row update runs on
// the UI thread.
func (s *Shell) ToolProgress(toolID, toolName, output string) {
	if s == nil || toolID == "" {
		return
	}
	s.Post(func() { s.ApplyToolProgress(toolID, toolName, output, 0) })
}

// ApplyToolProgress is the UI-thread half of ToolProgress (callers already
// on the UI thread, e.g. a coalesced batch): the running row with that call
// id gets the streamed tail. Unknown ids (a call this shell
// never rendered, a restored session) are ignored, like the legacy TUI.
//
// lines is the producer's cumulative output line count when it reports one
// (tool.ToolProgressLinesFunc: run_command and wait_command, whose payload is
// a 5-line window); 0 means the payload is all there is and the row counts
// its newlines. An empty output updates only the count.
func (s *Shell) ApplyToolProgress(toolID, toolName, output string, lines int) {
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind != EntryTool || e.Tool.ID != toolID {
			continue
		}
		if !e.Tool.Running {
			return
		}
		// The row keeps the capped tail; the line count is cumulative on the
		// whole stream so a paused row's "+N lines" sign survives the cap and
		// the window.
		if output != "" {
			e.Tool.Output = toolOutputTail(output)
			if lines <= 0 {
				e.Tool.OutputLines = strings.Count(output, "\n")
			}
		}
		if lines > 0 {
			e.Tool.OutputLines = lines
		}
		s.refreshEntry(e)
		s.refreshToolOutputPanel()
		return
	}
}

// VerifyProgress shows the verification pipeline's progress line as a system
// row (legacy parity: "Running verification...").
func (s *Shell) VerifyProgress(text string) {
	if s == nil || strings.TrimSpace(text) == "" {
		return
	}
	s.Post(func() {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: text, Done: true}, true)
	})
}

// VerifyResult shows the verification verdict as evidence rows: the legacy
// "✅ [Verification passed: `cmd`]" / "❌ [Verification failed: `cmd`]" line
// plus, on failure, the command output (truncated).
func (s *Shell) VerifyResult(result agent.VerifyResult) {
	if s == nil {
		return
	}
	s.Post(func() {
		cmd := strings.TrimSpace(result.Command)
		if result.Passed {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("\u2705 [Verification passed: `%s`]", cmd), Done: true}, true)
			return
		}
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf("\u274c [Verification failed: `%s`]", cmd), Done: true}, true)
		if output := strings.TrimSpace(result.Output); output != "" {
			if len([]rune(output)) > 500 {
				output = util.Truncate(output, 500)
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: output, Done: true}, true)
		}
	})
}
