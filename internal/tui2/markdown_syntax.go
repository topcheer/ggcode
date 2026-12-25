package tui2

import (
	"strings"
	"unicode"
)

// rendersAsMarkdown reports whether a message body goes through the markdown
// widget or stays plain text. Plain text is the rendering every message body
// had before markdown: the word-wrapped text widget, every "\n" a line.
// Markdown is the markdown widget - but go-opentui's parser joins the single
// newlines inside a paragraph (a CommonMark soft break: markdown_parse.go
// trims each line and joins the paragraph with spaces; inlineGlyphs flattens
// "\n") and has no hard-break syntax, so a multi-line paste rendered as
// markdown comes out as one run-on paragraph. The desktop renders with
// `breaks: true` and keeps the lines; until the widget grows such an option
// (see the PR's "left open"), the rule here keeps line breaks for text that
// does not need the markdown renderer to read as written.
//
// The rule is deliberately conservative - line breaks win unless the text
// carries markdown syntax:
//
//   - A BLOCK construct on any line (a ``` or ~~~ fence, a # heading, a - * +
//     or numbered list item, a > quote, a | a | b | table row, a --- / *** /
//     ___ rule, an HTML block) makes the body markdown: a list, a table or a
//     code block must render as such, and its prose paragraphs then follow
//     the markdown contract (their single line breaks are joined).
//   - Otherwise INLINE markdown only (a backtick, a ]( link, an autolink or a
//     bare http(s) URL, a *em* or _em_ pair on one line with non-space at the
//     inner edges) makes the body markdown only when the text has no soft
//     break - no line of text directly followed by another. Nothing is lost
//     then (blank-line-separated paragraphs render as paragraphs either way);
//     with a soft break the line breaks win and the body stays plain.
//   - Everything else - shell commands, pasted logs, prose with snake_case
//     identifiers, "[INFO] started" - is plain text.
//
// One rule for all three message paths that became markdown (user rows,
// free-text system rows, the tool-row message preview), applied in both their
// height model and their draw; pinned by zz_plain_stays_plain_test.go.
func rendersAsMarkdown(text string) bool {
	if hasMarkdownBlock(text) {
		return true
	}
	return hasMarkdownInline(text) && !hasSoftBreak(text)
}

// markdownLines splits text the way the parser does (CRLF and CR read as LF).
func markdownLines(text string) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.Split(text, "\n")
}

// hasMarkdownBlock reports whether any line starts a markdown block construct.
func hasMarkdownBlock(text string) bool {
	for _, line := range markdownLines(text) {
		if markdownBlockLine(line) {
			return true
		}
	}
	return false
}

// markdownBlockLine reports whether line starts a block construct, mirroring
// the parser's block starts (go-opentui widgets/markdown_parse.go: fenceStart,
// headingStart, isRuleLine, quoteStart, listItemStart), the pipe tables
// markdown_tables.go splits out before the parser, and CommonMark's HTML
// blocks (which the parser would otherwise join into a paragraph).
func markdownBlockLine(line string) bool {
	if leadingIndent(line) > 3 {
		return false
	}
	s := strings.TrimLeft(line, " \t")
	switch {
	case strings.HasPrefix(s, "```"), strings.HasPrefix(s, "~~~"):
		return true
	case strings.HasPrefix(s, ">"):
		return true
	case isMarkdownRule(s):
		return true
	case strings.HasPrefix(s, "|") && strings.Count(s, "|") >= 2:
		// A table row (| a | b |); a tree diagram's "|-- src" has one pipe.
		return true
	case isMarkdownHeading(s), isMarkdownListItem(s), isMarkdownHTMLBlock(s):
		return true
	}
	return false
}

// leadingIndent counts leading spaces as 1 and tabs as 4 (the parser's
// leadingIndent).
func leadingIndent(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

// isMarkdownHeading: one to six '#' followed by a space or tab ("#foo" is a
// word).
func isMarkdownHeading(s string) bool {
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	return n >= 1 && n <= 6 && n < len(s) && (s[n] == ' ' || s[n] == '\t')
}

// isMarkdownRule: three or more of one of - * _ with nothing but whitespace
// beside them ("---", "*** ", "___").
func isMarkdownRule(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 3 {
		return false
	}
	ch := s[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

// isMarkdownListItem: "- ", "* " or "+ " bullets and "1. " / "1) " ordered
// items.
func isMarkdownListItem(s string) bool {
	if len(s) >= 2 && (s[0] == '-' || s[0] == '*' || s[0] == '+') && (s[1] == ' ' || s[1] == '\t') {
		return true
	}
	j := 0
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	return j > 0 && j+1 < len(s) && (s[j] == '.' || s[j] == ')') && (s[j+1] == ' ' || s[j+1] == '\t')
}

// markdownHTMLBlockTags are CommonMark's block-level tag names (type 6 HTML
// blocks); a line opening one of them is a block, as are comments,
// declarations, CDATA and processing instructions (types 1-5) - none of which
// the parser renders, so left alone they would join into a paragraph.
var markdownHTMLBlockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "base": true, "basefont": true, "blockquote": true,
	"body": true, "caption": true, "center": true, "col": true, "colgroup": true, "dd": true, "details": true,
	"dialog": true, "dir": true, "div": true, "dl": true, "dt": true, "fieldset": true, "figcaption": true,
	"figure": true, "footer": true, "form": true, "frame": true, "frameset": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "head": true, "header": true, "hr": true, "html": true,
	"iframe": true, "legend": true, "li": true, "link": true, "main": true, "menu": true, "menuitem": true,
	"nav": true, "noframes": true, "ol": true, "optgroup": true, "option": true, "p": true, "param": true,
	"search": true, "section": true, "summary": true, "table": true, "tbody": true, "td": true, "tfoot": true,
	"th": true, "thead": true, "title": true, "tr": true, "track": true, "ul": true,
}

// isMarkdownHTMLBlock reports whether s opens an HTML block: a comment, a
// processing instruction, a declaration, CDATA, or "<" plus a block-level tag
// name closed by whitespace, ">" or "/>" ("<details>", "<p>", "</div>" are
// blocks; "<nil>", "<-ch" and "<http://x>" autolinks are not).
func isMarkdownHTMLBlock(s string) bool {
	if !strings.HasPrefix(s, "<") {
		return false
	}
	if strings.HasPrefix(s, "<!--") || strings.HasPrefix(s, "<?") || strings.HasPrefix(s, "<![CDATA[") {
		return true
	}
	if len(s) > 2 && s[1] == '!' && isASCIILetter(s[2]) {
		return true
	}
	name := s[1:]
	if strings.HasPrefix(name, "/") {
		name = name[1:]
	}
	end := 0
	for end < len(name) && isASCIILetter(name[end]) {
		end++
	}
	if end == 0 {
		return false
	}
	tag := strings.ToLower(name[:end])
	rest := name[end:]
	return markdownHTMLBlockTags[tag] && (rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '>' || strings.HasPrefix(rest, "/>"))
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// hasMarkdownInline reports whether any line carries inline markdown the
// parser would render: code spans, links, autolinks, bare URLs, emphasis.
func hasMarkdownInline(text string) bool {
	for _, line := range markdownLines(text) {
		if markdownInlineLine(line) {
			return true
		}
	}
	return false
}

func markdownInlineLine(line string) bool {
	if strings.Contains(line, "`") || strings.Contains(line, "](") {
		// A code span, a [label](url) link or an ![img](url).
		return true
	}
	if strings.Contains(line, "<http://") || strings.Contains(line, "<https://") || strings.Contains(line, "<mailto:") || hasBareURL(line) {
		return true
	}
	return emphasisPair(line, '*') || emphasisPair(line, '_')
}

// hasBareURL reports an http:// or https:// URL not glued to a word before it
// (the parser's matchBareURL; the schemes are only matched here, never
// fetched - the markdown widget owns the link).
func hasBareURL(line string) bool {
	for _, scheme := range []string{"http://", "https://"} {
		for i := 0; ; {
			j := strings.Index(line[i:], scheme)
			if j < 0 {
				break
			}
			k := i + j
			if k == 0 || !isWordRune(rune(line[k-1])) {
				return true
			}
			i = k + 1
		}
	}
	return false
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// emphasisPair reports a *em*, **strong** or _em_ pair on one line with
// non-space at the inner edges, mirroring the parser's matchEmphasis: an
// opener is not followed by whitespace, a closer is not preceded by one, and
// "_" is additionally not flanked by word runes on the outside, so
// snake_case and a_b c_d stay plain.
func emphasisPair(line string, ch rune) bool {
	r := []rune(line)
	for i := 0; i < len(r); i++ {
		if r[i] != ch {
			continue
		}
		if i+1 >= len(r) || unicode.IsSpace(r[i+1]) {
			continue
		}
		if ch == '_' && i > 0 && isWordRune(r[i-1]) {
			continue
		}
		for j := i + 1; j < len(r); j++ {
			if r[j] != ch || unicode.IsSpace(r[j-1]) {
				continue
			}
			if ch == '_' && j+1 < len(r) && isWordRune(r[j+1]) {
				continue
			}
			return true
		}
	}
	return false
}

// hasSoftBreak reports whether a line of text is directly followed by another
// one - the newline the markdown parser joins into a space. Blank-line
// separated paragraphs are not soft breaks.
func hasSoftBreak(text string) bool {
	lines := markdownLines(text)
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" && strings.TrimSpace(lines[i-1]) != "" {
			return true
		}
	}
	return false
}
