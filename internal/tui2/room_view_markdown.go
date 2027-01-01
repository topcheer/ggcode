package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// --- Seat rows as markdown ------------------------------------------------------
//
// Owner request 2027-01-01 ("room 窗口的席位消息应该需要markdown渲染"): a seat's
// message in the stream renders as markdown through the transcript's renderer -
// widgets.Markdown with the GFM tables split out (markdown_tables.go), the
// option set of markdownOptions (markdown_widget.go). A seat row keeps its
// speaker label and mention colour (drawMessage) and hands its text column to
// the body node this file caches per row.

// roomRowIsMarkdown reports whether a stream row is a seat's message: a post
// from an agent seat - a roster agent, the Room host ("room"), or a seat that
// has since closed (its rows stay rendered as it wrote them). The human's own
// posts, system rows (join / leave / notice: the "[room]" lines, the console's
// "⌂" rows), task rows (assignment / declination) and LAN-relayed rows (their
// From is "nick/who", peers.RemoteName) stay plain text.
func roomRowIsMarkdown(m RoomRow) bool {
	if m.Kind != peers.KindPost {
		return false
	}
	switch m.From {
	case "", peers.Human, peers.SystemFrom:
		return false
	}
	return !strings.Contains(m.From, peers.RemoteSep)
}

// roomMarkdownText is the text a seat row renders as markdown: messageText
// (reply token dropped, reply arrow added), with an arrow that would land on
// a block's first line ("↳ ```go", "↳ - item") moved to its own line above the
// block, so the block still opens as written.
func roomMarkdownText(m RoomRow) string {
	text := messageText(m)
	const arrow = "↳ "
	if !strings.HasPrefix(text, arrow) {
		return text
	}
	rest := text[len(arrow):]
	if first, _, _ := strings.Cut(rest, "\n"); markdownBlockLine(first) {
		return "↳\n" + rest
	}
	return text
}

// roomMarkdown is one seat row's rendered body, kept across refreshes: the
// text and mention flag it was built for, its parts (mdPart) and the node they
// draw through. The list re-measures every row at every Update (VirtualList
// .Reload drops its heights), so a 30-seat Room with hundreds of rows must not
// re-parse them all on each snapshot: an unchanged row keeps this body - each
// part's widget holds its parsed blocks and its last layout, so measuring at a
// seen width and drawing are cache hits - and a changed row rebuilds its own.
type roomMarkdown struct {
	text      string
	mentioned bool
	parts     []mdPart
	// body is the parts' node, floating over the row at the text column.
	body *core.Node
}

// heightFor is the body's rendered height at the text column's width.
func (b *roomMarkdown) heightFor(width int) int { return markdownHeightOfParts(b.parts, width) }

// nodes lists the parts' widget nodes in order (the cache's identity).
func (b *roomMarkdown) nodes() []*core.Node {
	out := make([]*core.Node, 0, len(b.parts))
	for _, p := range b.parts {
		out = append(out, p.node())
	}
	return out
}

// markdownBody returns the row's cached body, building it when the row is new
// or its text or mention flag changed. UI thread only (heightFor and
// buildMessageRow both run inside the list's layout).
func (v *RoomView) markdownBody(index int) *roomMarkdown {
	if index < 0 || index >= len(v.snap.Messages) {
		return nil
	}
	m := v.snap.Messages[index]
	if b := v.mdRows[index]; b != nil && b.text == m.Text && b.mentioned == m.Mentioned {
		return b
	}
	id := fmt.Sprintf("tui2.room.md.%d", index)
	// The body's base colour follows the plain rows' mention rule: text
	// colour, or the warning colour for a row that @mentions the human.
	base := core.Style{Fg: v.theme.Text}
	if m.Mentioned {
		base = core.Style{Fg: v.theme.Warning}
	}
	b := &roomMarkdown{text: m.Text, mentioned: m.Mentioned}
	b.parts = markdownParts(id, roomMarkdownText(m), v.markdownOpts(base), v.theme)
	b.body = markdownPartsNode(id, b.parts)
	// The body sits at the text column (the speaker label's width plus the
	// two-space gutter, rowColumns) for the row's full height - heightFor's
	// number - so the layout never measures the body itself at another width:
	// the parts measure at exactly the width they draw at.
	name, _ := v.rowColumns(m.From, 1<<30)
	b.body.Style.Position = core.PositionAbsolute
	b.body.Style.Left = core.Px(textutil.Width(name) + 2)
	b.body.Style.Right = core.Px(0)
	b.body.Style.Top = core.Px(0)
	b.body.Style.Height = core.Percent(100)
	if v.mdRows == nil {
		v.mdRows = make(map[int]*roomMarkdown)
	}
	v.mdRows[index] = b
	return b
}

// markdownOpts is the Room stream's option set: markdownOptions with the
// body's base colour and the Room's link click.
func (v *RoomView) markdownOpts(base core.Style) func(string) widgets.MarkdownOptions {
	return func(text string) widgets.MarkdownOptions {
		return markdownOptions(text, base, v.theme, v.copyLink)
	}
}

// copyLink is a link click in a seat row - the transcript's behaviour (the URL
// goes to the clipboard), with the strip as the Room's status line.
func (v *RoomView) copyLink(url string) {
	if v.app == nil || !v.app.CopyText(url) {
		return
	}
	v.showCopied(url)
}

// pruneMarkdownBodies drops the cached bodies of rows that left the snapshot
// (the host shows the last 200 rows, so the window slides on long Rooms).
func (v *RoomView) pruneMarkdownBodies() {
	for i := range v.mdRows {
		if i >= len(v.snap.Messages) {
			delete(v.mdRows, i)
		}
	}
}
