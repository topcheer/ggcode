package tui2

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// The tool-row renderer lives here: category glyphs, the collapsed header
// suffix (status/duration/expand affordance) and the expanded body plan.
// entry.go delegates its EntryTool branches to these helpers so that
// VirtualList height measurement and row drawing always derive from the same
// width-independent plan.

// Category glyphs. All are single-width, monochrome Unicode symbols (never
// emoji) so alignment stays stable across terminal fonts; the row's state is
// conveyed by color and by the header suffix, not by swapping the glyph.
const (
	toolGlyphRead    = "\u25a4" // ▤
	toolGlyphEdit    = "\u270e" // ✎
	toolGlyphSearch  = "\u2315" // ⌕
	toolGlyphCommand = "$"
	toolGlyphWeb     = "\u25c8" // ◈
	toolGlyphAgent   = "\u25c6" // ◆
	toolGlyphGeneric = "\u25cf" // ●
)

// toolCategoryGlyph maps a category to its gutter glyph.
func toolCategoryGlyph(category toolpkg.ToolCategory) string {
	switch category {
	case toolpkg.ToolCategoryRead:
		return toolGlyphRead
	case toolpkg.ToolCategoryEdit:
		return toolGlyphEdit
	case toolpkg.ToolCategorySearch:
		return toolGlyphSearch
	case toolpkg.ToolCategoryCommand:
		return toolGlyphCommand
	case toolpkg.ToolCategoryWeb:
		return toolGlyphWeb
	case toolpkg.ToolCategoryAgent:
		return toolGlyphAgent
	default:
		return toolGlyphGeneric
	}
}

// toolCategory resolves the presentation category of a tool row.
func (s *Shell) toolCategory(e *Entry) toolpkg.ToolCategory {
	if e == nil || e.Kind != EntryTool {
		return toolpkg.ToolCategoryGeneric
	}
	return toolpkg.CategoryOf(e.Tool.Name)
}

// toolMarkerGlyph returns the category glyph shown in the left gutter.
func (s *Shell) toolMarkerGlyph(e *Entry) string {
	return toolCategoryGlyph(s.toolCategory(e))
}

// toolHeaderSuffix renders the collapsed-row suffix in priority order:
// failed > cancelled > running <elapsed> > <duration>, then the preview
// summary. A collapsed row whose body exceeds the preview advertises the rest
// as "+N lines" with a "click" hint; a body that fits stays bare because the
// row itself is already the click target (alt+e toggles it too). Only chrome
// text goes through trUI; labels stay verbatim.
func (s *Shell) toolHeaderSuffix(e *Entry) string {
	if e == nil || e.Kind != EntryTool {
		return ""
	}
	t := &e.Tool
	spawn := spawnAgentIDFromTool(*t) != ""
	parts := make([]string, 0, 4)
	switch {
	case t.IsError:
		parts = append(parts, s.trUI("failed"))
	case t.Cancelled:
		parts = append(parts, s.trUI("cancelled"))
	case t.Running:
		status := s.trUI("running")
		if elapsed := formatToolDuration(toolElapsed(t, time.Now())); elapsed != "" {
			status += " " + elapsed
		}
		if t.Paused {
			status += " · ⏸ " + s.trUI("paused")
		}
		parts = append(parts, status)
		if preview := toolOutputPreview(toolShownOutput(t)); preview != "" {
			parts = append(parts, "\u25b8 "+preview)
		}
	default:
		if d := formatToolDuration(t.Duration); d != "" {
			parts = append(parts, d)
		}
	}
	if !spawn {
		if hidden := s.toolBodyHiddenLines(e); hidden > 0 {
			parts = append(parts, fmt.Sprintf("+%d %s", hidden, s.toolCountLabel(hidden, "line", "lines")), "click")
		}
	}
	// Spawn rows open the live agent panel on click, so their affordance stays
	// the historical "click".
	if spawn {
		parts = append(parts, "click")
	}
	if len(parts) == 0 {
		return ""
	}
	return " \u00b7 " + strings.Join(parts, " \u00b7 ")
}

// toolElapsed returns the elapsed time for a running tool, or the frozen
// duration once finished. Zero means "unknown" (for example restored history).
func toolElapsed(t *ToolState, now time.Time) time.Duration {
	if t == nil {
		return 0
	}
	if t.Running {
		if t.StartedAt.IsZero() {
			return 0
		}
		if elapsed := now.Sub(t.StartedAt); elapsed > 0 {
			return elapsed
		}
		return 0
	}
	return t.Duration
}

// toolDurationSince returns now-started when a start time is known, otherwise
// zero (unknown timing is never rendered).
func toolDurationSince(started, now time.Time) time.Duration {
	if started.IsZero() {
		return 0
	}
	if elapsed := now.Sub(started); elapsed > 0 {
		return elapsed
	}
	return 0
}

// refreshRunningToolRows rebuilds only the rows whose live elapsed time is
// visible. It runs once per second from the elapsed ticker started alongside
// the status spinner, so a long tool call updates without touching the rest of
// the transcript.
func (s *Shell) refreshRunningToolRows() {
	if s.list == nil {
		return
	}
	for i, e := range s.entries {
		if e.Kind != EntryTool || !e.Tool.Running || e.Tool.StartedAt.IsZero() {
			continue
		}
		s.list.Refresh(i)
	}
}

// formatToolDuration renders a tool duration compactly: "<0.1s", "0.4s",
// "12s", "1m12s". Zero (unknown) renders as an empty string so rows without
// timing data never show a fabricated value, and sub-100ms calls floor to
// "<0.1s" so in-process tools never display a meaningless "0.0s".
func formatToolDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < 100*time.Millisecond {
		return "<0.1s"
	}
	if d < 10*time.Second {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	seconds := int((d + 500*time.Millisecond) / time.Second)
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	return fmt.Sprintf("%dm%ds", seconds/60, seconds%60)
}

// toolBodyItemKind identifies how one expanded-body item is drawn. Text-like
// kinds (meta/text/rich/code/output/diff) can be cut to a line budget for the
// collapsed preview; label/table/check are atomic and are either shown whole
// or hidden.
type toolBodyItemKind uint8

const (
	// toolBodyMeta is a muted information line (path/line-count, exit status,
	// search summary). It wraps at the content width.
	toolBodyMeta toolBodyItemKind = iota
	// toolBodyLabel is a muted one-line section label ("args", "output").
	toolBodyLabel
	// toolBodyText is body text (file content, command output, raw result).
	// It wraps and is colored by tone.
	toolBodyText
	// toolBodyDiff is unified diff text: one visual line per diff line
	// (widgets.Diff with Wrap disabled), colored add/del/hunk.
	toolBodyDiff
	// toolBodyRich is one line of styled spans (label + coloured value, a
	// search hit, a status row) drawn with widgets.RichText.
	toolBodyRich
	// toolBodyTable is an aligned table with per-cell styles.
	toolBodyTable
	// toolBodyCode is highlighted code, optionally with a line-number gutter
	// starting at start.
	toolBodyCode
	// toolBodyCheck is one checklist row.
	toolBodyCheck
	// toolBodyOutput is a panel of styled lines (terminal-like tool output).
	toolBodyOutput
	// toolBodyMarkdown is prose the model wrote for a reader (a message, a
	// task brief) that carries markdown syntax: text is the raw markdown, drawn
	// with the markdown widget in the tool tone (toolMarkdownOpts) and measured
	// with it. A prose body without markdown syntax is a toolBodyText item
	// instead (blockItems), so its line breaks survive the parser's soft-break
	// join.
	toolBodyMarkdown
	// toolBodyActions is a running row's clickable affordance line (pause /
	// full output / abort, PR-R1b); one row high, never cut.
	toolBodyActions
)

// toolBodyTone selects the foreground color of a text item.
type toolBodyTone uint8

const (
	toolBodyToneText toolBodyTone = iota
	toolBodyToneMuted
	toolBodyToneDanger
)

// toolBodyItem is one element of a tool row's expanded body. Items are
// width-independent: heights are computed on demand by toolBodyHeight. The
// structured kinds (rich/table/code/check) carry the tool layer's data so the
// renderer maps them onto widgets; text always holds the plain projection.
type toolBodyItem struct {
	kind  toolBodyItemKind
	text  string
	tone  toolBodyTone
	rich  []toolpkg.Span
	lines [][]toolpkg.Span // toolBodyOutput
	lang  string
	start int
	table *toolpkg.Table
	check toolpkg.CheckStatus
	// follow marks a running row's streamed-tail item: the width-dependent
	// plan cuts it to the newest lines (toolFollowLines) instead of its head.
	follow bool
}

// --- Expanded body plan -----------------------------------------------------

// toolBodyFlags packs the ToolState bits that shape the body plan.
const (
	toolBodyFlagError uint8 = 1 << iota
	toolBodyFlagCancelled
	toolBodyFlagRunning
	toolBodyFlagPaused
)

func toolBodyFlags(t *ToolState) uint8 {
	var f uint8
	if t.IsError {
		f |= toolBodyFlagError
	}
	if t.Cancelled {
		f |= toolBodyFlagCancelled
	}
	if t.Running {
		f |= toolBodyFlagRunning
	}
	if t.Paused {
		f |= toolBodyFlagPaused
	}
	return f
}

// toolBodyCache memoizes a built plan together with the exact inputs it was
// built from.
type toolBodyCache struct {
	name, args, result, lang string
	output                   string
	flags                    uint8
	items                    []toolBodyItem
}

// uiLanguage returns the active UI language under the language lock.
func (s *Shell) uiLanguage() string {
	if s == nil {
		return ""
	}
	s.languageMu.RLock()
	lang := s.language
	s.languageMu.RUnlock()
	return lang
}

// toolBodyItems returns the cached, width-independent expanded-body plan for a
// tool row. Both toolBodyHeight and addToolBodyNodes consume this plan so the
// VirtualList measurement always matches the drawn lines.
//
// Validity is checked by comparing the inputs field by field instead of
// rebuilding a concatenated key string on every measure pass: Go compares
// string lengths before their bytes, so an unchanged row costs no allocation,
// while streamed argument updates and /language switches still rebuild the
// plan (its chrome is translated).
func (s *Shell) toolBodyItems(e *Entry) []toolBodyItem {
	if e == nil || e.Kind != EntryTool {
		return nil
	}
	t := &e.Tool
	lang := s.uiLanguage()
	flags := toolBodyFlags(t)
	c := &e.toolBody
	// output is the text the row shows (the live tail, or the paused snapshot),
	// so a paused row does not rebuild on every streamed batch. The "+N lines"
	// sign is not part of the key: the actions node is built live from the
	// entry on every measure pass (tool_row_actions.go), so the plan does not
	// need a rebuild when only the count moved.
	if len(c.items) > 0 && c.name == t.Name && c.args == t.Args && c.result == t.Result && c.output == toolShownOutput(t) && c.flags == flags && c.lang == lang {
		return c.items
	}
	items := s.buildToolBodyItems(e)
	e.toolBody = toolBodyCache{name: t.Name, args: t.Args, result: t.Result, output: toolShownOutput(t), lang: lang, flags: flags, items: items}
	e.toolPlanOK = false
	return items
}

func (s *Shell) buildToolBodyItems(e *Entry) []toolBodyItem {
	t := &e.Tool
	var items []toolBodyItem
	switch s.toolCategory(e) {
	case toolpkg.ToolCategoryRead:
		items = s.readToolBodyItems(t)
	case toolpkg.ToolCategoryEdit:
		items = s.editToolBodyItems(t)
	case toolpkg.ToolCategorySearch:
		items = s.searchToolBodyItems(t)
	case toolpkg.ToolCategoryCommand:
		items = s.commandToolBodyItems(t)
	case toolpkg.ToolCategoryWeb:
		items = s.webToolBodyItems(t)
	default:
		items = s.genericToolBodyItems(t)
	}
	// A running row leads with its affordance line (pause / full output / abort,
	// PR-R1b) so the collapsed preview shows it too.
	if t.Running {
		items = append([]toolBodyItem{s.toolRunningActionsItem(t)}, items...)
	}
	return items
}

// toolBodyTextTone colors result text: failures red, cancelled rows dimmed,
// everything else the regular transcript color.
func toolBodyTextTone(t *ToolState) toolBodyTone {
	switch {
	case t.IsError:
		return toolBodyToneDanger
	case t.Cancelled:
		return toolBodyToneMuted
	default:
		return toolBodyToneText
	}
}

// toolBodyEmptyItem renders the "waiting"/"no output" placeholder so an
// expanded row is never a blank block.
func (s *Shell) toolBodyEmptyItem(t *ToolState) toolBodyItem {
	if t.Finished && strings.TrimSpace(t.Result) == "" {
		// Returned in a concurrent batch; the processed result is still on
		// its way (call order) - not "no output".
		return toolBodyItem{kind: toolBodyText, text: s.trUI("waiting for result…"), tone: toolBodyToneMuted}
	}
	if t.Running {
		// Live output of the running call (S1#39): the streamed tail until
		// the result arrives. The plan cuts it to the newest lines at the row's
		// width (PR-R1b follow view); a paused row shows its snapshot instead.
		if out := toolShownOutput(t); strings.TrimSpace(out) != "" {
			return toolBodyItem{kind: toolBodyText, text: out, tone: toolBodyToneMuted, follow: true}
		}
		return toolBodyItem{kind: toolBodyText, text: s.trUI("waiting for result…"), tone: toolBodyToneMuted}
	}
	return toolBodyItem{kind: toolBodyText, text: s.trUI("no output"), tone: toolBodyToneMuted}
}

// toolCountLabel picks the singular/plural chrome label for a count.
func (s *Shell) toolCountLabel(n int, singular, plural string) string {
	if n == 1 {
		return s.trUI(singular)
	}
	return s.trUI(plural)
}

// toolResultSection appends the labelled raw-result section used by the
// generic fallback and by failed edit previews (error detail must stay
// visible). Multi-line text becomes an output panel.
func (s *Shell) toolResultSection(t *ToolState, text string) []toolBodyItem {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return []toolBodyItem{s.toolBodyEmptyItem(t)}
	}
	tone := toolBodyTextTone(t)
	body := toolBodyItem{kind: toolBodyText, text: truncateToolText(text), tone: tone}
	if strings.Contains(text, "\n") {
		body = toolBodyItem{kind: toolBodyOutput, text: truncateToolText(text), lines: toolpkg.TerminalLines(truncateToolText(text), s.toneRole(tone))}
	}
	return []toolBodyItem{{kind: toolBodyLabel, text: s.trUI("result")}, body}
}

func (s *Shell) readToolBodyItems(t *ToolState) []toolBodyItem {
	items := make([]toolBodyItem, 0, 2)
	if meta := s.readToolMeta(t); meta != "" {
		items = append(items, toolBodyItem{kind: toolBodyMeta, text: meta, tone: toolBodyToneMuted})
	}
	items = append(items, s.argsToolBodyItems(t, readArgHide)...)
	if strings.TrimSpace(t.Result) == "" {
		return append(items, s.toolBodyEmptyItem(t))
	}
	if structured := s.resultBlockItems(t); structured != nil {
		return append(items, structured...)
	}
	items = append(items, toolBodyItem{
		kind: toolBodyText,
		text: truncateToolText(t.Result),
		tone: toolBodyTextTone(t),
	})
	return items
}

// readToolMeta summarizes the read target: "path · 120 lines".
func (s *Shell) readToolMeta(t *ToolState) string {
	path := toolPathFromArgs(t.Args)
	lines := countToolTextLines(t.Result)
	switch {
	case path != "" && lines > 0:
		return fmt.Sprintf("%s \u00b7 %d %s", path, lines, s.toolCountLabel(lines, "line", "lines"))
	case path != "":
		return path
	case lines > 0:
		return fmt.Sprintf("%d %s", lines, s.toolCountLabel(lines, "line", "lines"))
	}
	return ""
}

func (s *Shell) editToolBodyItems(t *ToolState) []toolBodyItem {
	label, diff, ok := toolDiffPreview(t.Name, t.Args)
	if !ok || strings.TrimSpace(diff) == "" || diffLineCount(diff) == 0 {
		// No structured diff available (for example batch_replace): keep the
		// generic args/result view so no information is lost.
		return s.genericToolBodyItems(t)
	}
	added, removed := toolDiffStat(diff)
	meta := strings.TrimSpace(label)
	if meta == "" {
		meta = toolDisplayLabel(t.Name, t.Args)
	}
	if added > 0 || removed > 0 {
		meta = fmt.Sprintf("%s \u00b7 +%d \u2212%d", meta, added, removed)
	}
	items := []toolBodyItem{{kind: toolBodyMeta, text: meta, tone: toolBodyToneMuted}}
	items = append(items, s.argsToolBodyItems(t, editArgHide)...)
	items = append(items, toolBodyItem{kind: toolBodyDiff, text: diff})
	if t.IsError {
		// The diff shows what was attempted; the error text explains why it
		// failed, so both stay visible.
		items = append(items, s.toolResultSection(t, t.Result)...)
	}
	return items
}

func (s *Shell) searchToolBodyItems(t *ToolState) []toolBodyItem {
	items := make([]toolBodyItem, 0, 2)
	if meta := s.searchToolMeta(t); meta != "" {
		tone := toolBodyToneMuted
		if t.IsError {
			tone = toolBodyToneDanger
		}
		items = append(items, toolBodyItem{kind: toolBodyMeta, text: meta, tone: tone})
	}
	items = append(items, s.argsToolBodyItems(t, searchArgHide)...)
	if strings.TrimSpace(t.Result) == "" {
		return append(items, s.toolBodyEmptyItem(t))
	}
	if structured := s.resultBlockItems(t); structured != nil {
		return append(items, structured...)
	}
	items = append(items, toolBodyItem{
		kind: toolBodyText,
		text: truncateToolText(t.Result),
		tone: toolBodyTextTone(t),
	})
	return items
}

// searchToolMeta summarizes match/file counts, and states zero hits
// explicitly instead of leaving the expansion ambiguous. A running search with
// no result yet shows no summary: the waiting placeholder covers it instead of
// a premature "0 matches".
func (s *Shell) searchToolMeta(t *ToolState) string {
	if t.IsError || (t.Running && strings.TrimSpace(t.Result) == "") {
		return ""
	}
	matches, files := toolSearchStats(t.Result)
	if matches == 0 || toolSearchZeroResult(t.Result) {
		return fmt.Sprintf("0 %s \u00b7 %s", s.trUI("matches"), s.trUI("no matches"))
	}
	switch strings.ToLower(strings.TrimSpace(t.Name)) {
	case "glob":
		return fmt.Sprintf("%d %s", matches, s.toolCountLabel(matches, "file", "files"))
	case "code_search":
		// Semantic search ranks files; its header/footer lines are not hits.
		if n, ok := codeSearchRankedFiles(t.Result); ok {
			return fmt.Sprintf("%d %s", n, s.toolCountLabel(n, "file", "files"))
		}
	}
	return fmt.Sprintf("%d %s \u00b7 %d %s",
		matches, s.toolCountLabel(matches, "match", "matches"),
		files, s.toolCountLabel(files, "file", "files"))
}

func (s *Shell) commandToolBodyItems(t *ToolState) []toolBodyItem {
	items := make([]toolBodyItem, 0, 4)
	items = append(items, s.commandCodeItems(t)...)
	items = append(items, s.argsToolBodyItems(t, commandArgHide)...)
	if status, ok := toolExitStatus(t.Result); ok {
		tone := toolBodyToneMuted
		if status != 0 {
			tone = toolBodyToneDanger
		}
		items = append(items, toolBodyItem{
			kind: toolBodyMeta,
			text: fmt.Sprintf("%s %d", s.trUI("exit status"), status),
			tone: tone,
		})
	}
	items = append(items, toolBodyItem{kind: toolBodyLabel, text: s.trUI("output")})
	if strings.TrimSpace(t.Result) == "" {
		return append(items, s.toolBodyEmptyItem(t))
	}
	if structured := s.resultBlockItemsOpts(t, false); structured != nil {
		return append(items, structured...)
	}
	items = append(items, toolBodyItem{
		kind: toolBodyText,
		text: truncateToolText(t.Result),
		tone: toolBodyTextTone(t),
	})
	return items
}

func (s *Shell) webToolBodyItems(t *ToolState) []toolBodyItem {
	items := s.argsToolBodyItems(t, nil)
	if strings.TrimSpace(t.Result) == "" {
		if len(items) == 0 {
			return []toolBodyItem{s.toolBodyEmptyItem(t)}
		}
		return items
	}
	if structured := s.resultBlockItems(t); structured != nil {
		return append(items, structured...)
	}
	first, rest := splitToolFirstLine(t.Result)
	items = append(items, toolBodyItem{kind: toolBodyMeta, text: compactOneLine(first, 120), tone: toolBodyToneMuted})
	if strings.TrimSpace(rest) != "" {
		items = append(items, toolBodyItem{
			kind: toolBodyText,
			text: truncateToolText(rest),
			tone: toolBodyTextTone(t),
		})
	}
	return items
}

func (s *Shell) genericToolBodyItems(t *ToolState) []toolBodyItem {
	var hide map[string]bool
	if strings.TrimSpace(t.Name) == "todo_write" {
		hide = todoArgHide
	}
	items := s.argsToolBodyItems(t, hide)
	if structured := s.resultBlockItems(t); structured != nil {
		return append(items, structured...)
	}
	if result := toolResultDisplay(*t); strings.TrimSpace(result) != "" {
		items = append(items, s.toolResultSection(t, result)...)
	}
	if len(items) == 0 {
		items = append(items, s.toolBodyEmptyItem(t))
	}
	return items
}

// Keys each category already surfaces in its header or meta line. The args
// section only adds what is not visible yet (flags, limits, scopes...), so a
// row never repeats itself.
var (
	readArgHide    = map[string]bool{"file_path": true, "path": true, "directory": true, "files": true}
	editArgHide    = map[string]bool{"file_path": true, "path": true, "files": true, "old_text": true, "new_text": true, "replacement": true, "oldText": true, "newText": true, "old_string": true, "new_string": true}
	searchArgHide  = map[string]bool{"pattern": true, "query": true}
	commandArgHide = map[string]bool{"command": true, "cmd": true, "description": true}
	// todoArgHide drops the raw todos document: the result checklist renders
	// the same list, and the JSON block would otherwise push it behind the
	// collapsed preview.
	todoArgHide = map[string]bool{"todos": true}
)

// argsToolBodyItems renders a call's arguments as labelled fields (see
// toolpkg.DescribeToolArgs / ArgBlocks): "Pattern  needle", "After  3", "Ignore
// case", and for long or nested values a muted summary followed by the body
// (plain text, or a highlighted code block for commands, file content and JSON).
// Keys in hide are skipped. Short values are regular text; flags and summaries
// are muted so the eye lands on the values.
func (s *Shell) argsToolBodyItems(t *ToolState, hide map[string]bool) []toolBodyItem {
	return s.argsBlockItems(t, hide)
}

// --- Plan extraction helpers ------------------------------------------------

// toolPathArgsRaw covers the path-bearing argument shapes of the read tools.
type toolPathArgsRaw struct {
	FilePath  string          `json:"file_path"`
	Path      string          `json:"path"`
	Directory string          `json:"directory"`
	Files     json.RawMessage `json:"files"`
}

// toolPathFromArgs extracts the primary target path from tool arguments.
func toolPathFromArgs(args string) string {
	raw := strings.TrimSpace(args)
	if raw == "" {
		return ""
	}
	var parsed toolPathArgsRaw
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ""
	}
	if path := firstApprovalPath(parsed.FilePath, parsed.Path); path != "" {
		return path
	}
	if path := strings.TrimSpace(parsed.Directory); path != "" {
		return path
	}
	if len(parsed.Files) > 0 {
		var files []struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(parsed.Files, &files); err == nil && len(files) > 0 {
			return strings.TrimSpace(files[0].Path)
		}
	}
	return ""
}

// toolCommandArgsRaw covers the command argument shapes of the shell tools.
type toolCommandArgsRaw struct {
	Command string `json:"command"`
	Cmd     string `json:"cmd"`
}

// toolCommandRaw returns the command text as written (multi-line).
func toolCommandRaw(args string) string {
	raw := strings.TrimSpace(args)
	if raw == "" {
		return ""
	}
	var parsed toolCommandArgsRaw
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(firstApprovalPath(parsed.Command, parsed.Cmd))
}

// toolCommandFromArgs returns the command line, compacted to a single line.
func toolCommandFromArgs(args string) string {
	raw := strings.TrimSpace(args)
	if raw == "" {
		return ""
	}
	var parsed toolCommandArgsRaw
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ""
	}
	cmd := firstApprovalPath(parsed.Command, parsed.Cmd)
	if cmd == "" {
		return ""
	}
	return compactOneLine(cmd, 200)
}

// countToolTextLines counts the non-empty trailing-trimmed lines of a result.
func countToolTextLines(text string) int {
	trimmed := strings.TrimRight(text, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

// toolSearchStats counts result lines and distinct files for the search
// family. Line shapes it understands:
//
//	path:line:content   grep / search_files / lsp hits (count mode: path:count)
//	path-line-content   ripgrep context lines (-A/-B/-C); never counted as
//	                    extra matches when the file also has a hit
//	--                  ripgrep group separator (ignored)
//	anything else       plain path lists (glob) and notices
//
// A colon right after a Windows drive letter ("C:\src\a.go:12") belongs to
// the path, not to the separator.
func toolSearchStats(result string) (matches, files int) {
	type row struct {
		path    string
		context bool
	}
	var (
		rows     []row
		hitPaths = make(map[string]bool)
	)
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "--" {
			continue
		}
		kind, path := classifySearchLine(line)
		if kind == searchLineHit {
			hitPaths[path] = true
		}
		rows = append(rows, row{path: path, context: kind == searchLineContext})
	}
	seen := make(map[string]bool, len(hitPaths))
	for _, r := range rows {
		if r.context && hitPaths[r.path] {
			continue
		}
		matches++
		seen[r.path] = true
	}
	return matches, len(seen)
}

type searchLineKind uint8

const (
	searchLinePlain searchLineKind = iota
	searchLineHit
	searchLineContext
)

// classifySearchLine parses one result line of the search family into its
// kind and file path. Context lines often carry URLs or clock times in their
// content ("host:8080", "12:30"), so a context separator that appears before
// the first hit separator wins.
func classifySearchLine(line string) (searchLineKind, string) {
	hitIdx := searchLineSeparator(line, ':')
	ctxIdx := searchLineSeparator(line, '-')
	switch {
	case ctxIdx >= 0 && (hitIdx < 0 || ctxIdx < hitIdx):
		return searchLineContext, line[:ctxIdx]
	case hitIdx >= 0:
		return searchLineHit, line[:hitIdx]
	}
	return searchLinePlain, line
}

// searchLineSeparator returns the index of the first sep that starts a
// numeric field ("path:12:...", "path-12-...", "path:12"), or -1. A colon
// right after a Windows drive letter belongs to the path and is skipped.
func searchLineSeparator(line string, sep byte) int {
	start := 0
	if sep == ':' && len(line) > 2 && line[1] == ':' && (line[2] == '\\' || line[2] == '/') {
		start = 2
	}
	for i := start; i < len(line); i++ {
		if line[i] != sep {
			continue
		}
		j := i + 1
		for j < len(line) && line[j] >= '0' && line[j] <= '9' {
			j++
		}
		if j == i+1 {
			continue
		}
		// The number must be delimited (":" or " " after a hit line number,
		// "-" after a context line number) or end the line (count mode).
		if j == len(line) || line[j] == ':' || line[j] == sep || line[j] == ' ' {
			return i
		}
	}
	return -1
}

// toolSearchZeroResult recognizes the common "nothing matched" phrasings so
// the summary can state zero hits instead of counting the notice as a match.
func toolSearchZeroResult(result string) bool {
	lower := strings.ToLower(strings.TrimSpace(result))
	for _, hint := range []string{"no matches", "no files matched", "no results", "0 matches", "no files found"} {
		if strings.HasPrefix(lower, hint) {
			return true
		}
	}
	return false
}

// codeSearchRankedFiles extracts the result count from code_search's
// "Ranked N file(s) by relevance" header so the summary reports files instead
// of counting the header, list and footer lines as matches.
func codeSearchRankedFiles(result string) (int, bool) {
	for _, line := range strings.Split(result, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(lower, "ranked ") {
			return parseIntAfter(lower, "ranked ")
		}
	}
	return 0, false
}

// toolExitStatus extracts an exit code from the command result text:
// "Command failed: exit status 2" or "[Exit Code] 127: ...". Only those two
// result lines are trusted, so arbitrary command output that happens to
// mention an exit status is not misread. ok is false when the text carries no
// parseable code, so we never fabricate a zero.
func toolExitStatus(result string) (status int, ok bool) {
	for _, line := range strings.Split(result, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(lower, "command failed:"):
			if value, found := parseIntAfter(lower, "exit status "); found {
				return value, true
			}
		case strings.HasPrefix(lower, "[exit code]"):
			if value, found := parseIntAfter(lower, "[exit code] "); found {
				return value, true
			}
		}
	}
	return 0, false
}

func parseIntAfter(line, marker string) (int, bool) {
	idx := strings.Index(strings.ToLower(line), marker)
	if idx < 0 {
		return 0, false
	}
	rest := line[idx+len(marker):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	value, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 0, false
	}
	return value, true
}

// toolDiffStat counts added/removed lines in unified diff text, ignoring the
// "+++"/"---" file headers.
func toolDiffStat(diff string) (added, removed int) {
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}

// splitToolFirstLine splits a result into its first line and the remainder.
func splitToolFirstLine(text string) (first, rest string) {
	text = strings.TrimRight(text, "\n")
	if idx := strings.Index(text, "\n"); idx >= 0 {
		return text[:idx], text[idx+1:]
	}
	return text, ""
}

// diffLineCount mirrors widgets.Diff's no-wrap layout so the measured height
// equals the drawn line count.
func diffLineCount(text string) int {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if text == "" {
		return 0
	}
	text = strings.TrimSuffix(text, "\n")
	return strings.Count(text, "\n") + 1
}

// --- Height and drawing -----------------------------------------------------

// --- Preview plan ------------------------------------------------------------

// toolPreviewLines is the maximum body height a collapsed tool row shows; the
// rest stays behind the row's click target, summarised in the header.
const toolPreviewLines = 12

// toolBodyPlan is the width-dependent projection of a tool body: the items to
// draw and the number of lines a collapsed preview keeps hidden. height is
// always the sum of the drawn items' measured heights, so VirtualList
// measurement and drawing cannot disagree.
type toolBodyPlan struct {
	items  []toolBodyItem
	hidden int
	height int
}

// toolBodyPlanFor returns the (cached) plan of a tool row at content width cw:
// the full item list when expanded, otherwise the preview capped at
// toolPreviewLines lines.
func (s *Shell) toolBodyPlanFor(e *Entry, cw int) toolBodyPlan {
	if cw < 1 {
		cw = 1
	}
	expanded := e.Tool.Expanded
	// Validate the item plan before trusting the cached projection: a rebuild
	// (streamed args, an arriving result, a state flag, a language switch)
	// resets toolPlanOK, and that reset must happen on every access - the
	// plan cache alone cannot see those inputs change at a constant width.
	s.toolBodyItems(e)
	if e.toolPlanOK && e.toolPlanCW == cw && e.toolPlanExp == expanded {
		return e.toolPlan
	}
	p := s.buildToolBodyPlan(e, cw, expanded)
	e.toolPlan, e.toolPlanCW, e.toolPlanExp, e.toolPlanOK = p, cw, expanded, true
	return p
}

// toolItemHeight measures one item with the widget that draws it.
func (s *Shell) toolItemHeight(item toolBodyItem, cw int) int {
	if h := s.itemHeight(item, cw); h > 0 {
		return h
	}
	return item.height(cw)
}

// toolBodyPartial reports whether an item can be cut to a line budget.
func toolBodyPartial(kind toolBodyItemKind) bool {
	switch kind {
	case toolBodyMeta, toolBodyText, toolBodyRich, toolBodyCode, toolBodyOutput, toolBodyDiff, toolBodyMarkdown:
		return true
	}
	return false
}

func (s *Shell) buildToolBodyPlan(e *Entry, cw int, expanded bool) toolBodyPlan {
	p := toolBodyPlan{}
	// The follow marker becomes the hint + newest-lines tail at this width;
	// every other item projects to itself.
	plan := s.toolBodyItems(e)
	items := make([]toolBodyItem, 0, len(plan)+1)
	for _, item := range plan {
		items = append(items, s.projectToolBodyItem(item, cw)...)
	}
	if expanded {
		p.items = items
		for _, item := range items {
			p.height += s.toolItemHeight(item, cw)
		}
		return p
	}
	budget := toolPreviewLines
	for i, item := range items {
		full := s.toolItemHeight(item, cw)
		if full <= 0 {
			p.items = append(p.items, item)
			continue
		}
		// A label only earns its line when the section it titles can show at
		// least a first line below it; otherwise the label is hidden too.
		if item.kind == toolBodyLabel && i+1 < len(items) && budget >= 1 {
			next := items[i+1]
			need := 1
			if !toolBodyPartial(next.kind) {
				need = s.toolItemHeight(next, cw)
			}
			if budget < 1+need {
				p.hidden += s.hiddenToolBodyHeight(items[i:], cw)
				return p
			}
		}
		if full <= budget {
			p.items = append(p.items, item)
			p.height += full
			budget -= full
			continue
		}
		if budget > 0 && toolBodyPartial(item.kind) {
			part := s.truncateToolBodyItem(item, cw, budget)
			if h := s.toolItemHeight(part, cw); h > 0 {
				p.items = append(p.items, part)
				p.height += h
				p.hidden += max(0, full-h)
				p.hidden += s.hiddenToolBodyHeight(items[i+1:], cw)
				return p
			}
		}
		// Atomic item (or an empty truncation) that does not fit: it and
		// everything after it stays behind the preview.
		p.hidden += s.hiddenToolBodyHeight(items[i:], cw)
		return p
	}
	return p
}

func (s *Shell) hiddenToolBodyHeight(items []toolBodyItem, cw int) int {
	total := 0
	for _, item := range items {
		total += s.toolItemHeight(item, cw)
	}
	return total
}

// toolBodyHiddenLines is the number of body lines a collapsed row keeps behind
// its preview at the transcript's current width (zero when it all fits).
func (s *Shell) toolBodyHiddenLines(e *Entry) int {
	if e == nil || e.Kind != EntryTool || e.Tool.Expanded {
		return 0
	}
	return s.toolBodyPlanFor(e, s.toolContentWidth()).hidden
}

// toolContentWidth is the content width the transcript measures rows at: the
// list's inner width minus the entry gutter. Before the first layout (or in
// unit tests without a list) a conventional terminal width is assumed so the
// header summary is still meaningful.
func (s *Shell) toolContentWidth() int {
	if s.list == nil || s.list.Node == nil {
		return 80
	}
	inner := s.list.Node.Bounds.Inset(s.list.Node.Style.Padding)
	if inner.W <= 0 {
		return 80
	}
	return s.contentWidth(inner.W)
}

// truncateToolBodyItem cuts a partially showable item down to at most maxLines
// rendered lines; the cut is marked with a trailing ellipsis.
func (s *Shell) truncateToolBodyItem(item toolBodyItem, cw, maxLines int) toolBodyItem {
	if maxLines < 1 {
		maxLines = 1
	}
	switch item.kind {
	case toolBodyOutput:
		return s.truncateOutputItem(item, cw-2*outputPanelPad, maxLines)
	case toolBodyCode:
		return s.truncateCodeItem(item, cw, maxLines)
	case toolBodyMarkdown:
		return s.truncateMarkdownItem(item, cw, maxLines)
	case toolBodyDiff:
		lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(item.text, "\r\n", "\n"), "\n"), "\n")
		if len(lines) > maxLines {
			lines = append(lines[:maxLines-1:maxLines-1], "\u2026")
			item.text = strings.Join(lines, "\n")
		}
		return item
	case toolBodyRich:
		// Keep the wrapped-line geometry: the kept visual lines become one
		// plain text run so the cut can be marked exactly.
		item.text, _ = truncateTextToLines(spanLineText(item.rich), cw, maxLines)
		item.rich = nil
		item.kind = toolBodyText
		item.tone = toolBodyToneText
		return item
	default:
		item.text, _ = truncateTextToLines(item.text, cw, maxLines)
		return item
	}
}

// truncateTextToLines cuts text to its first maxLines wrapped lines. When
// something was cut the last kept line is shortened so a trailing ellipsis
// fits without wrapping, which keeps the result at exactly maxLines lines.
func truncateTextToLines(text string, cw, maxLines int) (string, bool) {
	if cw < 1 {
		cw = 1
	}
	if maxLines < 1 {
		maxLines = 1
	}
	lines := textutil.Wrap(text, cw, textutil.WrapWord)
	if len(lines) <= maxLines {
		return text, false
	}
	kept := append([]string(nil), lines[:maxLines]...)
	kept[maxLines-1] = textutil.Truncate(kept[maxLines-1], max(1, cw-1), "") + "\u2026"
	return strings.Join(kept, "\n"), true
}

// truncateOutputItem keeps whole output lines while they fit in maxLines-1
// rows, cuts the straddling line to the rows it has left and ends with a
// muted ellipsis row. The panel measures at its padded text width.
func (s *Shell) truncateOutputItem(item toolBodyItem, innerW, maxLines int) toolBodyItem {
	out := make([][]toolpkg.Span, 0, len(item.lines))
	used := 0
	i := 0
	for ; i < len(item.lines); i++ {
		h := wrappedHeight(spanLineText(item.lines[i]), innerW, textutil.WrapWord)
		if used+h > maxLines-1 {
			break
		}
		out = append(out, item.lines[i])
		used += h
	}
	if i < len(item.lines) && maxLines-1-used > 0 {
		if cut, _ := truncateTextToLines(spanLineText(item.lines[i]), innerW, maxLines-1-used); cut != "" {
			out = append(out, []toolpkg.Span{{Text: cut, Role: toolpkg.RoleText}})
		}
	}
	out = append(out, []toolpkg.Span{{Text: "\u2026", Role: toolpkg.RoleMuted}})
	item.lines = out
	var sb strings.Builder
	for j, line := range out {
		if j > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(spanLineText(line))
	}
	item.text = sb.String()
	return item
}

// truncateCodeItem keeps the largest prefix of code lines whose widget (long
// lines wrap, a gutter may be present) still measures within maxLines, then
// appends an ellipsis line. The widget itself decides, so the preview height
// is exact by construction.
func (s *Shell) truncateCodeItem(item toolBodyItem, cw, maxLines int) toolBodyItem {
	lines := strings.Split(strings.ReplaceAll(item.text, "\r\n", "\n"), "\n")
	if len(lines) <= 1 {
		return item
	}
	candidate := func(k int) toolBodyItem {
		cand := item
		var sb strings.Builder
		for _, line := range lines[:k] {
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
		sb.WriteString("\u2026")
		cand.text = sb.String()
		return cand
	}
	lo, hi := 0, min(len(lines)-1, maxLines-1)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if s.codeBlockWidget("measure.code.preview", candidate(mid)).HeightFor(cw) <= maxLines {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return candidate(lo)
}

// openFence returns the fence marker closing the block the lines end in, or
// "" when the last line is outside any fence. Backtick and tilde fences are
// tracked like splitMarkdownTables does.
func openFence(lines []string) string {
	fence := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence == "" && strings.HasPrefix(trimmed, "```"):
			fence = "```"
		case fence == "" && strings.HasPrefix(trimmed, "~~~"):
			fence = "~~~"
		case fence != "" && strings.HasPrefix(trimmed, fence):
			fence = ""
		}
	}
	return fence
}

// truncateMarkdownItem keeps the largest prefix of source lines whose rendered
// markdown (plus a trailing ellipsis paragraph) measures within maxLines, in
// the style of truncateCodeItem. Markdown heights are monotonic in a line
// prefix except for edge cases (a cut inside a table or fence), so the binary
// search result is verified with the widget's own measure and walked back
// until it fits; the preview height is exact by construction.
func (s *Shell) truncateMarkdownItem(item toolBodyItem, cw, maxLines int) toolBodyItem {
	lines := strings.Split(strings.ReplaceAll(item.text, "\r\n", "\n"), "\n")
	if len(lines) <= 1 {
		return item
	}
	candidate := func(k int) toolBodyItem {
		cand := item
		prefix := strings.TrimRight(strings.Join(lines[:k], "\n"), "\n")
		// A cut inside a fenced block closes the fence first so the ellipsis
		// is its own line, not a code line.
		if fence := openFence(lines[:k]); fence != "" {
			prefix += "\n" + fence
		}
		cand.text = prefix + "\n\n\u2026"
		return cand
	}
	fits := func(k int) bool {
		return s.markdownHeightWithTablesOpts(candidate(k).text, cw, s.toolMarkdownOpts) <= maxLines
	}
	lo, hi := 0, min(len(lines)-1, maxLines*2)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fits(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	for lo > 0 && !fits(lo) {
		lo--
	}
	return candidate(lo)
}

// toolBodyHeight returns the body height at content width cw for whichever
// view the row shows (preview or expanded). It is derived from the same plan
// addToolBodyNodes draws.
func (s *Shell) toolBodyHeight(e *Entry, cw int) int {
	return s.toolBodyPlanFor(e, cw).height
}

func (item toolBodyItem) height(cw int) int {
	switch item.kind {
	case toolBodyLabel:
		// One truncated line; labels never carry newlines.
		return 1
	case toolBodyDiff:
		return diffLineCount(item.text)
	default:
		return wrappedHeight(item.text, cw, textutil.WrapWord)
	}
}

// toolBodyToneColor maps a body tone onto the active theme.
func (s *Shell) toolBodyToneColor(tone toolBodyTone) core.Color {
	switch tone {
	case toolBodyToneMuted:
		return s.theme.Muted
	case toolBodyToneDanger:
		return s.theme.Danger
	default:
		return s.theme.Text
	}
}

// addToolBodyNodes appends the body widgets for a tool row: the full plan
// when expanded, otherwise the preview-capped plan the row height came from.
func (s *Shell) addToolBodyNodes(rowID string, e *Entry, add func(*core.Node)) {
	th := s.theme
	for i, item := range s.toolBodyPlanFor(e, s.toolContentWidth()).items {
		id := fmt.Sprintf("%s.body.%d", rowID, i)
		if item.kind == toolBodyActions {
			add(s.toolActionsNode(id, e))
			continue
		}
		if s.addStructuredNode(id, item, add) {
			continue
		}
		if item.kind == toolBodyDiff {
			if diffLineCount(item.text) == 0 {
				continue
			}
			view := widgets.NewDiff(id, widgets.DiffOptions{
				Text:      item.text,
				Style:     core.Style{Fg: th.Text},
				AddStyle:  core.Style{Fg: th.Success},
				DelStyle:  core.Style{Fg: th.Danger},
				HunkStyle: core.Style{Fg: th.Accent, Bold: true},
				MetaStyle: core.Style{Fg: th.Muted},
				Wrap:      false,
			})
			add(view.Node)
			continue
		}
		if item.kind == toolBodyLabel {
			label := widgets.NewText(id, widgets.TextOptions{
				Text:     item.text,
				Style:    core.Style{Fg: th.Muted},
				Wrap:     textutil.NoWrap,
				Truncate: true,
			})
			add(label.Node)
			continue
		}
		body := widgets.NewText(id, widgets.TextOptions{
			Text:  item.text,
			Style: core.Style{Fg: s.toolBodyToneColor(item.tone)},
			Wrap:  textutil.WrapWord,
		})
		add(body.Node)
	}
}
