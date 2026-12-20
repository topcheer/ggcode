package tool

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// --- JSON documents -------------------------------------------------------------

var longJSONKeys = map[string]bool{
	"Description": true, "description": true, "Prompt": true, "prompt": true, "Body": true, "body": true,
	"Content": true, "content": true, "text": true, "Text": true, "Task": true, "task": true, "Summary": true,
}

var identityKeyOrder = []string{
	"ID", "id", "Status", "status", "State", "state", "Subject", "subject", "Title", "title",
	"summary", "Summary", "number", "url", "html_url", "merged", "mergedAt", "total", "ok", "errors", "skipped",
	"files_changed", "total_matches", "mode", "applied", "question_count", "answered_count", "completion_status",
	"CronExpr", "Recurring", "QueueIfBusy", "CreatedAt", "NextFire", "Paused", "OneShot", "activeForm", "Owner",
	"Blocks", "BlockedBy",
}

// jsonObjectBlocks renders a JSON document result: identity/status scalars
// first as fields, then structured members (results tables, answer lines,
// path bullets, long text bodies, nested JSON).
func jsonObjectBlocks(toolName, result string, isError bool) ([]PresBlock, bool) {
	entries, ok := decodeJSONDocument(result)
	if !ok {
		if toolName == "multi_file_write" {
			return multiFileWriteTextBlocks(result, isError), true
		}
		return nil, false
	}
	var blocks []PresBlock
	seen := map[string]bool{}
	addScalar := func(key string, v any) {
		if seen[key] || !isJSONScalar(v) {
			return
		}
		seen[key] = true
		text := scalarText(v)
		if text == "" || text == "null" {
			return
		}
		if _, isStr := v.(string); isStr && len([]rune(text)) > argShortValueMax {
			return // long strings are shown as a body block below
		}
		role, bold := RoleText, false
		switch key {
		case "ID", "id":
			role, bold = RoleAccent, true
		case "Status", "status", "State", "state", "completion_status":
			role, bold = statusRole(text), true
		case "Subject", "subject", "Title", "title":
			bold = true
		}
		blocks = append(blocks, richBlock(fieldLine(ArgLabel(key), text, role, bold)))
	}
	for _, k := range identityKeyOrder {
		for _, e := range entries {
			if e.Key == k {
				addScalar(e.Key, e.Value)
			}
		}
	}
	for _, e := range entries {
		if !longJSONKeys[e.Key] {
			addScalar(e.Key, e.Value)
		}
	}
	for _, e := range entries {
		switch e.Key {
		case "results", "Results":
			if rows, roles, headers := resultsTable(e.Value); len(rows) > 0 {
				blocks = append(blocks, PresBlock{Kind: BlockTable, Table: &Table{Headers: headers, Rows: rows, CellRoles: roles}})
				continue
			}
		case "answers":
			if lines := answerLines(e.Value); len(lines) > 0 {
				blocks = append(blocks, richBlock(lines...))
				continue
			}
		case "written_paths", "failed_paths", "skipped_paths", "files", "todos", "items", "issues", "data", "questions":
			if lines := pathLines(e.Key, e.Value); len(lines) > 0 {
				blocks = append(blocks, richBlock(lines...))
				continue
			}
		}
		switch vv := e.Value.(type) {
		case string:
			if strings.TrimSpace(vv) != "" && (longJSONKeys[e.Key] || len([]rune(vv)) > argShortValueMax) {
				blocks = append(blocks, richBlock(fieldLine(ArgLabel(e.Key), textSummary(vv), RoleMuted, false)))
				blocks = append(blocks, proseOrOutput(vv, RoleText, false))
			}
		case []any:
			if rows, roles, headers := objectArrayTable(vv); len(rows) > 0 {
				blocks = append(blocks, PresBlock{Kind: BlockTable, Table: &Table{Headers: headers, Rows: rows, CellRoles: roles}})
			} else if len(vv) > 0 {
				blocks = append(blocks, richBlock(fieldLine(ArgLabel(e.Key), fmt.Sprintf("%d items", len(vv)), RoleMuted, false)))
				blocks = append(blocks, codeBlock(prettyValue(vv), "json", 0))
			}
		case map[string]any:
			if len(vv) > 0 {
				blocks = append(blocks, richBlock(fieldLine(ArgLabel(e.Key), fmt.Sprintf("object \u00b7 %d key(s)", len(vv)), RoleMuted, false)))
				blocks = append(blocks, codeBlock(prettyValue(vv), "json", 0))
			}
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, codeBlock(prettyJSONDoc(result), "json", 0))
	}
	if isError {
		blocks = append([]PresBlock{richBlock([]Span{span("error", RoleDanger)})}, blocks...)
	}
	return blocks, true
}

func prettyValue(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func prettyJSONDoc(s string) string {
	if pretty, ok := PrettyJSONText(s); ok {
		return pretty
	}
	return s
}

// resultsTable renders {"path":…,"status":…,"matches":…} arrays.
func resultsTable(v any) ([][]string, [][]Role, []string) {
	items, ok := v.([]any)
	if !ok || len(items) == 0 {
		return nil, nil, nil
	}
	var rows [][]string
	var roles [][]Role
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, nil, nil
		}
		path := ""
		for _, k := range []string{"path", "file_path", "file", "source", "destination"} {
			if s := argStr(m, k); s != "" {
				path = s
				break
			}
		}
		status := argStr(m, "status")
		matches := argStr(m, "matches")
		if matches == "" {
			matches = argStr(m, "applied")
		}
		rows = append(rows, []string{path, status, matches})
		roles = append(roles, []Role{RoleText, statusRole(status), RoleMuted})
	}
	return rows, roles, []string{"path", "status", "matches"}
}

func answerLines(v any) [][]Span {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	var lines [][]Span
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil
		}
		answer := argStr(m, "freeform_text")
		if answer == "" {
			if sel, ok := m["selected"].([]any); ok && len(sel) > 0 {
				var parts []string
				for _, s := range sel {
					parts = append(parts, scalarText(s))
				}
				answer = strings.Join(parts, ", ")
			}
		}
		status := argStr(m, "completion_status")
		if answer == "" {
			answer = status
		}
		role := RoleText
		if status == "answered" || argStr(m, "answered") == "true" {
			role = RoleSuccess
		}
		lines = append(lines, []Span{{Text: argStr(m, "title"), Role: RoleText, Bold: true}, span("  \u2192  ", RoleMuted), Span{Text: answer, Role: role}})
	}
	return lines
}

func pathLines(key string, v any) [][]Span {
	items, ok := v.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	mark := span("\u2022  ", RoleMuted)
	switch key {
	case "failed_paths":
		mark = span("\u2717  ", RoleDanger)
	case "written_paths":
		mark = span("\u2713  ", RoleSuccess)
	}
	var lines [][]Span
	for _, it := range items {
		lines = append(lines, []Span{mark, span(scalarText(it), RoleText)})
	}
	return lines
}

// objectArrayTable renders an array of flat objects (at most six scalar keys)
// as a table with alphabetical columns.
func objectArrayTable(items []any) ([][]string, [][]Role, []string) {
	if len(items) == 0 || len(items) > 50 {
		return nil, nil, nil
	}
	keys := map[string]bool{}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, nil, nil
		}
		for k, v := range m {
			if isJSONScalar(v) {
				keys[k] = true
			}
		}
		if len(keys) > 6 {
			return nil, nil, nil
		}
	}
	headers := make([]string, 0, len(keys))
	for k := range keys {
		headers = append(headers, k)
	}
	sort.Strings(headers)
	var rows [][]string
	var roles [][]Role
	for _, it := range items {
		m := it.(map[string]any)
		row := make([]string, len(headers))
		rol := make([]Role, len(headers))
		for i, k := range headers {
			if v, ok := m[k]; ok {
				row[i] = scalarText(v)
				if r := []rune(row[i]); len(r) > 80 {
					row[i] = string(r[:77]) + "..."
				}
			}
			switch strings.ToLower(k) {
			case "status", "state":
				rol[i] = statusRole(row[i])
			case "id":
				rol[i] = RoleAccent
			}
		}
		rows = append(rows, row)
		roles = append(roles, rol)
	}
	return rows, roles, headers
}

func multiFileWriteTextBlocks(result string, isError bool) []PresBlock {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	var blocks []PresBlock
	var cur [][]Span
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trimmed, "\u2713 "):
			cur = append(cur, []Span{span("\u2713 ", RoleSuccess), span(strings.TrimPrefix(trimmed, "\u2713 "), RoleText)})
		case strings.HasPrefix(trimmed, "\u2717 "):
			cur = append(cur, []Span{span("\u2717 ", RoleDanger), span(strings.TrimPrefix(trimmed, "\u2717 "), RoleText)})
		default:
			if len(cur) > 0 {
				blocks = append(blocks, richBlock(cur...))
				cur = nil
			}
			blocks = append(blocks, richBlock([]Span{span(l, toneFor(isError))}))
		}
	}
	if len(cur) > 0 {
		blocks = append(blocks, richBlock(cur...))
	}
	return blocks
}

// --- Key/value blocks --------------------------------------------------------------

var kvLineRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9 _()/]{0,30}):\s?(.*)$`)

// keyValueBlocks renders "Key: Value" documents (runtime, current_time,
// cron_get, screenshot) as aligned fields; a key with an empty value owns
// the indented block that follows (cron_get's Prompt).
func keyValueBlocks(result string, isError bool) []PresBlock {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	if isError {
		return []PresBlock{proseOrOutput(strings.TrimRight(result, "\n"), RoleDanger, false)}
	}
	var blocks []PresBlock
	var pending [][]Span
	var text []string
	flush := func() {
		if len(pending) > 0 {
			blocks = append(blocks, richBlock(pending...))
			pending = nil
		}
		if len(text) > 0 {
			blocks = append(blocks, proseOrOutput(strings.Join(text, "\n"), RoleText, false))
			text = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		m := kvLineRe.FindStringSubmatch(l)
		if m == nil || strings.HasPrefix(l, " ") {
			text = append(text, l)
			continue
		}
		if m[2] == "" {
			j := i + 1
			var body []string
			for ; j < len(lines); j++ {
				if kvLineRe.FindStringSubmatch(lines[j]) != nil && !strings.HasPrefix(lines[j], " ") {
					break
				}
				body = append(body, lines[j])
			}
			flush()
			blocks = append(blocks, richBlock([]Span{span(m[1], RoleMuted)}))
			if s := strings.TrimRight(strings.Join(body, "\n"), "\n"); s != "" {
				blocks = append(blocks, proseOrOutput(s, RoleText, false))
			}
			i = j - 1
			continue
		}
		role, bold := RoleText, false
		switch m[1] {
		case "ID", "Session ID", "PID":
			role = RoleAccent
		case "Status", "State":
			role, bold = statusRole(m[2]), true
		}
		pending = append(pending, fieldLine(m[1], m[2], role, bold))
	}
	flush()
	if len(blocks) == 0 {
		blocks = append(blocks, proseOrOutput(strings.TrimRight(result, "\n"), RoleText, false))
	}
	return blocks
}

var worktreeRe = regexp.MustCompile(`Created worktree at (\S+) \(branch: ([^)]+)\)\. Base: (\S+) @ (\S+)\.`)

func worktreeBlocks(result string, isError bool) []PresBlock {
	if isError {
		return []PresBlock{proseOrOutput(strings.TrimRight(result, "\n"), RoleDanger, false)}
	}
	m := worktreeRe.FindStringSubmatch(result)
	if m == nil {
		return textOrNotes(result, RoleText)
	}
	blocks := []PresBlock{richBlock(fieldLine("Path", m[1], RoleAccent, true))}
	blocks = append(blocks, richBlock(fieldLine("Branch", m[2], RoleText, false)))
	blocks = append(blocks, richBlock(fieldLine("Base", m[3]+" @ "+m[4], RoleMuted, false)))
	if tail := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(result), m[0])); tail != "" {
		blocks = append(blocks, textBlock(tail, RoleMuted))
	}
	return blocks
}

// --- Short results -----------------------------------------------------------------

var checkLineRe = regexp.MustCompile(`^✓ (.*)$`)
var lanchatSentRe = regexp.MustCompile(`^Message sent to (\S+)(.*)$`)
var memorySavedRe = regexp.MustCompile(`^(project|global) memory (saved|deleted|updated): (\S+)$`)
var desktopNumberedRe = regexp.MustCompile(`^(\d+)\. (.+?): (OK|.+)$`)

func shortResultBlocks(toolName, result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	switch toolName {
	case "sleep":
		return []PresBlock{richBlock([]Span{span(s, RoleMuted)})}
	case "lanchat":
		if m := lanchatSentRe.FindStringSubmatch(s); m != nil {
			return []PresBlock{richBlock([]Span{span("to  ", RoleMuted), Span{Text: m[1], Role: RoleAccent, Bold: true}, span(m[2], RoleMuted)})}
		}
	case "save_memory", "delete_memory":
		if m := memorySavedRe.FindStringSubmatch(s); m != nil {
			return []PresBlock{richBlock([]Span{span(m[1]+" memory "+m[2]+":  ", RoleMuted), Span{Text: m[3], Role: RoleAccent}})}
		}
	case "cron_update", "cron_delete", "cron_pause", "cron_resume", "git_add":
		if m := checkLineRe.FindStringSubmatch(s); m != nil {
			return []PresBlock{richBlock([]Span{span("\u2713 ", RoleSuccess), span(m[1], RoleText)})}
		}
		if toolName == "git_add" {
			return []PresBlock{richBlock([]Span{span("\u2713 ", RoleSuccess), span(s, RoleText)})}
		}
	case "desktop_control":
		lines := strings.Split(s, "\n")
		var rows [][]Span
		for _, l := range lines {
			if m := desktopNumberedRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
				role := RoleSuccess
				if m[3] != "OK" {
					role = RoleDanger
				}
				rows = append(rows, []Span{span(m[1]+". ", RoleMuted), span(m[2]+"  ", RoleText), Span{Text: m[3], Role: role}})
			}
		}
		if len(rows) == len(lines) && len(rows) > 0 {
			return []PresBlock{richBlock(rows...)}
		}
		if s == "OK" {
			return []PresBlock{richBlock([]Span{span("OK", RoleMuted)})}
		}
	case "im":
		return []PresBlock{richBlock([]Span{span(s, RoleSuccess)})}
	}
	return textOrNotes(result, RoleText)
}

// --- Git ------------------------------------------------------------------------------

var porcelainRe = regexp.MustCompile(`^(.{2}) (.+)$`)
var shortHashRe = regexp.MustCompile(`^([0-9a-f]{7,40}) (.*)$`)
var commitHeadRe = regexp.MustCompile(`^\[[^\]]+ [0-9a-f]{7,}\] .*$`)
var filesChangedRe = regexp.MustCompile(`^ *\d+ files? changed(,|$)`)

func gitBlocks(toolName, result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	switch toolName {
	case "git_status":
		var lines [][]Span
		for _, l := range strings.Split(s, "\n") {
			if m := porcelainRe.FindStringSubmatch(l); m != nil {
				lines = append(lines, []Span{span(m[1]+" ", porcelainRole(m[1])), span(m[2], RoleText)})
			} else if strings.TrimSpace(l) != "" {
				lines = append(lines, []Span{span(l, RoleMuted)})
			}
		}
		if len(lines) == 0 {
			return []PresBlock{richBlock([]Span{span("Working tree clean.", RoleMuted)})}
		}
		return []PresBlock{richBlock(lines...)}
	case "git_log":
		var lines [][]Span
		for _, l := range strings.Split(s, "\n") {
			if m := shortHashRe.FindStringSubmatch(l); m != nil {
				lines = append(lines, []Span{span(m[1]+" ", RoleAccent), span(m[2], RoleText)})
			} else if strings.TrimSpace(l) != "" {
				lines = append(lines, []Span{span(l, RoleText)})
			}
		}
		return []PresBlock{richBlock(lines...)}
	case "git_commit":
		var lines [][]Span
		for _, l := range strings.Split(s, "\n") {
			switch {
			case commitHeadRe.MatchString(l):
				lines = append(lines, []Span{{Text: l, Role: RoleAccent, Bold: true}})
			case filesChangedRe.MatchString(l) || strings.HasPrefix(l, " create mode") || strings.HasPrefix(l, " delete mode") ||
				strings.HasPrefix(l, "[pre-commit") || strings.HasPrefix(l, "[Pre-commit") || strings.HasPrefix(l, "[v"):
				lines = append(lines, []Span{span(l, RoleMuted)})
			case strings.TrimSpace(l) == "":
			default:
				lines = append(lines, []Span{span(l, RoleText)})
			}
		}
		return []PresBlock{richBlock(lines...)}
	case "git_diff", "git_show", "git_blame", "pr_delta", "merge_worktree":
		if IsUnifiedDiff(s) {
			return []PresBlock{{Kind: BlockDiff, Text: s}}
		}
	}
	return textOrNotes(result, RoleText)
}

func porcelainRole(code string) Role {
	switch {
	case strings.Contains(code, "?"):
		return RoleAccent
	case strings.Contains(code, "D"):
		return RoleDanger
	case strings.Contains(code, "M"), strings.Contains(code, "T"):
		return RoleWarning
	case strings.Contains(code, "A"), strings.Contains(code, "C"), strings.Contains(code, "R"), strings.Contains(code, "U"):
		return RoleSuccess
	}
	return RoleMuted
}

// --- Search / listing -------------------------------------------------------------------

var searchHitRe = regexp.MustCompile(`^(.+?):(\d+):(.*)$`)
var dirEntryRe = regexp.MustCompile(`^(.+?)\s{2,}\[(dir|file)\](?: \((\d+) bytes\))?$`)

func searchHitBlocks(result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	if strings.HasPrefix(s, "No matches found") || strings.HasPrefix(s, "No results") {
		return []PresBlock{richBlock([]Span{span(s, RoleMuted)})}
	}
	var lines [][]Span
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			lines = append(lines, []Span{span(l, RoleMuted)})
			continue
		}
		m := searchHitRe.FindStringSubmatch(l)
		if m == nil || strings.HasPrefix(l, " ") {
			lines = append(lines, []Span{span(l, RoleText)})
			continue
		}
		lines = append(lines, []Span{span(m[1], RoleMuted), span(":"+m[2]+":", RoleAccent), span(m[3], RoleText)})
	}
	if len(lines) == 0 {
		return []PresBlock{proseOrOutput(s, RoleText, false)}
	}
	return []PresBlock{richBlock(lines...)}
}

func listingBlocks(toolName, result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	if toolName != "list_directory" {
		if strings.HasPrefix(s, "No files matched") {
			return textOrNotes(result, RoleMuted)
		}
		return []PresBlock{proseOrOutput(s, RoleText, false)}
	}
	var lines [][]Span
	for _, l := range strings.Split(s, "\n") {
		m := dirEntryRe.FindStringSubmatch(l)
		if m == nil {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, []Span{span(l, RoleMuted)})
			}
			continue
		}
		name := span(m[1], RoleText)
		if m[2] == "dir" {
			name = Span{Text: m[1], Role: RoleAccent, Bold: true}
		}
		line := []Span{name, span("  ["+m[2]+"]", RoleMuted)}
		if m[3] != "" {
			line = append(line, span(" ("+m[3]+" bytes)", RoleMuted))
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return []PresBlock{richBlock([]Span{span("(empty directory)", RoleMuted)})}
	}
	return []PresBlock{richBlock(lines...)}
}

// --- Web ------------------------------------------------------------------------------------

var webResultTitleRe = regexp.MustCompile(`^(\d+)\. (.*)$`)
var webResultURLRe = regexp.MustCompile(`^\s+URL: (\S+)$`)
var httpErrorRe = regexp.MustCompile(`^(HTTP \d{3}:|fetch failed:)`)

func webSearchBlocks(result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError || strings.HasPrefix(s, "No results") {
		return []PresBlock{textBlock(s, toneOrMuted(isError))}
	}
	var lines [][]Span
	var snippet []string
	flush := func() {
		if len(snippet) > 0 {
			lines = append(lines, []Span{span(strings.Join(snippet, " "), RoleText)})
			snippet = nil
		}
	}
	for _, l := range strings.Split(s, "\n") {
		if m := webResultTitleRe.FindStringSubmatch(l); m != nil {
			flush()
			if len(lines) > 0 {
				lines = append(lines, nil)
			}
			lines = append(lines, []Span{span(m[1]+". ", RoleMuted), Span{Text: m[2], Role: RoleText, Bold: true}})
			continue
		}
		if m := webResultURLRe.FindStringSubmatch(l); m != nil {
			lines = append(lines, []Span{span("   ", RoleText), Span{Text: m[1], Role: RoleAccent, Underline: true}})
			continue
		}
		if strings.TrimSpace(l) != "" {
			snippet = append(snippet, strings.TrimSpace(l))
		}
	}
	flush()
	if len(lines) == 0 {
		return []PresBlock{proseOrOutput(s, RoleText, false)}
	}
	return []PresBlock{richBlock(lines...)}
}

func webFetchBlocks(result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError || httpErrorRe.MatchString(s) {
		return textOrNotes(result, RoleDanger)
	}
	// Drop the echoed prompt: the args already show it.
	if strings.HasPrefix(s, "Prompt: ") {
		if idx := strings.Index(s, "\n\n---\n\n"); idx >= 0 {
			s = strings.TrimSpace(s[idx+len("\n\n---\n\n"):])
		}
	}
	return textOrNotes(s, RoleText)
}

var browserKVRe = regexp.MustCompile(`^(URL|Title): (.*)$`)

func browserBlocks(result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError || strings.Contains(s, "[error_code=") {
		return textOrNotes(result, RoleDanger)
	}
	var fields [][]Span
	var body []string
	for _, l := range strings.Split(s, "\n") {
		if m := browserKVRe.FindStringSubmatch(l); m != nil {
			fields = append(fields, fieldLine(m[1], m[2], RoleAccent, m[1] == "Title"))
			continue
		}
		body = append(body, l)
	}
	var blocks []PresBlock
	if len(fields) > 0 {
		blocks = append(blocks, richBlock(fields...))
	}
	rest := strings.TrimRight(strings.Join(body, "\n"), "\n")
	rest = strings.TrimPrefix(strings.TrimLeft(rest, "\n"), "Result:\n")
	rest = strings.TrimLeft(rest, "\n")
	if rest != "" {
		blocks = append(blocks, proseOrOutput(rest, RoleText, false))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, proseOrOutput(s, RoleText, false))
	}
	return blocks
}

// --- Memory -------------------------------------------------------------------------------------

var memoryEntryRe = regexp.MustCompile(`^\[(\w+)\] (\S+) \(updated ([^)]+)\)`)
var memoryKeyRe = regexp.MustCompile(`^\[(\w+)\] (\S+) \((\d+) archived version\(s\)\):$`)

func memoryBlocks(toolName, result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	lines := strings.Split(s, "\n")
	if toolName != "memory_recall" && toolName != "list_memory" {
		if strings.HasPrefix(s, "no matches") {
			return []PresBlock{richBlock([]Span{span(s, RoleMuted)})}
		}
		return textOrNotes(result, RoleText)
	}
	var blocks []PresBlock
	if toolName == "memory_recall" && len(lines) > 0 {
		blocks = append(blocks, richBlock([]Span{span(lines[0], RoleMuted)}))
		lines = lines[1:]
	}
	var header []Span
	var body []string
	flush := func() {
		if len(header) > 0 {
			blocks = append(blocks, richBlock(header))
			if s := strings.TrimRight(strings.Join(body, "\n"), "\n"); s != "" {
				blocks = append(blocks, proseOrOutput(s, RoleText, false))
			}
		}
		header, body = nil, nil
	}
	for _, l := range lines {
		if m := memoryKeyRe.FindStringSubmatch(l); m != nil {
			flush()
			header = []Span{span("["+m[1]+"] ", RoleMuted), Span{Text: m[2], Role: RoleAccent, Bold: true}, span(" ("+m[3]+" archived versions)", RoleMuted)}
			continue
		}
		if m := memoryEntryRe.FindStringSubmatch(l); m != nil {
			flush()
			header = []Span{span("["+m[1]+"] ", RoleMuted), Span{Text: m[2], Role: RoleAccent, Bold: true}, span(" ("+m[3]+")", RoleMuted)}
			rest := strings.TrimSpace(l[len(m[0]):])
			if rest != "" {
				body = append(body, rest)
			}
			continue
		}
		body = append(body, l)
	}
	flush()
	if len(blocks) == 0 {
		blocks = append(blocks, proseOrOutput(s, RoleText, false))
	}
	return blocks
}

// --- CI / LSP / MCP ---------------------------------------------------------------------------

var ciStateRe = regexp.MustCompile(`^CI (PASSED|IN PROGRESS|FAILED|CANCELLED|SKIPPED|SUCCESS) for branch "(.*?)" \((.*?)/([^)]+)\)`)

func ciStatusBlocks(result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	var blocks []PresBlock
	for _, l := range strings.Split(s, "\n") {
		if m := ciStateRe.FindStringSubmatch(l); m != nil {
			blocks = append(blocks, richBlock([]Span{span("CI ", RoleMuted), Span{Text: m[1], Role: statusRole(m[1]), Bold: true},
				span("  branch ", RoleMuted), span(m[2], RoleText), span("  ("+m[3]+"/"+m[4]+")", RoleMuted)}))
			continue
		}
		if strings.HasPrefix(l, "Workflow:") || strings.HasPrefix(l, "Run ID:") || strings.HasPrefix(l, "Check again") {
			blocks = append(blocks, richBlock([]Span{span(l, RoleMuted)}))
			continue
		}
		if strings.TrimSpace(l) != "" {
			blocks = append(blocks, richBlock([]Span{span(l, RoleText)}))
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, proseOrOutput(s, RoleText, false))
	}
	return blocks
}

var symbolLineRe = regexp.MustCompile(`^(.+?) \((\d+)\) (\d+:\d+-\d+:\d+)$`)

func lspBlocks(result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if isError {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	if strings.HasPrefix(s, "no supported LSP server") || strings.HasPrefix(s, "[cached") {
		return []PresBlock{richBlock([]Span{span(s, RoleMuted)})}
	}
	var lines [][]Span
	for _, l := range strings.Split(s, "\n") {
		m := symbolLineRe.FindStringSubmatch(l)
		if m == nil {
			if strings.TrimSpace(l) != "" {
				lines = append(lines, []Span{span(l, RoleText)})
			}
			continue
		}
		lines = append(lines, []Span{Span{Text: m[1], Role: RoleAccent, Bold: true}, span(" ("+m[2]+") ", RoleMuted), span(m[3], RoleMuted)})
	}
	if len(lines) == 0 {
		return []PresBlock{proseOrOutput(s, RoleText, false)}
	}
	return []PresBlock{richBlock(lines...)}
}

func mcpResultBlocks(toolName, result string, isError bool) []PresBlock {
	s := strings.TrimRight(result, "\n")
	if strings.HasPrefix(s, "mcp[") && strings.Contains(s, "]: API Error:") {
		return []PresBlock{proseOrOutput(s, RoleDanger, false)}
	}
	if isError {
		return textOrNotes(result, RoleDanger)
	}
	if pretty, ok := PrettyJSONText(s); ok {
		return []PresBlock{codeBlock(pretty, "json", 0)}
	}
	return textOrNotes(result, RoleText)
}
