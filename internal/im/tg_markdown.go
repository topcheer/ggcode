package im

import (
	"strings"
	"unicode/utf8"
)

const mdv2Special = "_*[]()~`>#+-=|{}.!"

func isMDV2Special(c byte) bool {
	return strings.ContainsRune(mdv2Special, rune(c))
}

// isMDV2Escapable reports whether c must be preceded by a backslash in
// MarkdownV2 plain text: the reserved characters plus the escape character
// itself. An unescaped '\' makes Telegram reject the whole message with
// 400 "can't parse entities".
func isMDV2Escapable(c byte) bool {
	return c == '\\' || isMDV2Special(c)
}

// escapeMDV2Code escapes the characters that are special inside pre/code
// entities: per the Bot API every '\' and '`' there must be preceded by a
// backslash. Other characters are left alone.
func escapeMDV2Code(s string) string {
	if !strings.ContainsAny(s, "\\`") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' || s[i] == '`' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func EscapeMarkdownV2(text string) string {
	var b strings.Builder
	b.Grow(len(text) + len(text)/4)

	lines := strings.Split(text, "\n")
	inCodeBlock := false

	for li, line := range lines {
		if li > 0 {
			b.WriteByte('\n')
		}

		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCodeBlock = !inCodeBlock

			b.WriteString(line)
			continue
		}

		if inCodeBlock {

			b.WriteString(escapeMDV2Code(line))
			continue
		}

		escapeLine(&b, line)
	}

	return b.String()
}

func escapeLine(b *strings.Builder, line string) {
	i := 0
	n := len(line)

	for i < n {
		c := line[i]

		if c == '`' {
			j := i + 1
			for j < n && line[j] != '`' {
				j++
			}
			if j < n {

				b.WriteByte('`')
				b.WriteString(escapeMDV2Code(line[i+1 : j]))
				b.WriteByte('`')
				i = j + 1
				continue
			}

			b.WriteString("\\`")
			i++
			continue
		}

		if c == '*' && i+1 < n && line[i+1] == '*' {
			if end := findClosingSeq(line, i+2, '*'); end >= 0 {

				b.WriteString("**")
				escapeText(b, line[i+2:end])
				b.WriteString("**")
				i = end + 2
				continue
			}
		}

		if c == '_' && i+1 < n && line[i+1] == '_' {
			if end := findClosingSeq(line, i+2, '_'); end >= 0 {
				b.WriteString("__")
				escapeText(b, line[i+2:end])
				b.WriteString("__")
				i = end + 2
				continue
			}
		}

		if c == '~' && i+1 < n && line[i+1] == '~' {
			if end := findClosingSeq(line, i+2, '~'); end >= 0 {
				b.WriteString("~~")
				escapeText(b, line[i+2:end])
				b.WriteString("~~")
				i = end + 2
				continue
			}
		}

		if c == '!' && i+1 < n && line[i+1] == '[' {
			if end := findLinkEnd(line, i+1); end > 0 {

				altStart := i + 2
				altEnd := strings.IndexByte(line[altStart:], ']')
				if altEnd >= 0 {
					altEnd += altStart
					b.WriteString("![")
					escapeText(b, line[altStart:altEnd])
					b.WriteString("](")
					urlEnd := end - 1
					escapeMDV2LinkURL(b, line[altEnd+2:urlEnd+1])
					b.WriteString(")")
					i = end + 1
					continue
				}
			}
		}

		if c == '[' {
			if end := findLinkEnd(line, i); end > 0 {
				altEnd := strings.IndexByte(line[i+1:], ']')
				if altEnd >= 0 {
					altEnd += i + 1
					b.WriteString("[")
					escapeText(b, line[i+1:altEnd])
					b.WriteString("](")
					urlEnd := end - 1
					escapeMDV2LinkURL(b, line[altEnd+2:urlEnd+1])
					b.WriteString(")")
					i = end + 1
					continue
				}
			}
		}

		if isMDV2Escapable(c) {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
		i++
	}
}

func escapeMDV2LinkURL(b *strings.Builder, url string) {
	for i := 0; i < len(url); i++ {
		if url[i] == ')' || url[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(url[i])
	}
}

func escapeText(b *strings.Builder, text string) {
	for i := 0; i < len(text); i++ {
		c := text[i]
		if isMDV2Escapable(c) {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
}

func findClosingSeq(line string, start int, ch byte) int {
	for i := start; i+1 < len(line); i++ {
		if line[i] == ch && line[i+1] == ch {
			return i
		}

		if line[i] == '`' {
			return -1
		}
	}
	return -1
}

func findLinkEnd(line string, bracketStart int) int {

	bracketEnd := strings.IndexByte(line[bracketStart:], ']')
	if bracketEnd < 0 {
		return -1
	}
	bracketEnd += bracketStart

	if bracketEnd+1 >= len(line) || line[bracketEnd+1] != '(' {
		return -1
	}

	depth := 0
	for i := bracketEnd + 2; i < len(line); i++ {
		switch line[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// tgMinChunkRunes is the smallest chunk worth emitting before the budget; a
// shorter one means the newline preference picked a point right at the start.
const tgMinChunkRunes = 8

// splitTGFormatted splits already-escaped Telegram text (MarkdownV2 or HTML)
// into chunks of at most maxLen runes. A boundary never cuts a MarkdownV2
// "\\x" escape pair or a multi-rune entity marker, never cuts an HTML character
// reference, and a MarkdownV2 entity that is still open at the boundary is
// closed at the end of the chunk and reopened at the start of the next one, so
// Telegram never sees an unterminated entity (which it rejects with 400
// "can't parse entities", losing the whole message).
func splitTGFormatted(text string, maxLen int, html bool) []string {
	text = strings.TrimSpace(text)
	if text == "" || maxLen <= 0 {
		return []string{text}
	}
	runes := []rune(text)
	if len(runes) <= maxLen {
		return []string{text}
	}

	var chunks []string
	prefix := "" // markers reopening entities carried over from the previous chunk
	for start := 0; start < len(runes); {
		bodyBudget := maxLen - utf8.RuneCountInString(prefix)
		if bodyBudget < 1 {
			bodyBudget = 1
		}
		if len(runes)-start <= bodyBudget {
			chunks = append(chunks, prefix+string(runes[start:]))
			break
		}

		end := start
		closing := ""
		for budget := bodyBudget; ; {
			end = start + preferredRuneSplit(runes[start:], budget, false, false)
			if end-start < tgMinChunkRunes {
				// A newline right after the opening fence would make the chunk
				// nothing but "```\n```"; fall back to the hard boundary.
				end = start + preferredRuneSplit(runes[start:], budget, false, true)
			}
			if html {
				end = tgHTMLSafeBoundary(runes, start, end)
				closing = ""
				break
			}
			end = tgEscapeSafeBoundary(runes, start, end)
			// Keep a link whole: if the cut lands inside [text](url), move it
			// before the link so the entire link lands in the next chunk.
			for {
				var linkStart int
				closing, linkStart = tgScanMDV2(prefix + string(runes[start:end]))
				if linkStart < 0 {
					break
				}
				moved := start + linkStart - utf8.RuneCountInString(prefix)
				if moved <= start || moved >= end {
					break
				}
				end = tgEscapeSafeBoundary(runes, start, moved)
			}
			used := utf8.RuneCountInString(prefix) + (end - start) + utf8.RuneCountInString(closing)
			if used <= maxLen {
				break
			}
			next := budget - (used - maxLen)
			if next < 1 || next >= budget {
				break
			}
			budget = next
		}

		if end <= start {
			end = start + 1
			closing = ""
		}
		chunks = append(chunks, prefix+string(runes[start:end])+closing)
		start = end
		prefix = closing
	}
	return chunks
}

// tgEscapeSafeBoundary moves a MarkdownV2 cut backwards until it no longer
// splits a "\\x" escape pair or a multi-rune entity marker (** __ ~~ ]( ```)
// and does not leave a raw '!' (the image marker) dangling at the end.
func tgEscapeSafeBoundary(runes []rune, start, end int) int {
	for end > start {
		prev := runes[end-1]
		if prev == '\\' {
			// The cut is safe only after a whole number of escape pairs: an odd
			// run of backslashes before it means the last pair is split.
			n := 0
			for i := end - 1; i >= start && runes[i] == '\\'; i-- {
				n++
			}
			if n%2 == 1 {
				end--
				continue
			}
			break
		}
		if end >= len(runes) || end-start <= 1 {
			break
		}
		cur := runes[end]
		if (prev == cur && (cur == '*' || cur == '_' || cur == '~' || cur == '`')) || (prev == ']' && cur == '(') || prev == '!' {
			end--
			continue
		}
		break
	}
	return end
}

// tgHTMLSafeBoundary moves an HTML cut backwards when it lands inside a
// character reference such as "&amp;".
func tgHTMLSafeBoundary(runes []rune, start, end int) int {
	if end >= len(runes) || end <= start {
		return end
	}
	for i := end - 1; i >= start && i >= end-10; i-- {
		if runes[i] != '&' {
			continue
		}
		if runes[i+1] != '#' && (runes[i+1] < 'a' || runes[i+1] > 'z') && (runes[i+1] < 'A' || runes[i+1] > 'Z') {
			return end
		}
		for j := i + 1; j < end; j++ {
			if runes[j] == ';' {
				return end // the reference is complete before the cut
			}
		}
		return i
	}
	return end
}

// tgScanMDV2 walks a chunk of escaped MarkdownV2 text that begins with no open
// entity and returns the closing markers for the entities still open at its end
// (innermost first) plus the rune offset at which an unterminated link starts,
// or -1. Escape pairs are skipped, so only the markers EscapeMarkdownV2 emits
// are interpreted.
func tgScanMDV2(s string) (closing string, openLinkStart int) {
	runes := []rune(s)
	openLinkStart = -1
	var stack []string
	var linkStarts []int
	push := func(marker string, at int) {
		stack = append(stack, marker)
		linkStarts = append(linkStarts, at)
	}
	pop := func() {
		stack = stack[:len(stack)-1]
		linkStarts = linkStarts[:len(linkStarts)-1]
	}
	top := func() string {
		if len(stack) == 0 {
			return ""
		}
		return stack[len(stack)-1]
	}
	toggle := func(marker string, at int) {
		if top() == marker {
			pop()
			return
		}
		push(marker, at)
	}

	for i := 0; i < len(runes); i++ {
		r := runes[i]
		nextIs := func(c rune) bool { return i+1 < len(runes) && runes[i+1] == c }
		if r == '\\' {
			i++ // escaped character: not a marker
			continue
		}
		// Inside pre/code entities and link text/URLs only the closing
		// delimiter is special; EscapeMarkdownV2 leaves the other characters
		// raw there because Telegram does not parse entities inside them.
		switch top() {
		case "```":
			if r == '`' && nextIs('`') && i+2 < len(runes) && runes[i+2] == '`' {
				pop()
				i += 2
			}
			continue
		case "`":
			if r == '`' {
				pop()
			}
			continue
		case "[":
			if r == ']' && nextIs('(') {
				stack[len(stack)-1] = "]("
				i++
			}
			continue
		case "](":
			if r == ')' {
				pop()
			}
			continue
		}
		switch {
		case r == '`' && nextIs('`') && i+2 < len(runes) && runes[i+2] == '`':
			push("```", i)
			i += 2
		case r == '`':
			push("`", i)
		case r == '*' && nextIs('*'):
			toggle("**", i)
			i++
		case r == '_' && nextIs('_'):
			toggle("__", i)
			i++
		case r == '~' && nextIs('~'):
			toggle("~~", i)
			i++
		case r == '[':
			push("[", i)
		}
	}

	for j := len(stack) - 1; j >= 0; j-- {
		switch stack[j] {
		case "[", "](":
			// A link cannot be closed synthetically; the caller moves the cut.
			continue
		}
		closing += stack[j]
	}
	for j, marker := range stack {
		if marker == "[" || marker == "](" {
			openLinkStart = linkStarts[j]
			break
		}
	}
	return closing, openLinkStart
}
