package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// findRunningTool locates the running tool entry matching a tool-call delta.
// It prefers an exact ID match, then falls back to the newest running entry
// with the same name (for providers that omit IDs on chunk/result events).
func (s *Shell) findRunningTool(tc provider.ToolCallDelta) *Entry {
	id := strings.TrimSpace(tc.ID)
	name := strings.TrimSpace(tc.Name)
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind != EntryTool || !e.Tool.Running {
			continue
		}
		if id != "" && e.Tool.ID == id {
			return e
		}
	}
	if id == "" {
		for i := len(s.entries) - 1; i >= 0; i-- {
			e := s.entries[i]
			if e.Kind != EntryTool || !e.Tool.Running {
				continue
			}
			if name == "" || e.Tool.Name == name {
				return e
			}
		}
	}
	return nil
}

// findFinishedTool returns the row a StreamEventToolFinished event parked for
// this call (returned, result pending) so the later ToolResult attaches in
// place instead of appending a second row. Only id-matched: a finished row is
// always preceded by a start event that carried the id.
func (s *Shell) findFinishedTool(tc provider.ToolCallDelta) *Entry {
	id := strings.TrimSpace(tc.ID)
	if id == "" {
		return nil
	}
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind == EntryTool && e.Tool.Finished && e.Tool.ID == id {
			return e
		}
	}
	return nil
}

// applyToolFinished parks a running tool row the moment its call returned
// (concurrent batches announce completions in completion order, long before
// the batch's results arrive in call order): the spinner stops, the duration
// freezes, the body says the result is pending. The processed result lands
// with applyToolResult, which attaches to the parked row.
func (s *Shell) applyToolFinished(tc provider.ToolCallDelta, isErr bool) {
	if hiddenAgentTool(tc.Name) {
		return
	}
	target := s.findRunningTool(tc)
	if target == nil {
		// No start event was ever seen: the result event renders the row.
		return
	}
	target.Tool.Running = false
	target.Tool.Finished = true
	target.Tool.IsError = isErr
	target.Tool.Paused = false
	target.Tool.PausedOutput = ""
	target.Tool.PausedLines = 0
	target.Tool.Duration = toolDurationSince(target.Tool.StartedAt, time.Now())
	s.refreshEntry(target)
	s.refreshToolOutputPanel()
}

// applyToolChunk renders a tool call as soon as its name/arguments stream in
// so long tool-call generation is visible before ToolCallDone arrives.
func (s *Shell) applyToolChunk(tc provider.ToolCallDelta) {
	if tc.ID == "" && tc.Name == "" && len(tc.Arguments) == 0 {
		return
	}
	if hiddenAgentTool(tc.Name) {
		s.skipHiddenAgentTool(tc, true)
		return
	}
	target := s.findRunningTool(tc)
	if target == nil {
		s.currentAssistant = nil
		// A tool call ends the thinking block; its duration freezes here.
		s.endReasoning(time.Now())
		target = s.appendEntry(&Entry{
			Kind: EntryTool,
			Tool: ToolState{
				ID:        tc.ID,
				Name:      tc.Name,
				Args:      string(tc.Arguments),
				Running:   true,
				StartedAt: time.Now(),
			},
		}, false)
	} else {
		if tc.ID != "" {
			target.Tool.ID = tc.ID
		}
		if tc.Name != "" {
			target.Tool.Name = tc.Name
		}
		if len(tc.Arguments) > 0 {
			target.Tool.Args = string(tc.Arguments)
		}
		if target.Tool.StartedAt.IsZero() {
			target.Tool.StartedAt = time.Now()
		}
		s.refreshEntry(target)
	}
	s.syncTodosFromTool(target.Tool.Name, target.Tool.Args)
	s.SetStatus("Preparing " + toolDisplayLabel(target.Tool.Name, target.Tool.Args) + "\u2026")
}

// applyToolCallDone finalizes the tool-call arguments; if a chunk entry exists
// it is updated in place (never duplicated), otherwise a new running row is
// appended.
func (s *Shell) applyToolCallDone(tc provider.ToolCallDelta) {
	if hiddenAgentTool(tc.Name) {
		s.skipHiddenAgentTool(tc, true)
		return
	}
	target := s.findRunningTool(tc)
	if target == nil {
		s.currentAssistant = nil
		// A tool call ends the thinking block; its duration freezes here.
		s.endReasoning(time.Now())
		target = s.appendEntry(&Entry{
			Kind: EntryTool,
			Tool: ToolState{
				ID:        tc.ID,
				Name:      tc.Name,
				Args:      string(tc.Arguments),
				Running:   true,
				StartedAt: time.Now(),
			},
		}, false)
	} else {
		if tc.ID != "" {
			target.Tool.ID = tc.ID
		}
		if tc.Name != "" {
			target.Tool.Name = tc.Name
		}
		if len(tc.Arguments) > 0 {
			target.Tool.Args = string(tc.Arguments)
		}
		if target.Tool.StartedAt.IsZero() {
			target.Tool.StartedAt = time.Now()
		}
		s.refreshEntry(target)
	}
	s.syncTodosFromTool(target.Tool.Name, target.Tool.Args)
	s.SetStatus("Running " + toolDisplayLabel(target.Tool.Name, target.Tool.Args) + "\u2026")
}

// applyToolResult marks the matching running tool finished. If no running row
// exists (for example a provider/runtime emitted only a result event), a
// completed tool row is still rendered so tool activity never disappears.
func (s *Shell) applyToolResult(tc provider.ToolCallDelta, result string, isErr bool) {
	// Team tools are hidden from the transcript; learn the team name before the
	// hidden-tool early return so panels can label the team by name.
	s.captureTeamName(tc.Name, result)
	if hiddenAgentTool(tc.Name) {
		// A result for a hidden tool never gets a row of its own; a placeholder
		// created by an earlier nameless chunk is dropped here.
		s.skipHiddenAgentTool(tc, false)
		return
	}
	target := s.findRunningTool(tc)
	if target == nil {
		target = s.findFinishedTool(tc)
	}
	if target == nil {
		s.currentAssistant = nil
		// A tool call ends the thinking block; its duration freezes here.
		s.endReasoning(time.Now())
		// No start event was ever seen, so StartedAt/Duration stay zero: the
		// row renders without a duration instead of a fabricated one.
		target = s.appendEntry(&Entry{
			Kind: EntryTool,
			Tool: ToolState{
				ID:      tc.ID,
				Name:    tc.Name,
				Args:    string(tc.Arguments),
				Result:  result,
				IsError: isErr,
				Running: false,
			},
			Done: true,
		}, false)
	} else {
		if tc.ID != "" {
			target.Tool.ID = tc.ID
		}
		if target.Tool.Name == "" && tc.Name != "" {
			target.Tool.Name = tc.Name
		}
		if strings.TrimSpace(target.Tool.Args) == "" && len(tc.Arguments) > 0 {
			target.Tool.Args = string(tc.Arguments)
		}
		target.Tool.Result = result
		target.Tool.IsError = isErr
		target.Tool.Running = false
		target.Tool.Cancelled = false
		target.Tool.Paused = false
		target.Tool.PausedOutput = ""
		target.Tool.PausedLines = 0
		// Freeze the measured elapsed time; a row that never recorded a start
		// (provider emitted only a result) keeps Duration zero so no bogus
		// timing is shown. A row parked by a finished event already froze it at
		// the moment the call returned - the result only travels later.
		if target.Tool.Duration == 0 {
			target.Tool.Duration = toolDurationSince(target.Tool.StartedAt, time.Now())
		}
		target.Tool.Finished = false
		target.Done = true
		s.refreshEntry(target)
		s.refreshToolOutputPanel()
	}
	label := toolDisplayLabel(target.Tool.Name, target.Tool.Args)
	if label == "" || label == "tool" {
		if tc.Name != "" {
			label = tc.Name
		}
	}
	if isErr {
		s.SetStatus("Tool failed: " + label)
	} else {
		s.SetStatus("Tool finished: " + label)
	}
	s.detectImagesInEntry(target, true)
	s.syncTodosFromTool(target.Tool.Name, target.Tool.Args)
}

// serverToolText extracts a readable description from a server-tool event.
func serverToolText(ev provider.StreamEvent) string {
	if strings.TrimSpace(ev.Text) != "" {
		return ev.Text
	}
	b := ev.Block
	if b.ServerTool != "" {
		if b.Output != "" {
			return fmt.Sprintf("Server tool %s\n%s", b.ServerTool, b.Output)
		}
		return "Server tool: " + b.ServerTool
	}
	if b.ToolName != "" {
		text := "Server tool: " + b.ToolName
		if b.Output != "" {
			text += "\n" + b.Output
		}
		return text
	}
	if b.Text != "" {
		return b.Text
	}
	if b.Type != "" {
		return "Server tool event: " + b.Type
	}
	return ""
}
