package tool

import (
	"regexp"
	"strings"
)

// Output panels: tool output rendered as a terminal-like transcript — one
// styled line per output line on a panel background. Only status vocabulary,
// durations and timestamps are coloured; the text itself is never rewritten.

var (
	// Status words that tools print in their output (go test, CI/gh, job
	// blocks, agent runs). Longer phrases come first so they win the match.
	statusTokenRe = regexp.MustCompile(`\b(completed success(?:fully)?|completed failure|success|succeeded|passed|completed|failure|failed|cancelled|canceled|in_progress|queued|skipped|pending|running)\b`)
	durationRe    = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|µs|ms|s|m\d+s)\b`)
	stampRe       = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})?)?\b|\b\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})?\b`)
	// tokenRe scans a line for every colourable token in one pass; group 1 is
	// the status-word alternative.
	tokenRe         = regexp.MustCompile(statusTokenRe.String() + `|` + durationRe.String() + `|` + stampRe.String())
	separatorLineRe = regexp.MustCompile(`^[\-=*~_+#]{3,}$`)
	mutedLineRe     = regexp.MustCompile(`^(?:===\s|\? {2,}|#|(?:create|delete|rename) mode |\[(?:pre-commit|Pre-commit scan|Overseer:))`)
	dangerLineRe    = regexp.MustCompile(`^(?:panic:|fatal error:|goroutine \d+ |exit status \d+)`)
	testResultRe    = regexp.MustCompile(`^(--- (?:FAIL|PASS|SKIP))(?::|\b)`)
	// A leading short commit hash ("1fb46a1f4 Merge pull request …") is
	// accent-coloured like git_log rows.
	terminalHashRe = regexp.MustCompile(`^([0-9a-f]{7,12}) `)

	// verdictTokens colours a leading token ("ok  \tpkg\t1.2s", "MERGED 1fb…",
	// "Error: …"); the rest of the line keeps the default tone.
	verdictTokens = map[string]Role{
		"ok": RoleSuccess, "PASS": RoleSuccess, "MERGED": RoleSuccess, "\u2713": RoleSuccess, "\u2714": RoleSuccess,
		"FAIL": RoleDanger, "\u2717": RoleDanger, "\u00d7": RoleDanger, "ERROR": RoleDanger, "Error": RoleDanger, "error": RoleDanger,
		"SKIP": RoleMuted, "CLOSED": RoleMuted, "OPEN": RoleAccent,
		"WARN": RoleWarning, "WARNING": RoleWarning, "Warning": RoleWarning, "warning": RoleWarning,
	}
	statusWordRole = map[string]Role{
		"completed success": RoleSuccess, "completed successfully": RoleSuccess, "completed failure": RoleDanger,
		"success": RoleSuccess, "succeeded": RoleSuccess, "passed": RoleSuccess, "completed": RoleSuccess,
		"failure": RoleDanger, "failed": RoleDanger, "cancelled": RoleDanger, "canceled": RoleDanger,
		"in_progress": RoleWarning, "queued": RoleWarning, "pending": RoleWarning, "running": RoleWarning,
		"skipped": RoleMuted,
	}
)

// PlainLines splits text into one span per line coloured tone. Use for outputs
// whose lines carry no status semantics (file listings, UI trees, reports).
func PlainLines(text string, tone Role) [][]Span {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	out := make([][]Span, len(lines))
	for i, l := range lines {
		out[i] = []Span{span(l, tone)}
	}
	return out
}

// TerminalLines colours console-style output: go test verdicts, CI/job state
// words, warnings and errors, with durations and timestamps dimmed. Lines
// without a recognised marker keep tone (danger for failed calls).
func TerminalLines(text string, tone Role) [][]Span {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	out := make([][]Span, len(lines))
	for i, l := range lines {
		out[i] = terminalLine(l, tone)
	}
	return out
}

func terminalLine(l string, tone Role) []Span {
	indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
	rest := l[len(indent):]
	if rest == "" {
		return []Span{span(l, tone)}
	}
	if m := testResultRe.FindStringSubmatch(rest); m != nil {
		role := RoleMuted
		switch {
		case strings.HasPrefix(m[1], "--- FAIL"):
			role = RoleDanger
		case strings.HasPrefix(m[1], "--- PASS"):
			role = RoleSuccess
		}
		spans := []Span{}
		if indent != "" {
			spans = append(spans, span(indent, tone))
		}
		return append(spans, span(m[1], role), span(rest[len(m[1]):], tone))
	}
	if mutedLineRe.MatchString(rest) || separatorLineRe.MatchString(rest) || stampRe.FindString(rest) == rest {
		return []Span{span(l, RoleMuted)}
	}
	if dangerLineRe.MatchString(rest) {
		spans := []Span{span(rest, RoleDanger)}
		if indent != "" {
			spans = append([]Span{span(indent, tone)}, spans...)
		}
		return spans
	}
	// git status --short / porcelain lines inside command output: "XY path"
	// (the index column may be a space, so the whole line is inspected).
	if code, path, ok := porcelainLine(l); ok {
		return []Span{span(code+" ", porcelainCodeRole(code)), span(path, RoleText)}
	}
	if m := terminalHashRe.FindStringSubmatch(rest); m != nil {
		spans := []Span{}
		if indent != "" {
			spans = append(spans, span(indent, tone))
		}
		return append(spans, span(m[1], RoleAccent), span(rest[len(m[1]):], tone))
	}
	spans := []Span{}
	if indent != "" {
		spans = append(spans, span(indent, tone))
	}
	spans, rest = appendVerdict(spans, rest)
	last := 0
	for _, loc := range tokenRe.FindAllStringSubmatchIndex(rest, -1) {
		if loc[0] > last {
			spans = append(spans, span(rest[last:loc[0]], tone))
		}
		role := RoleMuted
		if loc[2] >= 0 {
			role = statusWordRole[rest[loc[2]:loc[3]]]
		}
		spans = append(spans, span(rest[loc[0]:loc[1]], role))
		last = loc[1]
	}
	if last < len(rest) || len(spans) == 0 {
		spans = append(spans, span(rest[last:], tone))
	}
	return spans
}

// porcelainLine recognizes a `git status --short` row: two status columns
// (space or M/A/D/R/C/U/?) then a space and a path.
func porcelainLine(rest string) (code, path string, ok bool) {
	if len(rest) < 4 || rest[2] != ' ' {
		return "", "", false
	}
	isCode := func(b byte) bool {
		return b == 'M' || b == 'A' || b == 'D' || b == 'R' || b == 'C' || b == 'U' || b == '?'
	}
	indexCode, workCode := isCode(rest[0]), isCode(rest[1])
	if !(indexCode || rest[0] == ' ') || !(workCode || (indexCode && rest[1] == ' ')) {
		return "", "", false
	}
	return rest[:2], rest[3:], true
}

func porcelainCodeRole(code string) Role {
	switch {
	case strings.Contains(code, "?"):
		return RoleAccent
	case strings.Contains(code, "D"), strings.Contains(code, "U"):
		return RoleDanger
	case strings.Contains(code, "A"):
		return RoleSuccess
	default:
		return RoleWarning
	}
}

// appendVerdict colours a leading verdict token ("ok", "MERGED", "Error:",
// "warning:") and returns the remainder of the line.
func appendVerdict(spans []Span, rest string) ([]Span, string) {
	tok := rest
	if idx := strings.IndexAny(rest, " \t"); idx >= 0 {
		tok = rest[:idx]
	}
	role, ok := verdictTokens[tok]
	if !ok && strings.HasSuffix(tok, ":") {
		role, ok = verdictTokens[strings.TrimSuffix(tok, ":")]
	}
	if !ok {
		return spans, rest
	}
	return append(spans, span(tok, role)), rest[len(tok):]
}

// proseOrOutput renders a tool's text result: one line stays inline text,
// several lines become an output panel (colourised when colorize).
func proseOrOutput(s string, tone Role, colorize bool) PresBlock {
	if !strings.Contains(s, "\n") {
		return textBlock(s, tone)
	}
	if colorize {
		return outputBlock(TerminalLines(s, tone))
	}
	return outputBlock(PlainLines(s, tone))
}
