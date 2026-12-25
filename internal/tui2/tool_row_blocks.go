package tui2

import (
	"strings"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Structured body items: the tool layer's PresBlocks (styled spans, tables,
// code with a gutter, checklists) mapped onto the width-independent plan.
// Each item keeps a plain-text projection in text so tests, search and the
// diagnostics path can read a row without rendering it.

// toolRoleColor maps a semantic role onto the active theme.
func (s *Shell) toolRoleColor(role toolpkg.Role) core.Color {
	th := s.theme
	switch role {
	case toolpkg.RoleMuted:
		return th.Muted
	case toolpkg.RoleAccent:
		return th.Accent
	case toolpkg.RoleSuccess:
		return th.Success
	case toolpkg.RoleWarning:
		return th.Warning
	case toolpkg.RoleDanger:
		return th.Danger
	default:
		return th.Text
	}
}

func (s *Shell) toolSpanStyle(sp toolpkg.Span) core.Style {
	st := core.Style{Fg: s.toolRoleColor(sp.Role)}
	st.Bold = sp.Bold
	st.Underline = sp.Underline
	return st
}

func spanLineText(line []toolpkg.Span) string {
	var sb strings.Builder
	for _, sp := range line {
		sb.WriteString(sp.Text)
	}
	return sb.String()
}

// blockItems converts presentation blocks into plan items.
func (s *Shell) blockItems(blocks []toolpkg.PresBlock) []toolBodyItem {
	items := make([]toolBodyItem, 0, len(blocks))
	for _, b := range blocks {
		switch b.Kind {
		case toolpkg.BlockText:
			items = append(items, toolBodyItem{kind: toolBodyText, text: truncateToolText(b.Text), tone: s.roleTone(b.Tone)})
		case toolpkg.BlockLabel:
			items = append(items, toolBodyItem{kind: toolBodyLabel, text: b.Text})
		case toolpkg.BlockRich:
			for _, line := range b.Lines {
				items = append(items, toolBodyItem{kind: toolBodyRich, text: spanLineText(line), rich: line})
			}
		case toolpkg.BlockTable:
			if b.Table != nil && len(b.Table.Rows) > 0 {
				items = append(items, toolBodyItem{kind: toolBodyTable, text: b.PlainText(), table: b.Table})
			}
		case toolpkg.BlockCode:
			items = append(items, toolBodyItem{kind: toolBodyCode, text: truncateToolText(b.Text), lang: b.Lang, start: b.Start})
		case toolpkg.BlockDiff:
			items = append(items, toolBodyItem{kind: toolBodyDiff, text: truncateToolText(b.Text)})
		case toolpkg.BlockChecklist:
			for _, it := range b.Items {
				items = append(items, toolBodyItem{kind: toolBodyCheck, text: it.Text, check: it.Status})
			}
		case toolpkg.BlockOutput:
			if len(b.Lines) > 0 {
				items = append(items, toolBodyItem{kind: toolBodyOutput, text: truncateToolText(b.PlainText()), lines: b.Lines})
			}
		case toolpkg.BlockMarkdown:
			if strings.TrimSpace(b.Text) != "" {
				// The tool layer marks the body as prose; whether it renders as
				// markdown is the renderer's call (rendersAsMarkdown). A plain
				// message - typed commands, a pasted log - stays a text item so the
				// preview keeps its line breaks (the markdown parser joins them).
				kind := toolBodyText
				if rendersAsMarkdown(b.Text) {
					kind = toolBodyMarkdown
				}
				items = append(items, toolBodyItem{kind: kind, text: truncateToolText(b.Text), tone: toolBodyToneText})
			}
		}
	}
	return items
}

// toneRole maps a body tone back onto a presentation role for lines that
// carry no status of their own.
func (s *Shell) toneRole(tone toolBodyTone) toolpkg.Role {
	switch tone {
	case toolBodyToneMuted:
		return toolpkg.RoleMuted
	case toolBodyToneDanger:
		return toolpkg.RoleDanger
	default:
		return toolpkg.RoleText
	}
}

func (s *Shell) roleTone(role toolpkg.Role) toolBodyTone {
	switch role {
	case toolpkg.RoleMuted:
		return toolBodyToneMuted
	case toolpkg.RoleDanger:
		return toolBodyToneDanger
	default:
		return toolBodyToneText
	}
}

// --- Height -----------------------------------------------------------------

// itemHeight measures one structured item with the widget that will draw it,
// so VirtualList measurement and drawing can never disagree.
func (s *Shell) itemHeight(item toolBodyItem, cw int) int {
	switch item.kind {
	case toolBodyRich:
		return s.richTextWidget("measure.rich", item.rich).HeightFor(cw)
	case toolBodyCode:
		return s.codeBlockWidget("measure.code", item).HeightFor(cw)
	case toolBodyTable:
		return s.tableWidget("measure.table", item.table).HeightFor(cw)
	case toolBodyCheck:
		return s.checkWidget("measure.check", item).HeightFor(cw)
	case toolBodyOutput:
		// RichText measures text only; the panel's padding narrows the text box.
		return s.outputWidget("measure.output", item).HeightFor(cw - 2*outputPanelPad)
	case toolBodyMarkdown:
		return s.markdownHeightWithTablesOpts(item.text, cw, s.toolMarkdownOpts)
	case toolBodyActions:
		return 1
	default:
		return 0
	}
}

// --- Widgets -----------------------------------------------------------------

func (s *Shell) richTextWidget(id string, line []toolpkg.Span) *widgets.RichText {
	spans := make([]widgets.Span, 0, len(line))
	for _, sp := range line {
		spans = append(spans, widgets.Span{Text: sp.Text, Style: s.toolSpanStyle(sp)})
	}
	rt := widgets.NewRichText(id, widgets.RichTextOptions{
		Spans: spans,
		Style: core.Style{Fg: s.theme.Text},
		Wrap:  textutil.WrapWord,
	})
	rt.Node.Style.Width = core.Percent(100)
	return rt
}

func (s *Shell) codeBlockWidget(id string, item toolBodyItem) *widgets.CodeBlock {
	th := s.theme
	cb := widgets.NewCodeBlock(id, widgets.CodeBlockOptions{
		Code:            item.text,
		Language:        item.lang,
		Style:           core.Style{Fg: th.Text},
		Background:      th.CodeBg,
		LabelStyle:      core.Style{Fg: th.Muted, Bold: true},
		LineNumberStyle: core.Style{Fg: th.Border},
		KeywordStyle:    core.Style{Fg: th.Thinking},
		StringStyle:     core.Style{Fg: th.Success},
		CommentStyle:    core.Style{Fg: th.Muted, Italic: true},
		NumberStyle:     core.Style{Fg: th.Warning},
		HideLabel:       true,
		LineNumbers:     item.start > 0,
		LineNumberStart: item.start,
		Padding:         core.Symmetric(0, 1),
	})
	cb.Node.Style.Width = core.Percent(100)
	return cb
}

func (s *Shell) tableWidget(id string, tbl *toolpkg.Table) *widgets.TextTable {
	th := s.theme
	align := make([]widgets.TextAlign, 0, len(tbl.Align))
	for _, a := range tbl.Align {
		switch a {
		case toolpkg.AlignRight:
			align = append(align, widgets.AlignRight)
		case toolpkg.AlignCenter:
			align = append(align, widgets.AlignCenter)
		default:
			align = append(align, widgets.AlignLeft)
		}
	}
	t := widgets.NewTextTable(id, widgets.TextTableOptions{
		Headers:     tbl.Headers,
		Rows:        tbl.Rows,
		Style:       core.Style{Fg: th.Text},
		HeaderStyle: core.Style{Fg: th.Accent, Bold: true},
		Align:       align,
		Gap:         2,
	})
	styles := make([][]core.Style, len(tbl.CellRoles))
	for i, row := range tbl.CellRoles {
		styles[i] = make([]core.Style, len(row))
		for j, role := range row {
			if role == toolpkg.RoleText {
				continue // zero style falls back to the base style
			}
			styles[i][j] = core.Style{Fg: s.toolRoleColor(role)}
		}
	}
	t.SetCellStyles(styles)
	t.Node.Style.Width = core.Percent(100)
	return t
}

// outputPanelPad is the horizontal padding of an output panel; the panel
// background fills the padded box.
const outputPanelPad = 1

func (s *Shell) outputWidget(id string, item toolBodyItem) *widgets.RichText {
	spans := make([]widgets.Span, 0, len(item.lines)*2)
	for i, line := range item.lines {
		if i > 0 {
			spans = append(spans, widgets.Span{Text: "\n"})
		}
		for _, sp := range line {
			spans = append(spans, widgets.Span{Text: sp.Text, Style: s.toolSpanStyle(sp)})
		}
	}
	if len(spans) == 0 {
		spans = append(spans, widgets.Span{Text: " "})
	}
	rt := widgets.NewRichText(id, widgets.RichTextOptions{
		Spans: spans,
		Style: core.Style{Fg: s.theme.Text, Bg: s.theme.CodeBg},
		Wrap:  textutil.WrapWord,
	})
	rt.Node.Style.Width = core.Percent(100)
	rt.Node.Style.Padding = core.Symmetric(0, outputPanelPad)
	return rt
}

func checkGlyph(status toolpkg.CheckStatus) (glyph string, role toolpkg.Role) {
	switch status {
	case toolpkg.CheckDone:
		return "[x] ", toolpkg.RoleSuccess
	case toolpkg.CheckActive:
		return "[.] ", toolpkg.RoleWarning
	default:
		return "[ ] ", toolpkg.RoleMuted
	}
}

func (s *Shell) checkWidget(id string, item toolBodyItem) *widgets.RichText {
	glyph, role := checkGlyph(item.check)
	textRole := toolpkg.RoleText
	if item.check == toolpkg.CheckDone {
		textRole = toolpkg.RoleMuted
	}
	rt := widgets.NewRichText(id, widgets.RichTextOptions{
		Spans: []widgets.Span{
			{Text: glyph, Style: core.Style{Fg: s.toolRoleColor(role), Bold: item.check == toolpkg.CheckActive}},
			{Text: item.text, Style: core.Style{Fg: s.toolRoleColor(textRole)}},
		},
		Style: core.Style{Fg: s.theme.Text},
		Wrap:  textutil.WrapWord,
	})
	rt.Node.Style.Width = core.Percent(100)
	return rt
}

// addStructuredNode adds the widget for a rich/code/table/checklist item. It
// reports false for the plain kinds so the caller keeps its existing path.
func (s *Shell) addStructuredNode(id string, item toolBodyItem, add func(*core.Node)) bool {
	switch item.kind {
	case toolBodyRich:
		add(s.richTextWidget(id, item.rich).Node)
		return true
	case toolBodyCode:
		if item.text == "" {
			return true
		}
		add(s.codeBlockWidget(id, item).Node)
		return true
	case toolBodyTable:
		add(s.tableWidget(id, item.table).Node)
		return true
	case toolBodyCheck:
		add(s.checkWidget(id, item).Node)
		return true
	case toolBodyOutput:
		add(s.outputWidget(id, item).Node)
		return true
	case toolBodyMarkdown:
		add(s.newMarkdownNodeWith(id, item.text, s.toolMarkdownOpts))
		return true
	}
	return false
}

// argsBlockItems renders a call's arguments through ArgBlocks, skipping keys
// the category already shows in its header/meta line.
func (s *Shell) argsBlockItems(t *ToolState, hide map[string]bool) []toolBodyItem {
	fields := toolpkg.DescribeToolArgs(t.Name, t.Args)
	kept := make([]toolpkg.ArgField, 0, len(fields))
	for _, f := range fields {
		if hide[f.Key] {
			continue
		}
		kept = append(kept, f)
	}
	return s.blockItems(toolpkg.ArgBlocks(kept))
}

// commandCodeItems renders the shell command a row runs as an `sh` code block
// when the header does not already show it in full: a leading `# comment` the
// header carries is dropped, and a single-line command that the header shows
// verbatim yields nothing.
func (s *Shell) commandCodeItems(t *ToolState) []toolBodyItem {
	raw := strings.TrimSpace(toolCommandRaw(t.Args))
	if raw == "" {
		return nil
	}
	header := toolpkg.DescribeTool(t.Name, t.Args).DisplayName
	lines := strings.Split(raw, "\n")
	if first := strings.TrimSpace(lines[0]); strings.HasPrefix(first, "#") {
		comment := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(first, "#"), " "))
		if comment != "" && comment == header {
			lines = lines[1:]
			for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
				lines = lines[1:]
			}
		}
	}
	body := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	if body == "" {
		return nil
	}
	if !strings.Contains(body, "\n") && compactOneLine(body, 1<<30) == compactOneLine(header, 1<<30) {
		return nil
	}
	return []toolBodyItem{{kind: toolBodyCode, text: body, lang: "sh"}}
}

// resultBlockItems renders a result through the per-family parsers; when no
// family parser knows the tool it returns nil so the caller keeps the generic
// labelled raw-result section. An unstructured text result keeps the muted
// "result" label so the output is visually separated from the argument fields
// above it; tables, code blocks and styled lines separate themselves. Callers
// that already add an "output" label pass withLabel=false.
func (s *Shell) resultBlockItems(t *ToolState) []toolBodyItem {
	return s.resultBlockItemsOpts(t, true)
}

func (s *Shell) resultBlockItemsOpts(t *ToolState, withLabel bool) []toolBodyItem {
	if strings.TrimSpace(t.Result) == "" {
		return nil
	}
	blocks, ok := toolpkg.ResultBlocks(t.Name, t.Args, t.Result, t.IsError)
	if !ok {
		return nil
	}
	items := s.blockItems(blocks)
	if withLabel && allPlainText(blocks) {
		items = append([]toolBodyItem{{kind: toolBodyLabel, text: s.trUI("result")}}, items...)
	}
	return items
}

func allPlainText(blocks []toolpkg.PresBlock) bool {
	for _, b := range blocks {
		if b.Kind != toolpkg.BlockText && b.Kind != toolpkg.BlockDiff {
			return false
		}
	}
	return len(blocks) > 0
}

// jsonStringify is only used by tests to inspect a line's spans.
func (item toolBodyItem) richText() string {
	return spanLineText(item.rich)
}
