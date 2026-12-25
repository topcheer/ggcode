package tui2

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Stored user turns are not always the user's own words. The harness files
// user-role messages and trailing blocks of its own - the per-prompt turn
// context, cron reminders, workspace and disk advisories, interruption
// preambles, strategist guidance, LAN-chat relays, idle digests - and the
// session log records a source only as provider.Message.Origin, which older
// sessions never wrote and which the TUI path stamps "human" on cron and
// external prompts too (shell.go SubmitCronJob / submitExternal both start the
// turn through startTurn). So an old session's transcript shows harness text
// in the user's voice, with no label to tell them apart.
//
// This file splits a stored user turn into user-authored and harness-injected
// segments for PRESENTATION ONLY: e.Text keeps the raw message (export, /find,
// the transcript tail, regen and the session log are untouched); injected
// stretches render in the muted tone behind a thin left rule so the reader can
// tell whose words they are. A structured origin wins when a message carries
// one that names a non-human source (see userTurnSegments).

// userSegment is one stretch of a user turn with its authorship.
type userSegment struct {
	text     string
	injected bool
}

// injectedScope says how far an injected marker reaches.
type injectedScope uint8

const (
	// injectedToEOF: the marker opens a trailing block that runs to the end
	// of the message (turn-context tail, reminder suffix, relayed message,
	// a digest that is the whole turn).
	injectedToEOF injectedScope = iota
	// injectedParagraph: only the marker's paragraph is injected; what follows
	// after the blank line is the user's own text (an interruption preamble
	// ahead of the user's interjection) or a new segment of its own.
	injectedParagraph
)

// injectedMarker is one harness wrapper as it appears at a line start of a
// stored user turn. The producers are cited so the table can be checked
// against them; a marker only matches outside fenced code, so a pasted log
// that quotes a harness line stays the user's text.
type injectedMarker struct {
	re    *regexp.Regexp
	scope injectedScope
}

var injectedMarkers = []injectedMarker{
	// Per-prompt volatile turn context, attached as the trailing text block
	// of the user's own turn: internal/agent/agent_prompt_inject.go
	// (VolatileTurnContextHeader) through context.Manager.AppendUserTurnWithVolatileTail.
	// zz_user_segments_test.go pins this wording against the producer.
	{regexp.MustCompile(`^\[Turn context - agent-assembled for this prompt\]`), injectedToEOF},
	// Doc-sync reminder appended to every cron prompt: internal/tui2/cron_prompt.go
	// (WithCronDocSyncReminder, applied in SubmitCronJob) and
	// internal/agentruntime/reflection.go (DocSyncReminderSuffix) elsewhere.
	{regexp.MustCompile(`^\[Reminder\] If this task involves code changes`), injectedToEOF},
	// Strategist guidance leads with the open goal, injected as a user message
	// from internal/agent/chat_response_processing.go via
	// agent_autopilot.go (autopilotGuidanceText).
	{regexp.MustCompile(`^\[Autopilot goal: `), injectedToEOF},
	{regexp.MustCompile(`^Continue the task autonomously: check the remaining work and run build/tests to verify it\.`), injectedToEOF},
	{regexp.MustCompile(`^Strategist budget exhausted\. Continue remaining tasks autonomously`), injectedToEOF},
	// LAN-chat messages from peers are submitted as prompts verbatim:
	// cmd/ggcode/tui2_open.go ("[LAN Chat from %s]: %s" -> SubmitExternal).
	{regexp.MustCompile(`^\[LAN Chat from [^\]]+\]: `), injectedToEOF},
	// Workspace dirty-tree advisory, a user message of its own:
	// internal/agent/run_stream_setup.go ("[workspace] Note: %d file(s) ...").
	{regexp.MustCompile(`^\[workspace\] Note: `), injectedParagraph},
	// Low disk-space advisory, same site ("[disk-space] CRITICAL" / "Warning").
	{regexp.MustCompile(`^\[disk-space\] `), injectedParagraph},
	// Interjection preambles; the user's actual words follow after the blank
	// line: internal/agent/interrupt_typing.go (interruptionPreamble) through
	// mid_tool_interrupt.go (addInterruptionMessage).
	{regexp.MustCompile(`^New user guidance arrived while you were working`), injectedParagraph},
	{regexp.MustCompile(`^The user RETRACTED the request\.`), injectedParagraph},
	// Idle wake digests submitted as synthetic user turns:
	// internal/tui2/leader_inbox_notify.go (FormatLeaderInboxDigest) and
	// internal/subagent/idle_report.go (FormatIdleReportDigest).
	{regexp.MustCompile(`^(A worker report arrived|\d+ worker reports arrived) in your leader inbox while you were idle:`), injectedToEOF},
	{regexp.MustCompile(`^(A sub-agent run finished|\d+ sub-agent runs finished) while you were idle\.`), injectedToEOF},
	// Mid-run mailbox and sub-agent completion notices: internal/agent/mailbox_notify.go,
	// internal/agent/subagent_notify.go.
	{regexp.MustCompile(`^Message\(s\) arrived for you while you were working:`), injectedToEOF},
	{regexp.MustCompile(`^(A sub-agent run finished|\d+ sub-agent runs finished) while you were working\.`), injectedToEOF},
	// Loop nudges filed as user messages: internal/agent/chat_response_processing.go.
	{regexp.MustCompile(`^Your previous response was cut off by the output token limit\.`), injectedParagraph},
	{regexp.MustCompile(`^Use structured tool_use format, not inline text syntax for tool calls\.`), injectedParagraph},
}

func injectedMarkerAt(line string) *injectedMarker {
	for i := range injectedMarkers {
		if injectedMarkers[i].re.MatchString(line) {
			return &injectedMarkers[i]
		}
	}
	return nil
}

// splitMarkedUserTurn splits a stored user turn into user-authored and
// injected segments by its markers. Markers count only at a line start outside
// fenced code blocks. Consecutive segments never share authorship, and no
// segment is blank.
func splitMarkedUserTurn(text string) []userSegment {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(text, "\n")
	var (
		segs  []userSegment
		user  []string
		fence string
	)
	closeUser := func() {
		if t := strings.TrimSpace(strings.Join(user, "\n")); t != "" {
			segs = append(segs, userSegment{text: t})
		}
		user = nil
	}
	addInjected := func(lines []string) {
		t := strings.TrimSpace(strings.Join(lines, "\n"))
		if t == "" {
			return
		}
		// Two injected stretches in a row (a preamble, a blank line, an
		// advisory) read as one harness block.
		if n := len(segs); n > 0 && segs[n-1].injected {
			segs[n-1].text += "\n\n" + t
			return
		}
		segs = append(segs, userSegment{text: t, injected: true})
	}
	for i := 0; i < len(lines); {
		trimmed := strings.TrimSpace(lines[i])
		if fence == "" {
			if m := injectedMarkerAt(trimmed); m != nil {
				closeUser()
				if m.scope == injectedToEOF {
					addInjected(lines[i:])
					return segs
				}
				j := i
				for j < len(lines) && strings.TrimSpace(lines[j]) != "" {
					j++
				}
				addInjected(lines[i:j])
				i = j
				continue
			}
			if strings.HasPrefix(trimmed, "```") {
				fence = "```"
			} else if strings.HasPrefix(trimmed, "~~~") {
				fence = "~~~"
			}
		} else if strings.HasPrefix(trimmed, fence) {
			fence = ""
		}
		user = append(user, lines[i])
		i++
	}
	closeUser()
	return segs
}

// userTurnSegments is the presentation split of a user row. A structured
// origin that names a non-human source (Entry.Origin, from
// provider.Message.Origin) makes the whole turn injected - the forward-
// compatible channel: a producer that records its source needs no marker. The
// only value written today is humanTurnOrigin, which the TUI path also stamps
// on cron and external prompts, so it never proves the words are the user's
// and the markers still apply; an empty origin (an old session, or a machine
// turn) leaves it to the markers, and text outside them reads as the user's.
func userTurnSegments(e *Entry) []userSegment {
	if e == nil {
		return nil
	}
	// The list re-measures visible rows on every layout pass; the split is
	// memoized per text/origin so it runs once per change, not per frame.
	if e.segOK && e.segText == e.Text && e.segOrig == e.Origin {
		return e.segs
	}
	segs := splitUserTurn(e.Text, e.Origin)
	e.segs, e.segText, e.segOrig, e.segOK = segs, e.Text, e.Origin, true
	return segs
}

func splitUserTurn(text, origin string) []userSegment {
	if origin != "" && origin != humanTurnOrigin {
		if t := strings.TrimSpace(text); t != "" {
			return []userSegment{{text: t, injected: true}}
		}
		return nil
	}
	return splitMarkedUserTurn(text)
}

// fullyInjected reports whether every segment of the row is harness-authored.
func (e *Entry) fullyInjected() bool {
	segs := userTurnSegments(e)
	if len(segs) == 0 {
		return false
	}
	for _, seg := range segs {
		if !seg.injected {
			return false
		}
	}
	return true
}

// hasInjected reports whether the row carries any harness-authored stretch.
func (e *Entry) hasInjected() bool {
	for _, seg := range userTurnSegments(e) {
		if seg.injected {
			return true
		}
	}
	return false
}

const (
	// injectedRuleWidth is the column the left rule of an injected segment
	// takes; its markdown is measured at the width that remains.
	injectedRuleWidth = 1
	// userSegmentGap is the blank row between two segments of a user row.
	userSegmentGap = 1
)

func (seg userSegment) opts(s *Shell) func(string) widgets.MarkdownOptions {
	if seg.injected {
		return s.mutedMarkdownOpts
	}
	return s.markdownOpts
}

// userBodyHeight is the height model of a user row: each segment measured
// with its own widget at the width that widget gets (markdown for a segment
// that carries markdown syntax, the word wrap for a plain one - see
// rendersAsMarkdown; an injected segment's rule takes a column), plus a blank
// row between segments. A row without an injected stretch is measured on
// e.Text as a whole.
func (s *Shell) userBodyHeight(e *Entry, cw int) int {
	segs := userTurnSegments(e)
	if !e.hasInjected() {
		return s.userSegmentHeight(e.Text, cw, s.markdownOpts)
	}
	total := 0
	for i, seg := range segs {
		if i > 0 {
			total += userSegmentGap
		}
		w := cw
		if seg.injected {
			w -= injectedRuleWidth
		}
		total += s.userSegmentHeight(seg.text, w, seg.opts(s))
	}
	return total
}

// userSegmentHeight measures one stretch of a user turn the way it is drawn
// (userSegmentNode): markdown when the text carries markdown syntax, else the
// word wrap that keeps every "\n" a line.
func (s *Shell) userSegmentHeight(text string, w int, opts func(string) widgets.MarkdownOptions) int {
	if !rendersAsMarkdown(text) {
		return wrappedHeight(text, w, textutil.WrapWord)
	}
	h := s.markdownHeightWithTablesOpts(text, w, opts)
	if h < 1 {
		h = 1
	}
	return h
}

// userBodyNode builds a user row's body: the user's stretches as regular
// markdown, harness-injected stretches in the muted tone behind a thin left
// rule, a blank row between segments. A stretch without markdown syntax is
// plain text (line breaks kept); a row without an injected stretch is the
// single body it always was.
func (s *Shell) userBodyNode(id string, e *Entry) *core.Node {
	segs := userTurnSegments(e)
	if !e.hasInjected() {
		return s.userSegmentNode(id, e.Text, s.markdownOpts, s.theme.Text)
	}
	root := core.NewNode(id)
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	for i, seg := range segs {
		if i > 0 {
			gap := core.NewNode(fmt.Sprintf("%s.gap.%d", id, i))
			gap.Style.Height = core.Px(userSegmentGap)
			root.AddChild(gap)
		}
		if seg.injected {
			root.AddChild(s.injectedSegmentNode(fmt.Sprintf("%s.injected.%d", id, i), seg.text))
			continue
		}
		node := s.userSegmentNode(fmt.Sprintf("%s.md.%d", id, i), seg.text, s.markdownOpts, s.theme.Text)
		node.Style.Width = core.Percent(100)
		root.AddChild(node)
	}
	return root
}

// userSegmentNode is one user-authored stretch: the markdown widget (table-
// aware, with the given options) when the text carries markdown syntax, else
// the plain text widget in fg (line breaks kept) - the same choice
// userSegmentHeight measures.
func (s *Shell) userSegmentNode(id, text string, opts func(string) widgets.MarkdownOptions, fg core.Color) *core.Node {
	if !rendersAsMarkdown(text) {
		return newPlainBodyNode(id, text, fg)
	}
	return s.newMarkdownNodeWith(id, text, opts)
}

// injectedSegmentNode is one harness-authored stretch: muted markdown - or,
// for text without markdown syntax, muted plain text with its line breaks -
// inside a one-column left rule (the same rule glyph the sidebars use), so the
// eye separates it from the user's words without a label to translate.
func (s *Shell) injectedSegmentNode(id, text string) *core.Node {
	th := s.theme
	wrap := core.NewNode(id)
	wrap.Style.Direction = core.Column
	wrap.Style.Width = core.Percent(100)
	wrap.Style.Padding = core.Insets{Left: injectedRuleWidth}
	wrap.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		for y := n.Bounds.Y; y < n.Bounds.Y+n.Bounds.H; y++ {
			ctx.Text(n.Bounds.X, y, "\u2502", core.Style{Fg: th.Border}, "")
		}
	}
	child := s.userSegmentNode(id+".md", text, s.mutedMarkdownOpts, th.Muted)
	child.Style.Width = core.Percent(100)
	wrap.AddChild(child)
	return wrap
}
