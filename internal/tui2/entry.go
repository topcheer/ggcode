package tui2

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// EntryKind distinguishes transcript block renderers.
type EntryKind int

const (
	EntryUser EntryKind = iota
	EntryAssistant
	EntryReasoning
	EntryTool
	EntrySubagent
	EntrySystem
	EntryError
	EntryImage
	EntryImageAlias
	EntryShell
	EntryChat
)

// ToolState is the mutable state of one tool call block.
type ToolState struct {
	ID      string
	Name    string
	Args    string
	Result  string
	Running bool
	// Finished marks a call that returned (StreamEventToolFinished, concurrent
	// batches) while its processed result has not arrived yet: the spinner
	// stops and the duration freezes, the body says the result is pending,
	// and the later ToolResult attaches in place. False once Result is set.
	Finished bool
	IsError  bool
	Expanded bool
	// StartedAt records when the transcript row was first created (streaming
	// chunk, tool-call done or a result-only row). Restored history rows keep
	// the zero value, which renders without any elapsed/duration suffix.
	StartedAt time.Time
	// Duration freezes when the call finishes, fails or is cancelled. A zero
	// duration means "unknown" (history restore) and is never rendered.
	Duration time.Duration
	// Cancelled marks a call abandoned by a turn that was cancelled or ended
	// with an error. Cancelled rows must never render as successful.
	Cancelled bool
	// Output is the partial output streamed by a running tool (the agent's
	// tool-progress callback, tui2-retirement S1#39/S6#46): the last line
	// previews in the collapsed row, the tail fills the expanded body until
	// the result arrives. Capped; the final Result replaces it in the body.
	Output string
	// Paused freezes the follow view of a running tool's streamed output
	// (PR-R1b): the body keeps showing PausedOutput while Output keeps
	// updating, so the user can read while the call continues.
	Paused bool
	// PausedOutput is the streamed tail captured when follow was paused.
	PausedOutput string
	// OutputLines is the cumulative number of streamed lines so far: the
	// producer's count for windowed streams (run_command / wait_command report
	// it next to their 5-line payload), else the newlines of the payload;
	// Output itself is the capped tail. PausedLines is its value when follow
	// was paused, so the "+N lines" sign a paused row shows stays true past
	// the cap and the window.
	OutputLines int
	PausedLines int
	// Summary is a host-computed one-line change note of a todo_write row: what
	// the call started / completed / added / removed against the previous list
	// (the legacy TUI's todo change summary, internal/tui/activity_groups.go; tui2
	// retirement S3#40). The header shows it in place of the static count; a
	// restored history row has none.
	Summary string
}

// maxToolOutput caps the streamed tail kept on a running row.
const maxToolOutput = 8 * 1024

// toolOutputTail keeps the last maxToolOutput bytes of a streamed output.
func toolOutputTail(out string) string {
	if len(out) <= maxToolOutput {
		return out
	}
	// Snap to a rune start: a CJK/emoji tail must not open with half a rune.
	return out[util.SnapToRuneStart(out, len(out)-maxToolOutput):]
}

// toolOutputPreview is the collapsed-row preview of a running tool's output:
// its last non-empty line, shortened.
func toolOutputPreview(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		const maxPreview = 60
		r := []rune(line)
		if len(r) > maxPreview {
			return string(r[:maxPreview]) + "\u2026"
		}
		return line
	}
	return ""
}

// Entry is one transcript row. Assistant/reasoning text is mutated as stream
// deltas arrive and rebuilt with VirtualList.Refresh.
type Entry struct {
	ID           string
	Kind         EntryKind
	Text         string
	Tool         ToolState
	Agent        AgentState
	Expanded     bool
	Done         bool
	Queued       bool
	Cancelled    bool
	Highlighted  bool
	Bookmarked   bool
	BookmarkNote string
	Image        ImageRef
	// ImageAnchorID/ImageAnchorLabel identify the first rendered entry for
	// EntryImageAlias rows (duplicate content shown as a compact jump bar).
	ImageAnchorID    string
	ImageAnchorLabel string
	// ImageParentID links a detected image/alias row to the entry whose text
	// referenced it, so rescans can append more images after existing ones.
	ImageParentID string

	// notice marks a transient provider/agent status notice (appendSystemNotice):
	// rewritten in place and never a durable system row, so the mobile
	// projection skips it (D4, S4#54). Unexported: not part of the exported
	// transcript.
	notice bool

	// panelOnly keeps a durable system row out of the host's console mirror
	// (the fleet UI shows the home shell's system rows in the Room stream):
	// the turn summary is the panel's own record of its turn, and home's turn
	// stats and finished stamp printed into the Room window were noise (owner
	// report 2027-01-02). The mobile share still gets the row. Unexported.
	panelOnly bool

	// ReasoningStarted records when a thinking block first received text. The
	// zero value (restored history) means the timing is unknown and the header
	// falls back to the character count.
	ReasoningStarted time.Time
	// ReasoningDuration freezes when the block ends (assistant text begins, a
	// tool call starts or the turn finishes). While it is zero and the turn is
	// still active the header shows the live elapsed time instead.
	ReasoningDuration time.Duration

	// ShellCommand/ShellOutput/ShellStatus carry the legacy $ shell-mode
	// transcript row. ChatKind/ChatTarget carry LAN chat metadata.
	ShellCommand string
	ShellOutput  string
	ShellStatus  string
	ChatKind     string
	ChatTarget   string

	// Origin is the structured source of a user turn (provider.Message.Origin:
	// humanTurnOrigin for the user's own words, "" for unknown or
	// machine-written). It is a hint for the presentation split only
	// (user_turn_segments.go); nothing else reads it.
	Origin string

	// segs memoizes the presentation split of a user turn (userSegments),
	// keyed on the text and origin it was computed from.
	segs    []userSegment
	segText string
	segOrig string
	segOK   bool

	imageScanSeen map[string]bool

	// toolBody memoizes the width-independent expanded-body plan for EntryTool
	// rows (see tool_row.go). Its inputs (name, args, result, state flags and
	// UI language) are re-compared on every access so streamed argument
	// updates and /language switches rebuild the plan.
	toolBody toolBodyCache
	// toolPlan memoizes the width-dependent projection of that plan (preview
	// or expanded) so repeated VirtualList measurements of the same row at the
	// same width never re-truncate the body.
	toolPlan    toolBodyPlan
	toolPlanCW  int
	toolPlanExp bool
	toolPlanOK  bool
}

const maxToolText = 4000

func wrappedHeight(text string, width int, mode textutil.Mode) int {
	if width < 1 {
		width = 1
	}
	lines := textutil.Wrap(text, width, mode)
	if len(lines) < 1 {
		return 1
	}
	return len(lines)
}

// newPlainBodyNode is a message body as plain text: the word-wrapped text
// widget, every "\n" a line - what user and system rows drew before markdown
// and what a body without markdown syntax still draws (rendersAsMarkdown).
func newPlainBodyNode(id, text string, fg core.Color) *core.Node {
	body := widgets.NewText(id, widgets.TextOptions{
		Text:  text,
		Style: core.Style{Fg: fg},
		Wrap:  textutil.WrapWord,
	})
	return body.Node
}

// systemBodyIsMarkdown reports whether an EntrySystem row's body renders as
// markdown: free text that carries markdown syntax. Status notices are plain,
// and so is markdown-free free text (its line breaks are kept). The height
// model (entryBodyHeight) and the draw (buildEntryRow) both ask this.
func (e *Entry) systemBodyIsMarkdown() bool {
	return e.Kind == EntrySystem && !e.notice && rendersAsMarkdown(e.Text)
}

func truncateToolText(s string) string {
	s = strings.TrimRight(s, "\n")
	if len([]rune(s)) <= maxToolText {
		return s
	}
	return string([]rune(s)[:maxToolText]) + "\n\u2026"
}

func toolArgsText(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err == nil {
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			raw = string(b)
		}
	}
	return truncateToolText(raw)
}

func (e *Entry) clickable() bool {
	return e != nil && (e.Kind == EntryTool || e.Kind == EntryReasoning || e.Kind == EntrySubagent || e.Kind == EntryImage || e.Kind == EntryImageAlias)
}

// spawnAgentIDFromTool extracts the agent ID returned by a spawn-family tool.
// spawn_agent returns a human-readable line containing "with ID: <id>";
// teammate_spawn returns the marshalled TeammateSnapshot with an "ID" field.
func spawnAgentIDFromTool(t ToolState) string {
	switch strings.TrimSpace(t.Name) {
	case "spawn_agent":
		return spawnAgentIDFromText(t.Result)
	case "teammate_spawn":
		var snap struct {
			ID string `json:"ID"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(t.Result)), &snap); err == nil {
			return strings.TrimSpace(snap.ID)
		}
	}
	return ""
}

func spawnAgentIDFromText(s string) string {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, "with id:")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(s[idx+len("with id:"):], " \t")
	if end := strings.IndexAny(rest, " \t\r\n"); end >= 0 {
		rest = rest[:end]
	}
	return strings.Trim(strings.TrimSpace(rest), "`,;\"'")
}

func (s *Shell) contentWidth(width int) int {
	if width-4 < 1 {
		return 1
	}
	return width - 4
}

// toolDisplayLabel renders a friendly tool presentation (for example
// "Read README.md" or "List files") while falling back to the raw tool name.
func toolDisplayLabel(name, args string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "tool"
	}
	pres := toolpkg.DescribeTool(name, args)
	if strings.TrimSpace(pres.DisplayName) == "" {
		return name
	}
	return toolpkg.FormatToolInline(pres.DisplayName, pres.Detail)
}

// toolHeadLabel is a tool row's headline: the todo change summary when the row
// carries one (S3#40), the static presentation otherwise.
func (s *Shell) toolHeadLabel(e *Entry) string {
	if e != nil && strings.TrimSpace(e.Tool.Summary) != "" {
		return e.Tool.Summary
	}
	return toolDisplayLabel(e.Tool.Name, e.Tool.Args)
}

// toolResultDisplay favours the structured result presentation when the tool
// layer provides one, then an indented view of JSON documents (typical for
// MCP and plugin tools), otherwise the truncated raw result.
func toolResultDisplay(t ToolState) string {
	// Restored rows carry the model-facing spotlight fence; show the real output.
	result := toolpkg.StripUntrustedOutput(t.Result)
	if strings.TrimSpace(result) == "" {
		return ""
	}
	if pres, ok := toolpkg.DescribeToolResult(t.Name, t.Args, result, t.IsError); ok {
		summary := strings.TrimSpace(pres.Summary)
		payload := strings.TrimSpace(truncateToolText(pres.Payload))
		switch {
		case summary != "" && payload != "" && payload != summary:
			return truncateToolText(summary) + "\n" + payload
		case summary != "":
			return truncateToolText(summary)
		case payload != "":
			return payload
		}
	}
	if pretty, ok := toolpkg.PrettyJSONText(result); ok {
		return truncateToolText(pretty)
	}
	return truncateToolText(result)
}

func (s *Shell) entryHeader(e *Entry) string {
	switch e.Kind {
	case EntryUser:
		if e.Cancelled {
			return "cancelled"
		}
		if e.Queued {
			return "queued \u00b7 sends after this LLM turn"
		}
		return ""
	case EntryAssistant:
		if e.Done && e.Bookmarked {
			head := "\u2605 " + s.trUI("bookmarked")
			if note := compactOneLine(strings.TrimSpace(e.BookmarkNote), 40); note != "" {
				head += " \u00b7 " + note
			}
			return head
		}
		return ""
	case EntryReasoning:
		if e.Expanded {
			return ""
		}
		// The collapsed block is the click target; no expand hint. Live rows
		// show how long the model thought; restored history has no timing, so
		// it shows the size instead.
		if d := formatToolDuration(s.reasoningElapsed(e, time.Now())); d != "" {
			return fmt.Sprintf(s.trUI("Thinking %s"), d)
		}
		n := len([]rune(strings.TrimSpace(e.Text)))
		return fmt.Sprintf("%s \u00b7 %d %s", s.trUI("Thinking"), n, s.toolCountLabel(n, "char", "chars"))
	case EntryTool:
		return s.toolHeadLabel(e) + s.toolHeaderSuffix(e)
	case EntrySubagent:
		kind := e.Agent.Kind
		if kind == "" {
			kind = "subagent"
		}
		status := e.Agent.Status
		if status == "" {
			if e.Agent.Done {
				status = "done"
			} else {
				status = "streaming"
			}
		}
		name := e.Agent.Name
		if name == "" {
			name = e.Agent.ID
		}
		if name == "" {
			name = "agent"
		}
		head := fmt.Sprintf("%s \u00b7 %s \u00b7 %s", kind, name, status)
		if e.Agent.CurrentTool != "" && !e.Agent.Done {
			head += " \u00b7 tool: " + e.Agent.CurrentTool
		}
		if e.Agent.IsError {
			head += " \u00b7 failed"
		}
		head += " \u00b7 click"
		return head
	case EntrySystem, EntryError:
		return ""
	case EntryImage:
		src := e.Image.Source
		if src == "" {
			src = "image"
		}
		label := e.Image.Label
		if label == "" {
			label = "image"
		}
		return fmt.Sprintf("IMAGE \u00b7 %s \u00b7 %s \u00b7 click to preview", label, src)
	case EntryImageAlias:
		label := e.Image.Label
		if label == "" {
			label = "image"
		}
		anchor := e.ImageAnchorLabel
		if anchor == "" || anchor == label {
			return fmt.Sprintf("SAME IMAGE \u00b7 %s \u00b7 already shown above \u00b7 click to jump", label)
		}
		return fmt.Sprintf("SAME IMAGE \u00b7 %s \u00b7 identical to %s \u00b7 click to jump", label, anchor)
	case EntryShell:
		head := e.ShellCommand
		if status := strings.TrimSpace(e.ShellStatus); status != "" && status != "running" {
			head += " \u00b7 " + status
		}
		return head
	case EntryChat:
		if e.ChatKind == "dm" {
			return "[DM \u2192 " + e.ChatTarget + "]"
		}
		return "[Broadcast]"
	}
	return ""
}

// entryBodyHeight is the transcript's height model: the number of content
// rows a body renders to at content width cw. Which bodies are markdown -
// and therefore measured with the markdown model - follows one rule:
//
//   - EntryAssistant, EntryReasoning (expanded), EntrySubagent (expanded) and
//     EntryUser are model- or user-authored prose: lists, code, tables and
//     links get the same rendering whoever wrote them. A user turn is
//     markdown whatever its source (typed, queued, restored history,
//     mobile/IM/LAN-chat/cron-injected), so a pasted `*`/`_` shows emphasis -
//     the same contract as assistant text.
//   - EntrySystem free text (durable rows: the autopilot end-of-run summary,
//     turn digests, skill previews, bug reports, verification lines) is
//     markdown in the muted system tone.
//   - A user or free-text system body that carries NO markdown syntax is plain
//     text instead (rendersAsMarkdown, markdown_syntax.go): the parser joins
//     the single newlines inside a paragraph, so a typed command list or a
//     pasted log rendered as markdown would come out as one run-on row. The
//     rule is deliberately conservative - a block construct (fence, list,
//     heading, quote, table, rule, HTML block) makes the body markdown;
//     inline-only markdown (a backtick, a link, emphasis) does so only when
//     the text has no soft break to lose; everything else keeps its line
//     breaks. The tool-row message preview (toolBodyMarkdown) follows the
//     same rule.
//   - Plain text, measured as word-wrapped lines: transient notices (notice
//     rows - appendSystemNotice's provider/agent status lines, rewritten in
//     place) are short status sentences, and re-parsing markdown on every
//     rewrite of a fast-moving status line is churn without benefit;
//     EntryError (error text byte-exact), EntryShell (raw command output) and
//     the headers (single truncated lines) must read exactly as written.
//
// buildEntryRow draws each kind with the widget this model measures, so the
// two must change together.
func (s *Shell) entryBodyHeight(e *Entry, cw int) int {
	if e == nil {
		return 0
	}
	switch e.Kind {
	case EntryUser:
		// Rendered as markdown like assistant text (user turn, whatever its
		// source) or, without markdown syntax, as plain text; harness-injected
		// stretches in the muted tone (see user_turn_segments.go) - measured
		// the same way each.
		h := s.userBodyHeight(e, cw)
		if h < 1 {
			h = 1
		}
		return h
	case EntrySystem:
		if !e.systemBodyIsMarkdown() {
			return wrappedHeight(e.Text, cw, textutil.WrapWord)
		}
		// Free text rendered as markdown (muted tone), so it measures the same way.
		h := s.markdownHeightWithTablesOpts(e.Text, cw, s.mutedMarkdownOpts)
		if h < 1 {
			h = 1
		}
		return h
	case EntryError:
		return wrappedHeight(e.Text, cw, textutil.WrapWord)
	case EntryAssistant:
		h := s.markdownHeightWithTables(e.Text, cw)
		if h < 1 {
			h = 1
		}
		return h
	case EntryReasoning:
		if !e.Expanded {
			return 0
		}
		// Rendered as markdown like assistant text, so it measures the same way.
		h := s.markdownHeightWithTables(e.Text, cw)
		if h < 1 {
			h = 1
		}
		return h
	case EntrySubagent:
		if !e.Agent.Expanded {
			return 0
		}
		body := subagentBodyText(e.Agent)
		if strings.TrimSpace(body) == "" {
			return 1
		}
		h := s.markdownHeightWithTables(body, cw)
		if h < 1 {
			h = 1
		}
		return h
	case EntryTool:
		// Collapsed rows show a preview of the body (toolPreviewLines); the
		// plan applies the cap so measurement and drawing stay in sync.
		return s.toolBodyHeight(e, cw)
	case EntryImage:
		_, rows := s.thumbCellSize(e.Image, imageThumbRows)
		return rows
	case EntryImageAlias:
		return 0
	case EntryShell:
		if strings.TrimSpace(e.ShellOutput) == "" {
			return 1
		}
		return wrappedHeight(e.ShellOutput, cw, textutil.WrapWord)
	case EntryChat:
		return wrappedHeight(e.Text, cw, textutil.WrapWord)
	}
	return 0
}

// layoutMeasures and layoutBuilds count transcript layout work across every
// shell: entryHeight (the row measure that wraps text and lays out tables - the
// wrapWord/glyphsFromText/layoutTextTable allocation of the Room host profile)
// and buildEntryRow. They are the test hook pinning that a hidden shell does
// none of it (TestHiddenShellDefersLayoutUntilShown); both stay zero-cost
// atomics on the UI goroutine.
var layoutMeasures, layoutBuilds atomic.Int64

func (s *Shell) entryHeight(index, width int) int {
	layoutMeasures.Add(1)
	if index < 0 || index >= len(s.entries) {
		return 2
	}
	e := s.entries[index]
	if e.Kind == EntryImageAlias {
		return 1
	}
	cw := s.contentWidth(width)
	contentH := s.entryBodyHeight(e, cw)
	if strings.TrimSpace(s.entryHeader(e)) != "" {
		contentH++
	}
	if contentH < 1 {
		contentH = 1
	}
	// One blank row between entries keeps the transcript airy without adding
	// a boxed card around each message.
	return contentH + 1
}

func (s *Shell) entryRoleColor(e *Entry) core.Color {
	th := s.theme
	switch e.Kind {
	case EntryUser:
		if e.Cancelled {
			return th.Muted
		}
		if e.Queued {
			return th.Warning
		}
		// A stored turn that is entirely harness-authored keeps the user arrow
		// (it still marks the turn the run acted on) but muted, like the body.
		if e.fullyInjected() {
			return th.Muted
		}
		return th.Accent
	case EntryAssistant:
		return th.Accent
	case EntryReasoning:
		return th.Thinking
	case EntryTool:
		if e.Tool.IsError {
			return th.Danger
		}
		if e.Tool.Cancelled {
			return th.Muted
		}
		if e.Tool.Running {
			return th.Warning
		}
		return th.Success
	case EntrySubagent:
		if e.Agent.IsError {
			return th.Danger
		}
		if e.Agent.Done {
			return th.Success
		}
		if e.Agent.Kind == "teammate" {
			return th.Accent
		}
		return th.Thinking
	case EntryError:
		return th.Danger
	case EntryImage:
		return th.Cyan
	case EntryImageAlias:
		return th.Muted
	case EntryShell:
		switch e.ShellStatus {
		case "running":
			return th.Warning
		case "success":
			return th.Success
		case "failed", "timed_out":
			return th.Danger
		default:
			return th.Muted
		}
	case EntryChat:
		return th.Cyan
	default:
		return th.Muted
	}
}

// entryMarkerGlyph returns the role/status glyph shown in the left gutter.
// It mirrors the legacy chat markers: user arrow, assistant dot, reasoning
// sparkle, tool status dot/spinner, and muted system ring.
func (s *Shell) entryMarkerGlyph(e *Entry) string {
	switch e.Kind {
	case EntryUser:
		return "\u276f"
	case EntryAssistant:
		return "\u25cf"
	case EntryReasoning:
		return "\u2726"
	case EntryTool:
		// One glyph per category; running/failed/cancelled state is conveyed
		// by the gutter color and the header suffix instead.
		return s.toolMarkerGlyph(e)
	case EntrySubagent:
		if e.Agent.Kind == "teammate" {
			return "\u25c6"
		}
		return "\u25b8"
	case EntrySystem:
		return "\u25cb"
	case EntryError:
		return "\u25cf"
	case EntryImage:
		return "\u25cf"
	case EntryImageAlias:
		return "\u21b3"
	case EntryShell:
		return "$"
	case EntryChat:
		return "#"
	default:
		return "\u25cf"
	}
}

func (s *Shell) entryHeaderStyle(e *Entry, roleColor core.Color) core.Style {
	th := s.theme
	switch e.Kind {
	case EntryUser:
		return core.Style{Fg: roleColor, Bold: true}
	case EntryAssistant:
		return core.Style{Fg: th.Warning, Bold: true}
	case EntryReasoning:
		return core.Style{Fg: th.Muted}
	case EntryTool:
		if e.Tool.IsError {
			return core.Style{Fg: th.Danger, Bold: true}
		}
		if e.Tool.Cancelled {
			return core.Style{Fg: th.Muted, Bold: true}
		}
		if e.Tool.Running {
			return core.Style{Fg: th.Warning, Bold: true}
		}
		return core.Style{Fg: th.Accent, Bold: true}
	case EntrySubagent:
		return core.Style{Fg: roleColor, Bold: true}
	case EntryShell, EntryChat:
		return core.Style{Fg: roleColor, Bold: true}
	default:
		return core.Style{Fg: roleColor, Bold: true}
	}
}

func (s *Shell) entryBackground(e *Entry, hovered bool) core.Color {
	th := s.theme
	if e.Highlighted {
		return th.AccentSoft
	}
	if hovered && e.clickable() {
		return th.Hover
	}
	return th.Bg
}

func (s *Shell) buildEntryRow(index int) *core.Node {
	layoutBuilds.Add(1)
	th := s.theme
	row := core.NewNode(fmt.Sprintf("tui2.entry.%d", index))
	row.Style.Direction = core.Column
	row.Style.AlignItems = core.AlignStretch
	row.Style.Padding = core.Symmetric(0, 1)
	if index < 0 || index >= len(s.entries) {
		return row
	}
	e := s.entries[index]
	roleColor := s.entryRoleColor(e)
	markerGlyph := s.entryMarkerGlyph(e)
	row.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		bg := s.entryBackground(e, n.Hovered)
		ctx.Fill(n.Bounds, core.Style{Bg: bg})
		if n.Bounds.H <= 0 || n.Bounds.W <= 0 {
			return
		}
		ctx.Text(n.Bounds.X+1, n.Bounds.Y, markerGlyph, core.Style{Fg: roleColor, Bg: bg, Bold: true}, "")
	}
	if e.clickable() {
		row.EventFunc = func(n *core.Node, ev *core.Event) bool {
			if ev.Type != core.EventMouse {
				return false
			}
			switch ev.Mouse.Action {
			case core.MouseEnter:
				n.Hovered = true
				n.MarkDirty()
				return false
			case core.MouseLeave:
				n.Hovered = false
				n.MarkDirty()
				return false
			case core.MouseClick:
				if e.Kind == EntryImage {
					s.OpenImagePreview(e.Image)
					return true
				}
				if e.Kind == EntryImageAlias {
					s.jumpToImageAnchor(e)
					return true
				}
				if e.Kind == EntrySubagent {
					if id := strings.TrimSpace(e.Agent.ID); id != "" {
						s.OpenAgentLive(id)
						return true
					}
				}
				if e.Kind == EntryTool {
					if id := spawnAgentIDFromTool(e.Tool); id != "" && s.agents[id] != nil {
						s.OpenAgentLive(id)
						return true
					}
					e.Tool.Expanded = !e.Tool.Expanded
				} else if e.Kind == EntrySubagent {
					e.Agent.Expanded = !e.Agent.Expanded
				} else {
					e.Expanded = !e.Expanded
				}
				s.refreshRow(index)
				n.MarkDirty()
				return true
			}
			return false
		}
	}

	// Content is indented two cells so the role marker stays in its own
	// gutter and wrapped lines align cleanly with the first line.
	content := core.NewNode(row.ID + ".content")
	content.Style.Direction = core.Column
	content.Style.Margin = core.Insets{Left: 2}
	content.Style.FlexGrow = 1
	content.Style.FlexShrink = 1
	row.AddChild(content)

	if head := s.entryHeader(e); strings.TrimSpace(head) != "" {
		header := widgets.NewText(row.ID+".header", widgets.TextOptions{
			Text:     head,
			Style:    s.entryHeaderStyle(e, roleColor),
			Wrap:     textutil.NoWrap,
			Truncate: true,
		})
		header.Node.Style.Height = core.Px(1)
		header.Node.Style.FlexShrink = 0
		content.AddChild(header.Node)
	}

	add := func(n *core.Node) { content.AddChild(n) }
	switch e.Kind {
	case EntryUser:
		// The user's words are markdown too - lists, pasted code, links - from
		// every source that lands in a user row (typed, queued, restored
		// history, mobile/IM/LAN-chat/cron-injected prompts), in the same
		// prose tone as assistant text: full-contrast body, accent headings and
		// bullets, highlighted code. Stretches the harness injected into the
		// stored turn render muted behind a left rule (user_turn_segments.go).
		// e.Text stays the raw message; export, /find and the transcript tail
		// read that, never the rendered widget.
		add(s.userBodyNode(row.ID+".body", e))
	case EntryAssistant:
		add(s.newMarkdownNode(row.ID+".body", e.Text))
	case EntryReasoning:
		if e.Expanded {
			// Thinking is model-authored markdown (lists, code, emphasis); it
			// is only toned down, never rendered as one italic block.
			add(s.newMarkdownNodeWith(row.ID+".body", e.Text, s.mutedMarkdownOpts))
		}
	case EntrySystem:
		if !e.systemBodyIsMarkdown() {
			// A status notice, or free text without markdown syntax: plain muted
			// text, line breaks kept (see entryBodyHeight).
			add(newPlainBodyNode(row.ID+".body", e.Text, th.Muted))
			break
		}
		// Free text with markdown syntax: markdown in the muted system tone.
		add(s.newMarkdownNodeWith(row.ID+".body", e.Text, s.mutedMarkdownOpts))
	case EntryShell:
		body := widgets.NewText(row.ID+".shell", widgets.TextOptions{
			Text:  e.ShellOutput,
			Style: core.Style{Fg: th.Text},
			Wrap:  textutil.WrapWord,
		})
		add(body.Node)
	case EntryChat:
		body := widgets.NewText(row.ID+".chat", widgets.TextOptions{
			Text:  e.Text,
			Style: core.Style{Fg: th.Text},
			Wrap:  textutil.WrapWord,
		})
		add(body.Node)
	case EntryError:
		body := widgets.NewText(row.ID+".body", widgets.TextOptions{
			Text:  e.Text,
			Style: core.Style{Fg: th.Danger},
			Wrap:  textutil.WrapWord,
		})
		add(body.Node)
	case EntryImage:
		add(s.imageEntryNode(row.ID+".image", e.Image, imageThumbRows))
	case EntryImageAlias:
		// Compact one-line jump bar; no thumbnail body.
	case EntrySubagent:
		if e.Agent.Expanded {
			bodyText := subagentBodyText(e.Agent)
			if strings.TrimSpace(bodyText) == "" {
				bodyText = "waiting for output\u2026"
			}
			add(s.newMarkdownNode(row.ID+".body", bodyText))
		}
	case EntryTool:
		// Both the collapsed preview and the expanded body come from the same
		// plan; the row height already accounts for whichever is shown.
		s.addToolBodyNodes(row.ID, e, add)
	}
	return row
}
