package tui2

import (
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
)

// The empty-session hint: a new session shows the logo, one headline and
// the few shortcuts a first-time user needs, as a block of centered single
// lines in the middle of the transcript pane. It stays up while the
// transcript holds no conversation row (startup notices do not count) and
// hides with the first message.
//
// Every hint has a compact variant for narrow panes; a line that fits in
// neither form is skipped rather than wrapped, so the block stays "a few
// big lines" instead of a dense list (the full reference is /help).

const (
	welcomeHeadline  = "Ask a question or describe a task"
	welcomeHelpLine  = "Type /help for every shortcut and command"
	welcomeHelpShort = "/help for all shortcuts"
	welcomeTagline   = "\u00b7 AI CODING CLI TOOL \u00b7"
)

// welcomeHintLines is one hint row: the full text and shorter variants.
type welcomeHintLines struct {
	full    string
	compact string
	short   string
}

var welcomeHints = []welcomeHintLines{
	{"Enter send \u00b7 Ctrl+J newline \u00b7 Ctrl+P palette \u00b7 Ctrl+B sidebar", "Enter send \u00b7 Ctrl+J newline \u00b7 Ctrl+P palette", "Enter send \u00b7 Ctrl+P palette"},
	{"@ file \u00b7 $ shell \u00b7 # LAN chat \u00b7 / command \u00b7 Shift+Tab mode", "@ file \u00b7 $ shell \u00b7 # chat \u00b7 Shift+Tab mode", "@ file \u00b7 $ shell \u00b7 # chat"},
	{"Ctrl+F find \u00b7 Alt+I latest image \u00b7 Ctrl+Shift+C copy", "Ctrl+F find \u00b7 Ctrl+Shift+C copy", "Ctrl+F find"},
	// Room mode is the one surface a new user cannot discover from the
	// other hints (owner report 2026-12-31: the empty-session guide never
	// said it exists).
	{"/room turns on a Room of agents \u00b7 /agent <name> adds a seat \u00b7 Alt+B board", "/room: a Room of agents \u00b7 /agent <name> adds a seat", "/room: a Room of agents"},
}

// fits reports whether the translated text fits a pane of the width.
func fits(text string, width int) bool {
	return width <= 0 || textutil.Width(text) <= width
}

// welcomeText picks the longest variant of the hint that fits the pane.
func (s *Shell) welcomeText(h welcomeHintLines, width int) string {
	for _, v := range []string{h.full, h.compact, h.short} {
		if text := s.trUI(v); fits(text, width) {
			return text
		}
	}
	return ""
}

// welcomeLine is one rendered row of the block. Logo rows carry the row
// index into the logo art; text rows carry a centered string.
type welcomeLine struct {
	text         string
	style        core.Style
	gap          int // blank rows before this one
	logoRow      int // -1 for text rows
	logoRowValid bool
}

// logoArt is the wordmark shared with the sidebar header: "GG" in the
// accent color, "CODE" in the thinking color.
var logoGG = []string{"\u250f\u2501\u2513 \u250f\u2501\u2513", "\u2503\u257a\u2513 \u2503\u257a\u2513", "\u2517\u2501\u251b \u2517\u2501\u251b"}
var logoCODE = []string{
	"\u250f\u2501\u2513\u250f\u2501\u2513\u250f\u2501\u2513\u250f\u2501\u2513",
	"\u2503  \u2503 \u2503\u2503 \u2503\u2523\u2578",
	"\u2517\u2501\u251b\u2517\u2501\u251b\u2517\u2501\u251b\u2517\u2501\u251b",
}

const logoWidth = 21

// welcomeLines builds the block for a pane of the given cell width.
func (s *Shell) welcomeLines(width int) []welcomeLine {
	th := s.theme
	lines := make([]welcomeLine, 0, 12)
	for i := range logoGG {
		lines = append(lines, welcomeLine{logoRow: i, logoRowValid: true})
	}
	lines = append(lines, welcomeLine{
		text:  welcomeTagline,
		style: core.Style{Fg: th.Muted, Dim: true},
	})
	if !fits(welcomeTagline, width) {
		lines[len(lines)-1].text = ""
	}
	lines = append(lines, welcomeLine{
		text:  s.trUI(welcomeHeadline),
		style: core.Style{Fg: th.Text, Bold: true},
		gap:   1,
	})
	for _, hint := range welcomeHints {
		if text := s.welcomeText(hint, width); text != "" {
			lines = append(lines, welcomeLine{text: text, style: core.Style{Fg: th.Muted}})
		}
	}
	help := s.welcomeText(welcomeHintLines{full: welcomeHelpLine, compact: welcomeHelpShort, short: welcomeHelpShort}, width)
	if help != "" {
		lines = append(lines, welcomeLine{text: help, style: core.Style{Fg: th.Accent}, gap: 1})
	}
	return lines
}

// newWelcomeHint returns the centered empty-session block. The lines are
// computed at draw time so a language switch (trUI) or a resize re-flows
// without rebuilding the node.
func (s *Shell) newWelcomeHint() *core.Node {
	th := s.theme
	node := core.NewNode("tui2.welcome")
	node.Style.Width = core.Percent(100)
	node.Style.Height = core.Percent(100)
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		if n.Bounds.W <= 0 || n.Bounds.H <= 0 {
			return
		}
		lines := s.welcomeLines(n.Bounds.W)
		total := 0
		for _, l := range lines {
			total += l.gap
			if l.text != "" || l.logoRowValid {
				total++
			}
		}
		y := n.Bounds.Y + max(0, (n.Bounds.H-total)/2)
		bottom := n.Bounds.Y + n.Bounds.H
		for _, l := range lines {
			y += l.gap
			if l.text == "" && !l.logoRowValid {
				continue
			}
			if y >= bottom {
				break
			}
			if l.logoRowValid {
				dx := n.Bounds.X + max(0, (n.Bounds.W-logoWidth)/2)
				ctx.Text(dx, y, logoGG[l.logoRow], core.Style{Fg: th.Accent, Bold: true}, "")
				ctx.Text(dx+9, y, logoCODE[l.logoRow], core.Style{Fg: th.Thinking, Bold: true}, "")
			} else {
				x := n.Bounds.X + max(0, (n.Bounds.W-textutil.Width(l.text))/2)
				ctx.Text(x, y, l.text, l.style, "")
			}
			y++
		}
	}
	return node
}
