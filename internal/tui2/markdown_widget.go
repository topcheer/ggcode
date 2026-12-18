package tui2

import (
	"sync"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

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

// newMarkdown builds a Markdown widget whose measurement is cached. The
// widget's own draw cache still handles glyph layout; this only avoids the
// expensive measure-time re-parse.
func (s *Shell) newMarkdown(id string, opts widgets.MarkdownOptions) *widgets.Markdown {
	m := widgets.NewMarkdown(id, opts)
	cache := &markdownMeasureCache{opts: opts}
	m.Node.MeasureFunc = cache.measure(m)
	return m
}
