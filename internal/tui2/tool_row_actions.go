package tui2

// Running-tool row affordances (tui2-retirement audit U1 remainder, PR-R1b):
// follow/pause of the streamed tail, the full-output panel (tool_output_panel.go)
// and the inline abort. The tail a running row shows is tail-aligned like the
// legacy TUI's body (chat.FormatBody kept the newest lines), so the newest
// output stays in view while the call runs; a pause freezes that view while
// the stream continues, and abort goes through the one cancellation path the
// double Esc/Ctrl+C interrupt uses.

import (
	"strconv"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// toolFollowLines is how many wrapped lines of streamed output a running row's
// body keeps (legacy parity: chat.ToolBodyMaxLines).
const toolFollowLines = 10

// toolShownOutput is the streamed text a running row displays: the live tail
// while following, the snapshot taken when follow was paused.
func toolShownOutput(t *ToolState) string {
	if t.Paused {
		return t.PausedOutput
	}
	return t.Output
}

// tailTextToLines keeps the last maxLines wrapped lines of text and reports
// how many wrapped lines were cut before them.
func tailTextToLines(text string, cw, maxLines int) (string, int) {
	if cw < 1 {
		cw = 1
	}
	if maxLines < 1 {
		maxLines = 1
	}
	text = strings.TrimRight(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	if text == "" {
		return "", 0
	}
	wrapped := textutil.Wrap(text, cw, textutil.WrapWord)
	if len(wrapped) <= maxLines {
		return text, 0
	}
	hidden := len(wrapped) - maxLines
	return strings.Join(wrapped[hidden:], "\n"), hidden
}

// projectToolBodyItem expands the item plan's follow marker into the hint and
// tail items the row draws at this width; every other item projects to itself.
func (s *Shell) projectToolBodyItem(item toolBodyItem, cw int) []toolBodyItem {
	if !item.follow {
		return []toolBodyItem{item}
	}
	tail, hidden := tailTextToLines(item.text, cw, toolFollowLines)
	var out []toolBodyItem
	if hidden > 0 {
		// The translated template keeps its %d slot; substituting the count
		// (instead of a non-constant Sprintf format) keeps zh word order intact.
		hint := strings.ReplaceAll(s.trUI("… %d more lines"), "%d", strconv.Itoa(hidden))
		out = append(out, toolBodyItem{kind: toolBodyText, text: hint, tone: toolBodyToneMuted})
	}
	if tail != "" {
		out = append(out, toolBodyItem{kind: toolBodyText, text: tail, tone: item.tone})
	}
	return out
}

// toolRunningActionsItem is a running row's affordance line: pause/resume
// follow and the full-output panel once output streams, abort always.
func (s *Shell) toolRunningActionsItem(t *ToolState) toolBodyItem {
	var parts []string
	if strings.TrimSpace(toolShownOutput(t)) != "" {
		if t.Paused {
			parts = append(parts, s.pausedFollowLabel(t))
		} else {
			parts = append(parts, "⏸ "+s.trUI("pause"))
		}
		parts = append(parts, "⤢ "+s.trUI("full output"))
	}
	parts = append(parts, "✕ "+s.trUI("abort"))
	return toolBodyItem{kind: toolBodyActions, text: strings.Join(parts, "   "), tone: toolBodyToneMuted}
}

// toolActionsNode draws the affordance line as clickable segments. A segment's
// click is consumed here, so it never toggles the row's expand state.
func (s *Shell) toolActionsNode(id string, e *Entry) *core.Node {
	th := s.theme
	t := &e.Tool
	row := core.NewNode(id + ".actions")
	row.Style.Direction = core.Row
	row.Style.AlignItems = core.AlignCenter
	row.Style.Height = core.Px(1)
	row.Style.FlexShrink = 0
	add := func(key, label string, fg core.Color, run func()) {
		seg := widgets.NewText(id+".actions."+key, widgets.TextOptions{
			Text:     label,
			Style:    core.Style{Fg: fg},
			Wrap:     textutil.NoWrap,
			Truncate: true,
		})
		seg.Node.Style.Height = core.Px(1)
		seg.Node.Style.FlexShrink = 0
		s.clickableSegment(seg, func(*core.Node) { run() })
		row.AddChild(seg.Node)
		if gap := widgets.NewText(id+".actions.gap."+key, widgets.TextOptions{Text: "   ", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap}); gap != nil {
			gap.Node.Style.Height = core.Px(1)
			gap.Node.Style.FlexShrink = 0
			row.AddChild(gap.Node)
		}
	}
	if strings.TrimSpace(toolShownOutput(t)) != "" {
		if t.Paused {
			add("follow", s.pausedFollowLabel(t), th.Accent, func() { s.setToolFollow(e, true) })
		} else {
			add("pause", "⏸ "+s.trUI("pause"), th.Muted, func() { s.setToolFollow(e, false) })
		}
		add("full", "⤢ "+s.trUI("full output"), th.Muted, func() { s.OpenToolOutputPanel(e) })
	}
	add("abort", "✕ "+s.trUI("abort"), th.Danger, func() { s.AbortRunningTool() })
	return row
}

// setToolFollow pauses or resumes the follow view of a running tool row: a
// pause snapshots the streamed tail so the user can read while the output
// keeps arriving; resuming returns to the live tail.
func (s *Shell) setToolFollow(e *Entry, follow bool) {
	if e == nil || e.Kind != EntryTool || !e.Tool.Running {
		return
	}
	if follow == !e.Tool.Paused {
		return
	}
	if follow {
		e.Tool.Paused = false
		e.Tool.PausedOutput = ""
		// The pause snapshot's line count goes with it: a stale PausedLines
		// would keep reporting lines since a pause that no longer exists.
		e.Tool.PausedLines = 0
		s.SetStatus("Following output")
	} else {
		e.Tool.Paused = true
		e.Tool.PausedOutput = e.Tool.Output
		e.Tool.PausedLines = e.Tool.OutputLines
		s.SetStatus("Output paused")
	}
	s.refreshEntry(e)
}

// toolPausedNewLines counts the streamed lines a paused row has not shown yet
// (the cumulative uncapped count minus its value at the pause); zero while
// following. Counting the tails instead would read zero past the 8 KiB cap,
// where both windows hold the same number of lines.
func toolPausedNewLines(t *ToolState) int {
	if !t.Paused {
		return 0
	}
	if n := t.OutputLines - t.PausedLines; n > 0 {
		return n
	}
	return 0
}

// pausedFollowLabel is the follow segment's text: "▶ follow", plus the lines
// that arrived since the pause when there are any.
func (s *Shell) pausedFollowLabel(t *ToolState) string {
	label := "▶ " + s.trUI("follow")
	if n := toolPausedNewLines(t); n > 0 {
		label += " · +" + strconv.Itoa(n) + " " + s.toolCountLabel(n, "line", "lines")
	}
	return label
}

// runningToolKeysAllowed reports whether the running-tool keys (alt+p, ctrl+o,
// ctrl+x) may act: not under a pending approval, and not behind a layer other
// than the output panel. Otherwise it says so, so the key is never a silent
// no-op the user has to guess about.
func (s *Shell) runningToolKeysAllowed() bool {
	if s.approval == nil && (s.liveTopLayer() == nil || s.toolOutputPanelIsTop()) {
		return true
	}
	s.toast(s.trUI("Close the dialog first"), s.theme.Muted)
	return false
}

// toolOutputPanelIsTop reports whether the output panel is the live top layer.
func (s *Shell) toolOutputPanelIsTop() bool {
	p := s.toolPanel
	top := s.liveTopLayer()
	return p != nil && top != nil && top.Node == p.dlg.Root
}

// newestRunningTool returns the newest running tool row, skipping rows the
// filter rejects (nil accepts any).
func (s *Shell) newestRunningTool(keep func(*ToolState) bool) *Entry {
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind != EntryTool || !e.Tool.Running {
			continue
		}
		if keep != nil && !keep(&e.Tool) {
			continue
		}
		return e
	}
	return nil
}

// ToggleRunningToolFollow pauses or resumes the newest running tool row that
// has streamed output (alt+p). Behind a foreign layer the key says so instead
// of silently doing nothing; the output panel itself is not in the way.
func (s *Shell) ToggleRunningToolFollow() bool {
	if !s.runningToolKeysAllowed() {
		return false
	}
	e := s.newestRunningTool(func(t *ToolState) bool { return strings.TrimSpace(toolShownOutput(t)) != "" })
	if e == nil {
		s.toast(s.trUI("No running tool with output to pause"), s.theme.Muted)
		return false
	}
	s.setToolFollow(e, e.Tool.Paused)
	return true
}

// AbortRunningTool cancels the run from a running tool row (ctrl+x and the
// row's abort segment): the same CancelRun path the double Esc/Ctrl+C
// interrupt takes, so the rows end as cancelled exactly like an interrupt.
// With the output panel open the panel is closed first - it describes the run
// being aborted; behind any other layer the key says so instead of doing
// nothing silently.
func (s *Shell) AbortRunningTool() {
	if !s.runningToolKeysAllowed() {
		return
	}
	if p := s.toolPanel; p != nil {
		p.dlg.Close()
	}
	if !s.running {
		s.toast(s.trUI("No running tool to abort"), s.theme.Muted)
		return
	}
	s.CancelRun()
}
