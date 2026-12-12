package permission

import "strings"

// The detectors in this package read command text. A shell does not read a
// command as plain text: it skips comments, and it reads an escaped character
// as data whatever that character is. Until v1.3.307 every detector here
// tracked quotes with a plain toggle and never skipped comments, so the
// detectors and the shell disagreed about what a command does as soon as a
// command carried a comment line with an apostrophe (`# the user's probe`) or
// a redirect (`# restore with: cat bak > /etc/hosts`), or an escaped quote.
// Agents start most commands with such a comment line. The shell_lex reader
// below follows the POSIX rules that sh, bash and zsh share, so the detectors
// judge the command the shell will actually run.
//
// Where POSIX shells and PowerShell read the same text differently (a
// backslash before a quote character), a reading cannot be trusted to say
// what is data and what is code. stripShellComments then keeps the text as it
// is: a comment that is not removed can only cost a prompt, while command
// text that is wrongly removed would hide a command from the detectors.

// shellTok is one character of a command, as the shell reads it.
type shellTok struct {
	r     rune // the character
	i     int  // its index in the command, in runes
	quote rune // quoting in effect before the character: 0, '\'' or '"'
	esc   bool // the shell reads it through a backslash: never an operator
}

// shellRead is what walkShell found besides the characters it handed over.
type shellRead struct {
	// syncLost reports a backslash or backtick directly before a quote
	// character, where a POSIX shell and PowerShell disagree about whether
	// a string opens.
	syncLost bool
	// comments lists each comment as a half-open span of rune indexes.
	comments [][2]int
}

// isShellWordBreak reports whether an unquoted character ends the word before
// it. A '#' that follows one of these begins a comment.
func isShellWordBreak(c rune) bool {
	switch c {
	case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')', '<', '>':
		return true
	}
	return false
}

// walkShell hands every character that is code to visit, in order, and skips
// comments. Comment characters are not visited; the newline that ends a
// comment is. An opening quote is visited with quote == 0, a closing quote
// with the quote it closes. The backslash of an escape is not visited either;
// the character it escapes is, with esc set.
//
// dquoteEscape selects the reading of `\"` inside a double-quoted string: an
// escaped quote for a POSIX shell, two ordinary characters for PowerShell.
func walkShell(cmd string, dquoteEscape bool, visit func(shellTok)) shellRead {
	var read shellRead
	runes := []rune(cmd)
	var quote rune
	ansiC, wordStart := false, true
	var prev shellTok
	emit := func(t shellTok) {
		prev = t
		visit(t)
	}
	comment := func(from, to int) { // to is the index of the last comment rune
		read.comments = append(read.comments, [2]int{from, to + 1})
	}
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if quote == '\'' {
			if c == '\\' && ansiC && i+1 < len(runes) {
				if runes[i+1] == '\'' {
					read.syncLost = true
				}
				i++
				emit(shellTok{r: runes[i], i: i, quote: '\'', esc: true})
				continue
			}
			emit(shellTok{r: c, i: i, quote: '\''})
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if quote == '"' {
			if c == '\\' && i+1 < len(runes) {
				n := runes[i+1]
				if n == '"' {
					read.syncLost = true
				}
				if n == '\n' || (dquoteEscape && (n == '"' || n == '\\' || n == '$' || n == '`')) {
					i++
					emit(shellTok{r: n, i: i, quote: '"', esc: true})
					continue
				}
				emit(shellTok{r: c, i: i, quote: '"', esc: true})
				continue
			}
			if c == '`' && i+1 < len(runes) && runes[i+1] == '"' {
				read.syncLost = true
			}
			emit(shellTok{r: c, i: i, quote: '"'})
			if c == '"' {
				quote = 0
			}
			continue
		}

		switch {
		case c == '\\' && i+1 < len(runes):
			i++
			n := runes[i]
			if n == '\'' || n == '"' {
				read.syncLost = true
			}
			emit(shellTok{r: n, i: i, esc: true})
			if n != '\n' {
				// A line continuation keeps the word open; any other escaped
				// character is part of the word.
				wordStart = false
			}
		case c == '\'' || c == '"':
			// $'...' is an ANSI-C string: inside it a backslash escapes too.
			ansiC = c == '\'' && prev.r == '$' && !prev.esc && prev.quote == 0 && prev.i == i-1
			emit(shellTok{r: c, i: i})
			quote = c
			wordStart = false
		case c == '#' && wordStart && !(i+1 < len(runes) && runes[i+1] == '>'):
			// A comment runs to the end of the line. `#>` is left alone: in
			// PowerShell it closes a block comment, and code can follow it.
			//
			// `<#` opens a PowerShell block comment. When it closes on the
			// same line the text up to `#>` is skipped and what follows is
			// code again; otherwise the line is a comment, as a POSIX shell
			// reads it (`echo a<#b; echo c` prints a syntax error for `echo a
			// <` and never reaches `echo c`).
			start := i
			if prev.r == '<' && !prev.esc && prev.quote == 0 && prev.i == i-1 {
				end := i + 1
				for end < len(runes) && runes[end] != '\n' {
					end++
				}
				if k := indexRunes(runes[i+1:end], "#>"); k >= 0 {
					i += k + 2
					comment(start, i)
					wordStart = true
					continue
				}
			}
			for i+1 < len(runes) && runes[i+1] != '\n' {
				i++
			}
			comment(start, i)
		default:
			emit(shellTok{r: c, i: i})
			wordStart = isShellWordBreak(c)
		}
	}
	return read
}

func indexRunes(runes []rune, s string) int {
	for i := 0; i+len(s) <= len(runes); i++ {
		k := 0
		for k < len(s) && runes[i+k] == rune(s[k]) {
			k++
		}
		if k == len(s) {
			return i
		}
	}
	return -1
}

// stripShellComments removes comment text from a command and keeps everything
// else as it is, line breaks and backslashes included. It returns the command
// unchanged when the text reads differently in a POSIX shell and in
// PowerShell (see walkShell).
func stripShellComments(cmd string) string {
	if !strings.Contains(cmd, "#") {
		return cmd
	}
	read := walkShell(cmd, true, func(shellTok) {})
	if read.syncLost || len(read.comments) == 0 {
		return cmd
	}
	// One pass over the bytes. The spans are rune indexes in increasing order.
	var b strings.Builder
	last := 0 // bytes of cmd already written
	k := 0    // comment spans passed
	open := false
	n := 0 // rune index
	for i := range cmd {
		switch {
		case !open && k < len(read.comments) && n == read.comments[k][0]:
			b.WriteString(cmd[last:i])
			open = true
		case open && n == read.comments[k][1]:
			last = i
			open = false
			k++
		}
		n++
	}
	if open {
		// The last comment runs to the end of the command.
		last = len(cmd)
	}
	b.WriteString(cmd[last:])
	return b.String()
}
