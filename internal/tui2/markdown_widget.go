package tui2

import (
	"sync"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// markdownOptions is the one option set every markdown body in tui2 renders
// with - the transcript and the agent view (Shell.markdownOptsBase) and the
// Room stream (room_view_markdown.go): base text style, accent headings and
// bullets, cyan inline code on the code background, code blocks on the panel
// background with line numbers, word wrap, and the link click handler.
func markdownOptions(text string, base core.Style, th Theme, onLink func(string)) widgets.MarkdownOptions {
	return widgets.MarkdownOptions{
		Text:            text,
		Style:           base,
		HeadingStyle:    core.Style{Fg: th.Accent, Bold: true},
		InlineCodeStyle: core.Style{Fg: th.Cyan, Bg: th.CodeBg},
		LinkStyle:       core.Style{Fg: th.Accent, Underline: true},
		QuoteStyle:      core.Style{Fg: th.Muted, Italic: true},
		RuleStyle:       core.Style{Fg: th.Border},
		BulletStyle:     core.Style{Fg: th.Accent},
		Code: widgets.CodeBlockOptions{
			Style:           core.Style{Fg: th.Text},
			Background:      th.Panel,
			LabelStyle:      core.Style{Fg: th.Muted, Dim: true},
			LineNumberStyle: core.Style{Fg: th.Muted, Dim: true},
			KeywordStyle:    core.Style{Fg: th.Accent, Bold: true},
			StringStyle:     core.Style{Fg: th.Success},
			CommentStyle:    core.Style{Fg: th.Muted, Italic: true},
			NumberStyle:     core.Style{Fg: th.Warning},
			LineNumbers:     true,
			Padding:         core.Symmetric(0, 1),
		},
		Wrap:   textutil.WrapWord,
		OnLink: onLink,
	}
}

// markdownMeasureCache keeps the result of MarkdownHeight for the current
// text/width pair. opentui's layout pass calls MeasureFunc for every visible
// Markdown node on every frame; without this cache a long transcript re-parses
// and re-wraps all visible markdown (and allocates every glyph) each time the
// user scrolls, even though draw() reuses the widget's cached rich lines.
type markdownMeasureCache struct {
	mu     sync.Mutex
	opts   widgets.MarkdownOptions
	text   string
	width  int
	height int
}

func (c *markdownMeasureCache) measure(m *widgets.Markdown) func(*core.Node, int) (int, int) {
	return func(_ *core.Node, availW int) (int, int) {
		width := availW
		if width <= 0 {
			width = 4096
		}
		text := m.Text
		c.mu.Lock()
		if c.text == text && c.width == width {
			h := c.height
			c.mu.Unlock()
			return width, h
		}
		c.mu.Unlock()

		opts := c.opts
		opts.Text = text
		h := widgets.MarkdownHeight(text, width, opts)
		c.mu.Lock()
		c.text = text
		c.width = width
		c.height = h
		c.mu.Unlock()
		return width, h
	}
}

// newMarkdownWidget builds a Markdown widget whose measurement is cached. The
// widget's own draw cache still handles glyph layout; this only avoids the
// expensive measure-time re-parse. newMarkdown is this for the Shell; the
// Room stream's bodies (markdownParts) are built with it too.
func newMarkdownWidget(id string, opts widgets.MarkdownOptions) *widgets.Markdown {
	m := widgets.NewMarkdown(id, opts)
	cache := &markdownMeasureCache{opts: opts}
	m.Node.MeasureFunc = cache.measure(m)
	return m
}

func (s *Shell) newMarkdown(id string, opts widgets.MarkdownOptions) *widgets.Markdown {
	return newMarkdownWidget(id, opts)
}
