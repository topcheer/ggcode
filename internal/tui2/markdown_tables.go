package tui2

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// mdTable is one parsed GFM pipe table.
type mdTable struct {
	headers []string
	rows    [][]string
	align   []widgets.TextAlign
}

// mdSegment is a markdown chunk or a parsed table.
type mdSegment struct {
	text  string
	table *mdTable
}

var mdLinkRE = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)

// splitMarkdownTables splits src into markdown text and GFM tables. Tables
// inside fenced code blocks are left untouched.
func splitMarkdownTables(src string) []mdSegment {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")
	var (
		segs  []mdSegment
		buf   []string
		fence string
	)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		segs = append(segs, mdSegment{text: strings.Join(buf, "\n")})
		buf = nil
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if fence == "" {
			if strings.HasPrefix(trimmed, "```") {
				fence = "```"
			} else if strings.HasPrefix(trimmed, "~~~") {
				fence = "~~~"
			}
		} else if strings.HasPrefix(trimmed, fence) {
			fence = ""
			buf = append(buf, line)
			i++
			continue
		}
		if fence != "" {
			buf = append(buf, line)
			i++
			continue
		}
		if i+1 < len(lines) && looksLikeTableHeader(line) {
			if headers, ok := splitTableRow(line); ok {
				if sep, ok2 := splitTableRow(lines[i+1]); ok2 && len(sep) == len(headers) && isTableSeparator(sep) {
					flush()
					tbl := &mdTable{headers: headers, align: parseTableAlign(sep)}
					i += 2
					for i < len(lines) {
						rowLine := lines[i]
						if strings.TrimSpace(rowLine) == "" || !strings.Contains(rowLine, "|") {
							break
						}
						row, ok := splitTableRow(rowLine)
						if !ok {
							break
						}
						for len(row) < len(headers) {
							row = append(row, "")
						}
						if len(row) > len(headers) {
							row = row[:len(headers)]
						}
						tbl.rows = append(tbl.rows, row)
						i++
					}
					segs = append(segs, mdSegment{table: tbl})
					continue
				}
			}
		}
		buf = append(buf, line)
		i++
	}
	flush()
	return segs
}

func looksLikeTableHeader(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || !strings.Contains(t, "|") {
		return false
	}
	if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
		return false
	}
	if strings.HasPrefix(t, "#") || strings.HasPrefix(t, ">") {
		return false
	}
	return true
}

func isTableSeparator(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		c := strings.TrimSpace(cell)
		if strings.HasPrefix(c, ":") {
			c = c[1:]
		}
		if strings.HasSuffix(c, ":") {
			c = c[:len(c)-1]
		}
		if len(c) < 3 || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

func parseTableAlign(cells []string) []widgets.TextAlign {
	out := make([]widgets.TextAlign, len(cells))
	for i, cell := range cells {
		c := strings.TrimSpace(cell)
		left := strings.HasPrefix(c, ":")
		right := strings.HasSuffix(c, ":")
		switch {
		case left && right:
			out[i] = widgets.AlignCenter
		case right:
			out[i] = widgets.AlignRight
		default:
			out[i] = widgets.AlignLeft
		}
	}
	return out
}

// splitTableRow splits a pipe-delimited row into trimmed, plain-text cells.
func splitTableRow(line string) ([]string, bool) {
	t := strings.TrimSpace(line)
	if t == "" || !strings.Contains(t, "|") {
		return nil, false
	}
	// Strip one optional leading and trailing pipe (ignoring escaped pipes).
	if strings.HasPrefix(t, "|") {
		t = t[1:]
	}
	if strings.HasSuffix(t, "|") && !strings.HasSuffix(t, `\|`) {
		t = t[:len(t)-1]
	}
	var (
		cells []string
		cur   strings.Builder
	)
	escaped := false
	for _, r := range t {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '|' {
			cells = append(cells, mdPlainCell(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if escaped {
		cur.WriteRune('\\')
	}
	cells = append(cells, mdPlainCell(cur.String()))
	return cells, true
}

// mdPlainCell strips common inline markdown markers for table cell display.
func mdPlainCell(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = mdLinkRE.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	return strings.TrimSpace(s)
}

func hasMarkdownTables(segs []mdSegment) bool {
	for _, seg := range segs {
		if seg.table != nil {
			return true
		}
	}
	return false
}

// tableOptions is the one option set a GFM table split out of a markdown body
// renders with (headers in the accent colour, cells in the text colour, gap
// 2). The measure (markdownHeightWithTablesOpts) and the draw
// (markdownTableNode, mdPart) both build their TextTable from it.
func tableOptions(tbl *mdTable, th Theme) widgets.TextTableOptions {
	return widgets.TextTableOptions{
		Headers:     tbl.headers,
		Rows:        tbl.rows,
		Style:       core.Style{Fg: th.Text},
		HeaderStyle: core.Style{Fg: th.Accent, Bold: true},
		Align:       tbl.align,
		Gap:         2,
	}
}

// markdownTableNode builds a table's node at its parent's full width.
func markdownTableNode(id string, tbl *mdTable, th Theme) *core.Node {
	t := widgets.NewTextTable(id, tableOptions(tbl, th))
	t.Node.Style.Width = core.Percent(100)
	return t.Node
}

// mdPart is one rendered piece of a markdown body: a Markdown widget over a
// text segment, or a TextTable for a GFM table split out of the text. A part
// measures with the widget it draws with, so a body's height model and its
// rendered height cannot disagree. The transcript builds its parts per row
// (newMarkdownNodeWith); the Room stream keeps a row's parts across refreshes
// (room_view_markdown.go).
type mdPart struct {
	md    *widgets.Markdown
	table *widgets.TextTable
}

// node is the part's node.
func (p mdPart) node() *core.Node {
	if p.table != nil {
		return p.table.Node
	}
	return p.md.Node
}

// heightFor is the part's rendered height at width: the widget's own layout
// (a Markdown widget keeps its parsed blocks and its last layout, so an
// unchanged width is a cache hit).
func (p mdPart) heightFor(width int) int {
	if p.table != nil {
		return p.table.HeightFor(width)
	}
	return p.md.HeightFor(width)
}

// markdownParts splits text into its rendered parts: GFM tables become
// TextTables, every other segment a Markdown widget (newMarkdownWidget, the
// cached-measure builder) over opts(segment); blank text segments render
// nothing and get no part. A text without tables is one Markdown widget over
// the whole text.
func markdownParts(id, text string, opts func(string) widgets.MarkdownOptions, th Theme) []mdPart {
	segs := splitMarkdownTables(text)
	if !hasMarkdownTables(segs) {
		return []mdPart{{md: newMarkdownWidget(id, opts(text))}}
	}
	var parts []mdPart
	for i, seg := range segs {
		if seg.table != nil {
			parts = append(parts, mdPart{table: widgets.NewTextTable(fmt.Sprintf("%s.table.%d", id, i), tableOptions(seg.table, th))})
			continue
		}
		if strings.TrimSpace(seg.text) == "" {
			continue
		}
		parts = append(parts, mdPart{md: newMarkdownWidget(fmt.Sprintf("%s.md.%d", id, i), opts(seg.text))})
	}
	if len(parts) == 0 {
		return []mdPart{{md: newMarkdownWidget(id, opts(text))}}
	}
	return parts
}

// markdownPartsNode assembles parts under one column node with every part at
// its full width; a single part is its own node, with no wrapper.
func markdownPartsNode(id string, parts []mdPart) *core.Node {
	if len(parts) == 1 {
		return parts[0].node()
	}
	root := core.NewNode(id)
	root.Style.Direction = core.Column
	for _, p := range parts {
		n := p.node()
		n.Style.Width = core.Percent(100)
		root.AddChild(n)
	}
	return root
}

// markdownHeightOfParts is the height a body built from parts renders to at
// width (never less than one line): the sum of the parts' own layouts.
func markdownHeightOfParts(parts []mdPart, width int) int {
	total := 0
	for _, p := range parts {
		total += p.heightFor(width)
	}
	return max(total, 1)
}

// newMarkdownNode builds a markdown widget, splitting GFM tables into aligned
// TextTable children so tables wrap and align properly.
func (s *Shell) newMarkdownNode(id, text string) *core.Node {
	return s.newMarkdownNodeWith(id, text, s.markdownOpts)
}

// newMarkdownNodeWith is newMarkdownNode with a custom options builder, so a
// thinking block renders markdown in its muted base style.
func (s *Shell) newMarkdownNodeWith(id, text string, opts func(string) widgets.MarkdownOptions) *core.Node {
	parts := markdownParts(id, text, opts, s.theme)
	node := markdownPartsNode(id, parts)
	if len(parts) > 1 {
		node.Style.Width = core.Percent(100)
	}
	return node
}

// markdownHeightWithTables returns the rendered height at width, matching
// newMarkdownNode's segment layout for the assistant option set.
func (s *Shell) markdownHeightWithTables(text string, width int) int {
	return s.markdownHeightWithTablesOpts(text, width, s.markdownOpts)
}

// markdownHeightWithTablesOpts is markdownHeightWithTables for a row rendered
// with newMarkdownNodeWith and the same options builder: every segment is
// measured with the options its widget draws with, so a row's height model and
// its rendered height cannot disagree (code block padding, gutter and wrap
// settings all live in the options). It builds no nodes - the transcript
// measures every row at every layout - so it reaches the same number as
// markdownHeightOfParts through the pure measure helpers.
func (s *Shell) markdownHeightWithTablesOpts(text string, width int, opts func(string) widgets.MarkdownOptions) int {
	segs := splitMarkdownTables(text)
	if !hasMarkdownTables(segs) {
		return widgets.MarkdownHeight(text, width, opts(text))
	}
	total := 0
	for i, seg := range segs {
		if seg.table != nil {
			t := widgets.NewTextTable(fmt.Sprintf("measure.table.%d", i), tableOptions(seg.table, s.theme))
			total += t.HeightFor(width)
			continue
		}
		if strings.TrimSpace(seg.text) == "" {
			continue
		}
		total += widgets.MarkdownHeight(seg.text, width, opts(seg.text))
	}
	if total < 1 {
		total = 1
	}
	return total
}
