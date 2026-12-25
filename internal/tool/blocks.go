package tool

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Blocks are a UI-agnostic structured presentation of a tool call's expanded
// row: the tool layer understands what each tool's input and output mean and
// emits blocks; a renderer (tui2) maps them onto widgets. The legacy TUI, IM
// and web surfaces keep consuming the string presentations (DescribeTool /
// DescribeToolResult) and are unaffected.
//
// Invariant: blocks never rewrite tool output. Parsers split, label and
// colour known shapes; every field value is a verbatim substring, and any
// text a parser does not recognise is emitted as plain text.

// Role is a semantic colour role the renderer resolves against its theme.
type Role uint8

const (
	RoleText Role = iota
	RoleMuted
	RoleAccent
	RoleSuccess
	RoleWarning
	RoleDanger
)

// Span is one styled run inside a rich line.
type Span struct {
	Text      string
	Role      Role
	Bold      bool
	Underline bool
}

func span(text string, role Role) Span { return Span{Text: text, Role: role} }

// BlockKind selects how a renderer draws a block.
type BlockKind uint8

const (
	// BlockText is wrapped plain text (Tone colours it).
	BlockText BlockKind = iota
	// BlockLabel is a one-line section label (muted, truncated).
	BlockLabel
	// BlockRich is styled lines; each Lines entry wraps as one paragraph.
	BlockRich
	// BlockTable is an aligned table with optional per-cell roles.
	BlockTable
	// BlockCode is syntax-highlighted code (Lang); Start > 0 adds a line-number
	// gutter beginning at Start.
	BlockCode
	// BlockDiff is a unified diff.
	BlockDiff
	// BlockChecklist is a status checklist.
	BlockChecklist
	// BlockOutput is tool output in a panel: styled lines on a background, like
	// a terminal transcript (command/console output, generic text results).
	BlockOutput
	// BlockMarkdown is prose the model wrote for a reader (a message, a task
	// brief): Text is the raw markdown and a renderer draws it as such.
	BlockMarkdown
)

// Align mirrors the renderer's column alignment without importing it.
type Align uint8

const (
	AlignLeft Align = iota
	AlignRight
	AlignCenter
)

// Table is an aligned, wrapping table.
type Table struct {
	Headers   []string
	Rows      [][]string
	CellRoles [][]Role
	Align     []Align
}

// CheckStatus is the state of one checklist item.
type CheckStatus uint8

const (
	CheckDone CheckStatus = iota
	CheckActive
	CheckPending
)

// CheckItem is one checklist row.
type CheckItem struct {
	Status CheckStatus
	Text   string
}

// PresBlock is one element of an expanded tool row.
type PresBlock struct {
	Kind  BlockKind
	Text  string // Text / Label / Code / Diff
	Tone  Role   // Text / Label
	Lang  string // Code
	Start int    // Code gutter start (0 = none)
	Lines [][]Span
	Table *Table
	Items []CheckItem
}

func textBlock(s string, role Role) PresBlock { return PresBlock{Kind: BlockText, Text: s, Tone: role} }
func labelBlock(s string) PresBlock           { return PresBlock{Kind: BlockLabel, Text: s} }
func richBlock(lines ...[]Span) PresBlock     { return PresBlock{Kind: BlockRich, Lines: lines} }
func codeBlock(code, lang string, start int) PresBlock {
	return PresBlock{Kind: BlockCode, Text: code, Lang: lang, Start: start}
}

// outputBlock wraps tool output lines in a panel.
func outputBlock(lines [][]Span) PresBlock { return PresBlock{Kind: BlockOutput, Lines: lines} }

// fieldLine renders "Label  value" with a muted label; role colours the value.
func fieldLine(label, value string, role Role, bold bool) []Span {
	return []Span{span(label+"  ", RoleMuted), {Text: value, Role: role, Bold: bold}}
}

// PlainText flattens a block to plain text (search, export, diagnostics).
func (b PresBlock) PlainText() string {
	switch b.Kind {
	case BlockRich, BlockOutput:
		var sb strings.Builder
		for i, line := range b.Lines {
			if i > 0 {
				sb.WriteByte('\n')
			}
			for _, s := range line {
				sb.WriteString(s.Text)
			}
		}
		return sb.String()
	case BlockTable:
		var sb strings.Builder
		if len(b.Table.Headers) > 0 {
			sb.WriteString(strings.Join(b.Table.Headers, "  "))
			sb.WriteByte('\n')
		}
		for _, row := range b.Table.Rows {
			sb.WriteString(strings.Join(row, "  "))
			sb.WriteByte('\n')
		}
		return strings.TrimSuffix(sb.String(), "\n")
	case BlockChecklist:
		var sb strings.Builder
		for _, it := range b.Items {
			switch it.Status {
			case CheckDone:
				sb.WriteString("[x] ")
			case CheckActive:
				sb.WriteString("[>] ")
			default:
				sb.WriteString("[ ] ")
			}
			sb.WriteString(it.Text)
			sb.WriteByte('\n')
		}
		return strings.TrimSuffix(sb.String(), "\n")
	default:
		return b.Text
	}
}

// ArgBlocks converts DescribeToolArgs fields into blocks: short values become
// rich "Label  value" lines, long text a muted summary plus the body, nested
// values a summary plus a JSON code block, flags a bare muted label.
func ArgBlocks(fields []ArgField) []PresBlock {
	// A content body takes its language from the file it is written to.
	path := ""
	for _, f := range fields {
		if pathArgKeys[f.Key] && f.Value != "" {
			path = f.Value
			break
		}
	}
	var out []PresBlock
	for _, f := range fields {
		switch f.Kind {
		case ArgFieldLong, ArgFieldCode:
			out = append(out, richBlock([]Span{span(f.Label, RoleMuted), span("  \u00b7  ", RoleMuted), span(f.Value, RoleMuted)}))
			lang := f.Lang
			if lang == "" && f.Key == "content" && path != "" {
				lang = langForPath(path)
			}
			switch {
			case f.Markdown:
				// A prose body keeps its summary line above and renders as markdown:
				// backticks, lists, links and paragraph breaks as written.
				out = append(out, PresBlock{Kind: BlockMarkdown, Text: f.Body})
			case lang == "diff", f.Kind == ArgFieldLong && f.Lang == "" && IsUnifiedDiff(f.Body) && f.Key == "content":
				out = append(out, PresBlock{Kind: BlockDiff, Text: f.Body})
			case lang != "":
				out = append(out, codeBlock(f.Body, lang, 0))
			default:
				out = append(out, textBlock(f.Body, RoleText))
			}
		default:
			role := RoleMuted
			if f.Kind == ArgFieldShort {
				role = RoleText
			}
			out = append(out, richBlock(fieldLine(f.Label, f.Value, role, false)))
		}
	}
	return out
}

// --- Harness notes -----------------------------------------------------------

// notePrefixes open paragraphs the runtime appends for the model rather than
// the tool itself. They are rendered dim, after the real output.
var notePrefixes = []string{
	"[non-atomic]", "[fallback]", "[Error guidance:", "[Harness Rules", "[Rules \u2014",
	"[provenance:", "[CUSUM Drift]", "Semantic duplicate:", "[Harness", "[Overseer:",
}

// SplitHarnessNotes separates a result into the tool's own output and the
// harness notes appended to it. Notes start at the first blank-line-separated
// paragraph beginning with a known prefix; everything from there is a note.
func SplitHarnessNotes(result string) (output, notes string) {
	trimmed := strings.TrimRight(result, "\n")
	if trimmed == "" {
		return result, ""
	}
	paragraphs := strings.Split(trimmed, "\n\n")
	for i, p := range paragraphs {
		if isNoteParagraph(p) {
			if i == 0 {
				return "", strings.Join(paragraphs, "\n\n") + "\n"
			}
			return strings.Join(paragraphs[:i], "\n\n") + "\n", strings.Join(paragraphs[i:], "\n\n") + "\n"
		}
	}
	return result, ""
}

func isNoteParagraph(p string) bool {
	head := strings.TrimSpace(p)
	for _, pre := range notePrefixes {
		if strings.HasPrefix(head, pre) {
			return true
		}
	}
	return false
}

// --- Shape helpers -----------------------------------------------------------

var hunkRe = regexp.MustCompile(`(?m)^@@ -\d+(?:,\d+)? \+\d+(?:,\d+)? @@`)

// IsUnifiedDiff reports whether text is (or contains) a unified diff.
func IsUnifiedDiff(text string) bool {
	if strings.Contains(text, "diff --git ") || strings.Contains(text, "diff -r") {
		return true
	}
	return hunkRe.MatchString(text) && (strings.Contains(text, "\n+++ ") || strings.Contains(text, "\n--- ") ||
		strings.HasPrefix(text, "+++ ") || strings.HasPrefix(text, "--- "))
}

var indentMetaRe = regexp.MustCompile(`^\[indent:[^\]]*\]$`)
var numberedLineRe = regexp.MustCompile(`^ *(\d+)\t(.*)$`)

// NumberedLines is file content read back with a line-number gutter.
type NumberedLines struct {
	Lines []string
	Start int
}

// ParseNumberedLines recognises read_file output: an optional `[indent: …]`
// meta line followed by `NNNN<TAB>code` lines. It requires every non-blank
// line to be numbered so the gutter can be rebuilt faithfully.
func ParseNumberedLines(text string) (NumberedLines, bool) {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > 0 && indentMetaRe.MatchString(strings.TrimSpace(lines[0])) {
		lines = lines[1:]
	}
	out := NumberedLines{}
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			out.Lines = append(out.Lines, "")
			continue
		}
		m := numberedLineRe.FindStringSubmatch(l)
		if m == nil {
			return NumberedLines{}, false
		}
		n := parseInt(m[1])
		if n == 0 && m[1] != "0" {
			return NumberedLines{}, false
		}
		if len(out.Lines) == 0 {
			out.Start = n
		}
		out.Lines = append(out.Lines, expandLeadingTabs(m[2]))
	}
	if len(out.Lines) == 0 || out.Start == 0 {
		return NumberedLines{}, false
	}
	return out, true
}

// expandLeadingTabs converts leading tabs to spaces so the code block's
// default 4-wide tab expansion matches how the file was displayed.
func expandLeadingTabs(s string) string {
	i := 0
	for i < len(s) && s[i] == '\t' {
		i++
	}
	if i == 0 {
		return s
	}
	return strings.Repeat("    ", i) + s[i:]
}

func parseInt(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// langForPath maps a file extension onto a CodeBlock language.
func langForPath(path string) string {
	name := strings.ToLower(path)
	name = strings.TrimSuffix(name, ".gz")
	switch {
	case strings.HasSuffix(name, ".pb.go"), strings.HasSuffix(name, ".go"):
		return "go"
	case strings.HasSuffix(name, ".ts"), strings.HasSuffix(name, ".mts"), strings.HasSuffix(name, ".cts"):
		return "ts"
	case strings.HasSuffix(name, ".tsx"):
		return "tsx"
	case strings.HasSuffix(name, ".js"), strings.HasSuffix(name, ".mjs"), strings.HasSuffix(name, ".cjs"):
		return "js"
	case strings.HasSuffix(name, ".jsx"):
		return "jsx"
	case strings.HasSuffix(name, ".py"):
		return "python"
	case strings.HasSuffix(name, ".rb"):
		return "ruby"
	case strings.HasSuffix(name, ".rs"):
		return "rust"
	case strings.HasSuffix(name, ".java"), strings.HasSuffix(name, ".kt"):
		return "java"
	case strings.HasSuffix(name, ".swift"):
		return "swift"
	case strings.HasSuffix(name, ".c"), strings.HasSuffix(name, ".h"), strings.HasSuffix(name, ".cc"), strings.HasSuffix(name, ".cpp"), strings.HasSuffix(name, ".hpp"):
		return "c"
	case strings.HasSuffix(name, ".sh"), strings.HasSuffix(name, ".bash"), strings.HasSuffix(name, ".zsh"):
		return "sh"
	case strings.HasSuffix(name, ".sql"):
		return "sql"
	case strings.HasSuffix(name, ".yaml"), strings.HasSuffix(name, ".yml"):
		return "yaml"
	case strings.HasSuffix(name, ".toml"), strings.HasSuffix(name, ".ini"), strings.HasSuffix(name, ".cfg"):
		return "toml"
	case strings.HasSuffix(name, ".json"):
		return "json"
	case strings.HasSuffix(name, ".html"), strings.HasSuffix(name, ".xml"), strings.HasSuffix(name, ".svg"):
		return "html"
	case strings.HasSuffix(name, ".css"), strings.HasSuffix(name, ".scss"), strings.HasSuffix(name, ".less"):
		return "css"
	case strings.HasSuffix(name, ".lua"):
		return "lua"
	case strings.HasSuffix(name, ".md"), strings.HasSuffix(name, ".markdown"):
		return "md"
	case strings.HasSuffix(name, ".gradle"), strings.HasSuffix(name, "makefile"), strings.HasSuffix(name, ".mk"):
		return "make"
	case strings.HasSuffix(name, "dockerfile"):
		return "dockerfile"
	default:
		return ""
	}
}

// JSONDocument parses a result that is a single JSON document (object or
// array) into ordered top-level entries.
type JSONEntry struct {
	Key   string
	Value any
}

func decodeJSONDocument(s string) ([]JSONEntry, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	isObj := tok == json.Delim('{')
	var out []JSONEntry
	if isObj {
		kvs, ok := orderedArgs(trimmed)
		if !ok {
			return nil, false
		}
		for _, kv := range kvs {
			out = append(out, JSONEntry{Key: kv.key, Value: kv.val})
		}
		return out, true
	}
	var arr []any
	if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
		return nil, false
	}
	for i, v := range arr {
		out = append(out, JSONEntry{Value: v, Key: strconv.Itoa(i)})
	}
	return out, true
}

func isJSONScalar(v any) bool {
	switch v.(type) {
	case nil, bool, string, json.Number, float64:
		return true
	}
	return false
}

func scalarText(v any) string {
	switch vv := v.(type) {
	case nil:
		return "null"
	case bool:
		if vv {
			return "true"
		}
		return "false"
	case string:
		return vv
	case json.Number:
		return vv.String()
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}
