package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// Argument presentation turns a tool call's raw JSON arguments into display
// fields for transcript rows and dialogs. It is purely presentational
// (permissions and execution never consult it) and applies to every tool —
// built-in, plugin or MCP — so renderers need no per-tool code for arguments:
// the key order the caller used is preserved, well-known keys get human
// labels, empty values and false flags are dropped, and values are formatted
// by shape (short, long text, list, nested JSON, flag).

// ArgFieldKind selects how one argument is drawn.
type ArgFieldKind uint8

const (
	// ArgFieldShort is a one-line value rendered as "Label  value".
	ArgFieldShort ArgFieldKind = iota
	// ArgFieldLong is multi-line or long text: Value carries a size/line
	// summary and Body the text itself.
	ArgFieldLong
	// ArgFieldCode is a nested object or array: Value carries a shape summary
	// and Body the pretty-printed JSON.
	ArgFieldCode
	// ArgFieldFlag is a boolean that is true; only the label is shown.
	ArgFieldFlag
)

// ArgField is one rendered argument, in the order the caller supplied it.
type ArgField struct {
	Key   string
	Label string
	Value string
	Body  string
	Kind  ArgFieldKind
	// Lang is the CodeBlock language for a Long/Code body ("json" for nested
	// values, "sh" for commands, a file language for content); empty means plain.
	Lang string
	// Markdown marks a Long body that is prose written for a reader (a message
	// to a teammate or a chat, a task brief, a prompt to run later) rather than
	// content: a renderer draws it as markdown so backticks, lists, links and
	// paragraph breaks read as written. Set by proseArgKeys; never set together
	// with Lang.
	Markdown bool
}

// Line is the one-line form of the field: "Pattern  needle",
// "Content  ·  1.2 KB · 34 lines" or "Ignore case".
func (f ArgField) Line() string {
	switch {
	case f.Value == "":
		return f.Label
	case f.Kind == ArgFieldLong || f.Kind == ArgFieldCode:
		return f.Label + "  \u00b7  " + f.Value
	default:
		return f.Label + "  " + f.Value
	}
}

// argShortValueMax is the inline width (runes) beyond which a string or list
// becomes a Long field with its own body block.
const argShortValueMax = 100

// hiddenArgKeys never render as fields: they are audit metadata rather than
// call input.
var hiddenArgKeys = map[string]bool{
	"arg_rationale": true,
}

// pathArgKeys hold filesystem targets and get the display-path treatment.
var pathArgKeys = map[string]bool{
	"file_path": true, "path": true, "directory": true, "file": true, "filename": true, "cwd": true,
}

// argLabels gives well-known argument keys a human label. Keys missing from
// the table are humanised by humanizeKey.
var argLabels = map[string]string{
	"file_path": "File", "path": "Path", "directory": "Directory", "file": "File", "filename": "File name",
	"files": "Files", "cwd": "Working dir",
	"pattern": "Pattern", "query": "Query", "command": "Command", "cmd": "Command",
	"old_text": "Old text", "new_text": "New text", "content": "Content", "replacement": "Replacement",
	"description": "Description", "prompt": "Prompt", "url": "URL", "selector": "Selector", "text": "Text",
	"timeout": "Timeout", "offset": "Offset", "limit": "Limit", "head_limit": "Limit", "max_results": "Max results",
	"before": "Before", "after": "After", "context": "Context", "-A": "After", "-B": "Before", "-C": "Context",
	"glob": "Glob", "type": "Type", "output_mode": "Mode", "mode": "Mode", "action": "Action",
	"ignore_case": "Ignore case", "-i": "Ignore case", "replace_all": "Replace all", "dry_run": "Dry run",
	"detach": "Detach", "recursive": "Recursive", "wait_for": "Wait for", "key": "Key", "name": "Name",
	"value": "Value", "scope": "Scope", "team_id": "Team", "task_id": "Task", "agent_id": "Agent", "model": "Model",
	"reason": "Reason", "rule": "Rule", "seconds": "Seconds", "milliseconds": "Milliseconds",
	"tool": "Tool", "skill": "Skill", "args": "Args", "params": "Params", "input": "Input", "title": "Title",
	"subject": "Subject", "id": "ID", "ids": "IDs", "branch": "Branch", "commit": "Commit", "message": "Message",
	"revision": "Revision", "app": "App", "window": "Window", "index": "Index", "count": "Count",
	"x": "X", "y": "Y", "width": "Width", "height": "Height", "key_combo": "Keys", "expression": "Expression",
	"start_line": "Start line", "start_character": "Start col", "end_line": "End line", "end_character": "End col",
}

// acronymWords are kept uppercase when a key is humanised ("user_id" →
// "User ID", "api_url" → "API URL").
var acronymWords = map[string]string{
	"url": "URL", "id": "ID", "ids": "IDs", "json": "JSON", "api": "API", "mcp": "MCP", "html": "HTML",
	"css": "CSS", "sql": "SQL", "cli": "CLI", "tui": "TUI", "ui": "UI", "uuid": "UUID", "sha": "SHA",
	"http": "HTTP", "https": "HTTPS", "cwd": "CWD", "pdf": "PDF",
}

// DescribeToolArgs converts a tool call's raw JSON arguments into display
// fields. Empty values, false booleans and the description that already forms
// the row header are dropped. Non-JSON input yields a single "Input" field.
func DescribeToolArgs(toolName, rawArgs string) []ArgField {
	raw := strings.TrimSpace(rawArgs)
	if raw == "" || raw == "{}" || raw == "null" {
		return nil
	}
	kvs, ok := orderedArgs(raw)
	if !ok {
		return []ArgField{stringField("input", "Input", raw)}
	}
	header := DescribeTool(toolName, rawArgs).DisplayName
	fields := make([]ArgField, 0, len(kvs))
	for _, kv := range kvs {
		if kv.key == "description" && strings.TrimSpace(stringValue(kv.val)) == header {
			continue
		}
		if f, ok := argField(kv.key, kv.val); ok {
			fields = append(fields, f)
		}
	}
	return fields
}

// ArgLabel returns the display label for an argument key.
func ArgLabel(key string) string {
	if label, ok := argLabels[key]; ok {
		return label
	}
	return humanizeKey(key)
}

func argField(key string, val any) (ArgField, bool) {
	if hiddenArgKeys[key] || isEmptyArg(val) {
		return ArgField{}, false
	}
	label := ArgLabel(key)
	switch v := val.(type) {
	case bool:
		return ArgField{Key: key, Label: label, Kind: ArgFieldFlag}, true
	case string:
		return stringField(key, label, v), true
	case json.Number:
		return ArgField{Key: key, Label: label, Value: v.String(), Kind: ArgFieldShort}, true
	case float64:
		return ArgField{Key: key, Label: label, Value: strconv.FormatFloat(v, 'f', -1, 64), Kind: ArgFieldShort}, true
	case []any:
		return listField(key, label, v), true
	default:
		return codeField(key, label, val), true
	}
}

// stringField keeps short single-line values inline and demotes long or
// multi-line text to a summary line plus a body block.
// argLangs maps long-text argument keys onto a CodeBlock language.
var argLangs = map[string]string{
	"command": "sh", "cmd": "sh", "code": "js", "expression": "js", "script": "sh", "sql": "sql", "query": "sql",
	"cron": "sh", "regex": "go",
}

// proseArgKeys are long-text argument keys whose body is prose the model wrote
// for a reader rather than content: lanchat / send_message / report_to_leader
// `message`, spawn_agent `task`, swarm_task_create `description`, cron_create
// / delegate / llm_call `prompt`, team_review `note`. Their long bodies carry
// markdown (backticked names, bulleted contracts, links, paragraph breaks) and
// used to run on as one plain block with the markers visible. Content keys
// (command, code, content, ...) keep their code treatment.
var proseArgKeys = map[string]bool{
	"message": true, "task": true, "description": true, "prompt": true, "note": true, "question": true,
}

func stringField(key, label, s string) ArgField {
	s = strings.TrimSpace(s)
	if s == "" {
		return ArgField{Key: key, Label: label}
	}
	if pathArgKeys[key] {
		s = displayFileTarget(s)
	}
	if !strings.Contains(s, "\n") && len([]rune(s)) <= argShortValueMax {
		return ArgField{Key: key, Label: label, Value: s, Kind: ArgFieldShort}
	}
	lang := argLangs[key]
	if lang == "" && key == "content" && IsUnifiedDiff(s) {
		lang = "diff"
	}
	return ArgField{Key: key, Label: label, Value: textSummary(s), Body: s, Kind: ArgFieldLong, Lang: lang, Markdown: lang == "" && proseArgKeys[key]}
}

// listField joins short string lists inline and renders longer ones as a
// bullet body; lists of anything but strings fall back to pretty JSON.
func listField(key, label string, items []any) ArgField {
	if joined, ok := shortStringList(items); ok {
		return ArgField{Key: key, Label: label, Value: joined, Kind: ArgFieldShort}
	}
	if body, ok := bulletList(items); ok {
		return ArgField{Key: key, Label: label, Value: fmt.Sprintf("%d items", len(items)), Body: body, Kind: ArgFieldLong}
	}
	return codeField(key, label, items)
}

// codeField renders nested values as pretty JSON with a shape summary.
func codeField(key, label string, val any) ArgField {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(val); err != nil {
		return ArgField{Key: key, Label: label, Value: compactSingleLine(stringValue(val)), Kind: ArgFieldShort}
	}
	return ArgField{Key: key, Label: label, Value: valueShape(val), Body: strings.TrimRight(buf.String(), "\n"), Kind: ArgFieldCode, Lang: "json"}
}

func valueShape(val any) string {
	switch v := val.(type) {
	case map[string]any:
		return fmt.Sprintf("object \u00b7 %d key(s)", len(v))
	case []any:
		return fmt.Sprintf("%d items", len(v))
	default:
		return "JSON"
	}
}

// textSummary describes a long text by size and line count.
func textSummary(s string) string {
	size := byteSize(len(s))
	if !strings.Contains(s, "\n") {
		return size
	}
	return size + " \u00b7 " + strconv.Itoa(strings.Count(strings.TrimRight(s, "\n"), "\n")+1) + " lines"
}

func byteSize(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func shortStringList(items []any) (string, bool) {
	parts := make([]string, 0, len(items))
	total := 0
	for _, it := range items {
		s, ok := it.(string)
		if !ok || strings.ContainsAny(s, "\n") {
			return "", false
		}
		s = strings.TrimSpace(s)
		total += len([]rune(s)) + 2
		if total > argShortValueMax {
			return "", false
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", "), true
}

func bulletList(items []any) (string, bool) {
	lines := make([]string, 0, len(items))
	for _, it := range items {
		s, ok := it.(string)
		if !ok {
			return "", false
		}
		lines = append(lines, "- "+strings.TrimSpace(s))
	}
	return strings.Join(lines, "\n"), true
}

// isEmptyArg reports values that carry no information for the reader.
func isEmptyArg(val any) bool {
	switch v := val.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

func stringValue(val any) string {
	switch v := val.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// humanizeKey turns "file_path", "maxCount" or "wait_for_x" into Title Case
// words, keeping known acronyms uppercase.
func humanizeKey(key string) string {
	var b strings.Builder
	runes := []rune(key)
	for i, r := range runes {
		switch {
		case r == '_' || r == '-' || r == '.' || r == ' ':
			b.WriteRune(' ')
		case unicode.IsUpper(r) && i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]) ||
			(unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1]))):
			// camelCase boundary, or the end of a run of capitals (HTTPStatus).
			b.WriteRune(' ')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	words := strings.Fields(b.String())
	for i, w := range words {
		lower := strings.ToLower(w)
		if up, ok := acronymWords[lower]; ok {
			words[i] = up
			continue
		}
		wr := []rune(lower)
		if len(wr) > 0 {
			wr[0] = unicode.ToUpper(wr[0])
		}
		words[i] = string(wr)
	}
	return strings.Join(words, " ")
}

type orderedArg struct {
	key string
	val any
}

// orderedArgs decodes a JSON object while preserving key order (encoding/json
// maps are unordered) and keeping numbers verbatim.
func orderedArgs(raw string) ([]orderedArg, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var out []orderedArg
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, ok := k.(string)
		if !ok {
			return nil, false
		}
		var val any
		if err := dec.Decode(&val); err != nil {
			return nil, false
		}
		out = append(out, orderedArg{key: key, val: val})
	}
	if _, err := dec.Token(); err != nil {
		return nil, false
	}
	return out, true
}

// SplitMCPToolName splits the "mcp__<server>__<tool>" names the MCP adapter
// generates into its parts. ok is false for any other naming scheme.
func SplitMCPToolName(name string) (server, toolName string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(name), "mcp__")
	if !ok {
		return "", "", false
	}
	server, toolName, ok = strings.Cut(rest, "__")
	if !ok || server == "" || toolName == "" {
		return "", "", false
	}
	return server, toolName, true
}

// PrettyJSONText re-indents a JSON object/array document for display. ok is
// false for anything that is not a single JSON document, so plain text and
// quoted scalars pass through untouched.
func PrettyJSONText(s string) (string, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return "", false
	}
	r := strings.NewReader(trimmed)
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return "", false
	}
	// Anything after the document (in the decoder's buffer or still unread in
	// the reader) means this is not a pure JSON document.
	rest, _ := io.ReadAll(dec.Buffered())
	if strings.TrimSpace(string(rest)) != "" || r.Len() != 0 {
		return "", false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(val); err != nil {
		return "", false
	}
	return strings.TrimRight(buf.String(), "\n"), true
}
