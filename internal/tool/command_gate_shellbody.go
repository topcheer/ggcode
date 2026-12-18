package tool

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Quoted text is normally inert (echo "rm -rf x" prints, it does not delete),
// so the quotedInert rules blank quote bodies before matching. But some
// contexts hand that quoted text to a shell as a program: `bash -c "…"`,
// `eval "…"`, a heredoc piped into `sh`, `echo "…" | sh`. Those bodies used to
// bypass the gate entirely (`bash -c "rm -rf ~"` was Allow while the bare form
// is Block). executableScriptBodies extracts exactly those bodies so Check can
// gate them recursively; every other quote stays inert.

// maxQuotedBodyDepth bounds the recursive gating so pathological nesting
// (`eval "eval \"eval …"`) terminates.
const maxQuotedBodyDepth = 4

// shellCommandWords are interpreters whose `-c`, heredoc/`<<<` stdin or piped
// stdin is executed as a shell script.
var shellCommandWords = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
	"ksh93": true, "mksh": true, "ash": true, "fish": true, "csh": true, "tcsh": true,
}

// commandWrappers are leading words that do not change which word is the
// command (`sudo bash -c …`, `env FOO=1 sh -c …`, `nohup sh <<EOF`).
var commandWrappers = map[string]bool{
	"sudo": true, "doas": true, "env": true, "command": true, "nohup": true,
	"time": true, "exec": true, "builtin": true, "xargs": true, "nice": true,
}

// echoCommandWords write their literal arguments to stdout verbatim, so when
// they feed a shell those literal arguments are the script the shell runs.
var echoCommandWords = map[string]bool{"echo": true, "printf": true}

var (
	shellCFlagRe     = regexp.MustCompile(`^-[a-zA-Z]*c[a-zA-Z]*$`)
	shellEnvAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// shellToken is one lexical unit of a command line: an operator (op != "") or
// a word with quotes/escapes removed from value.
type shellToken struct {
	op     string // "", "|", "||", "&&", "&", ";", "<<<"
	value  string
	quoted bool // word began with a quote: a literal, not a variable reference
}

func isShellWord(w string) bool {
	w = strings.ToLower(filepath.Base(w))
	w = strings.TrimSuffix(w, ".exe")
	return shellCommandWords[w]
}

// shellTokenize splits a single command line into words and operators,
// honouring single/double quotes and backslash escapes. Process substitution,
// `$(…)` and backticks are kept verbatim inside the enclosing word.
func shellTokenize(line string) []shellToken {
	var toks []shellToken
	var val strings.Builder
	quoted, started := false, false
	flush := func() {
		if started {
			toks = append(toks, shellToken{value: val.String(), quoted: quoted})
		}
		val.Reset()
		quoted, started = false, false
	}
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			flush()
			i++
		case c == '\\' && i+1 < len(line):
			started = true
			val.WriteByte(line[i+1])
			i += 2
		case c == '\'' || c == '"':
			if !started {
				quoted = true
			}
			started = true
			q := c
			i++
			for i < len(line) && line[i] != q {
				if q == '"' && line[i] == '\\' && i+1 < len(line) && strings.IndexByte("$`\"\n\\", line[i+1]) >= 0 {
					i++
				}
				val.WriteByte(line[i])
				i++
			}
			i++ // closing quote
		case strings.HasPrefix(line[i:], "<<<"):
			flush()
			toks = append(toks, shellToken{op: "<<<"})
			i += 3
		case c == '|' && i+1 < len(line) && line[i+1] == '|':
			flush()
			toks = append(toks, shellToken{op: "||"})
			i += 2
		case c == '&' && i+1 < len(line) && line[i+1] == '&':
			flush()
			toks = append(toks, shellToken{op: "&&"})
			i += 2
		case c == '|' || c == '&' || c == ';':
			flush()
			toks = append(toks, shellToken{op: string(c)})
			i++
		default:
			started = true
			val.WriteByte(c)
			i++
		}
	}
	flush()
	return toks
}

// shellSegment is a simple command plus the operator that ended it.
type shellSegment struct {
	words        []shellToken
	trailingOp   string
	hasHeredocOp bool
}

func splitShellSegments(toks []shellToken) []shellSegment {
	var segs []shellSegment
	var cur []shellToken
	for _, t := range toks {
		if t.op == "" {
			cur = append(cur, t)
			continue
		}
		segs = append(segs, shellSegment{words: cur, trailingOp: t.op, hasHeredocOp: wordsHaveHeredocOpener(cur)})
		cur = nil
	}
	if len(cur) > 0 {
		segs = append(segs, shellSegment{words: cur, hasHeredocOp: wordsHaveHeredocOpener(cur)})
	}
	return segs
}

func wordsHaveHeredocOpener(words []shellToken) bool {
	for _, w := range words {
		if strings.Contains(w.value, "<<") && !strings.Contains(w.value, "<<<") {
			return true
		}
	}
	return false
}

// skipShellWrappers drops leading wrappers and VAR=value assignments.
func skipShellWrappers(words []shellToken) []shellToken {
	for len(words) > 0 {
		w := words[0]
		if !w.quoted && (commandWrappers[strings.ToLower(w.value)] || shellEnvAssignRe.MatchString(w.value)) {
			words = words[1:]
			continue
		}
		break
	}
	return words
}

func joinShellWords(words []shellToken, onlyQuoted bool) string {
	var parts []string
	for _, w := range words {
		if onlyQuoted && !w.quoted {
			continue
		}
		parts = append(parts, w.value)
	}
	return strings.Join(parts, " ")
}

// heredocFeedsShell reports whether the pipeline carrying the heredoc opener
// in header ends in a shell (`cat <<EOF | sh`) or whether the shell itself
// reads the heredoc (`sh <<EOF`).
func heredocFeedsShell(header string) bool {
	segs := splitShellSegments(shellTokenize(header))
	for k := range segs {
		if !segs[k].hasHeredocOp {
			continue
		}
		end := k
		for end+1 < len(segs) && segs[end].trailingOp == "|" {
			end++
		}
		own := skipShellWrappers(segs[k].words)
		last := skipShellWrappers(segs[end].words)
		if len(own) > 0 && isShellWord(own[0].value) {
			return true
		}
		if end > k && len(last) > 0 && isShellWord(last[0].value) {
			return true
		}
	}
	return false
}

type heredocRegion struct {
	header string
	body   string
}

// heredocRegions returns every heredoc's opener line and body (terminator
// excluded). Mirrors blankQuotedAndHeredocs' terminator handling.
func heredocRegions(cmd string) []heredocRegion {
	lines := strings.Split(cmd, "\n")
	var regions []heredocRegion
	term := ""
	for _, line := range lines {
		if term != "" {
			if strings.TrimSpace(line) == term {
				term = ""
			} else {
				regions[len(regions)-1].body += line + "\n"
			}
			continue
		}
		if m := heredocOpenerRe.FindStringSubmatch(strings.ReplaceAll(line, "<<<", "   ")); m != nil && len(m) > 1 {
			regions = append(regions, heredocRegion{header: line})
			term = m[1]
		}
	}
	return regions
}

// scriptBodiesFromLine finds program text executed as a shell script on a
// single (non-heredoc-body) command line.
func scriptBodiesFromLine(line string) []string {
	toks := shellTokenize(line)
	if len(toks) == 0 {
		return nil
	}
	var bodies []string

	// `<shell> … -c <body>` anywhere on the line: covers `xargs sh -c`,
	// `sudo bash -c`, `kubectl exec … -- sh -c`, `docker run … sh -c`.
	for i, t := range toks {
		if t.op != "" || !isShellWord(t.value) {
			continue
		}
		for j := i + 1; j < len(toks) && j <= i+8; j++ {
			if toks[j].op != "" {
				break
			}
			if shellCFlagRe.MatchString(toks[j].value) {
				if j+1 < len(toks) && toks[j+1].op == "" {
					bodies = append(bodies, toks[j+1].value)
				}
				break
			}
		}
	}

	segs := splitShellSegments(toks)
	for k := 0; k < len(segs); k++ {
		words := skipShellWrappers(segs[k].words)
		if len(words) == 0 {
			continue
		}

		// `eval "…"`: every remaining word of the segment is the program.
		if strings.EqualFold(words[0].value, "eval") {
			if b := joinShellWords(words[1:], false); b != "" {
				bodies = append(bodies, b)
			}
			continue
		}

		// `sh <<< "…"`: the here-string is the program.
		if segs[k].trailingOp == "<<<" && isShellWord(words[0].value) && k+1 < len(segs) {
			if b := joinShellWords(segs[k+1].words, false); b != "" {
				bodies = append(bodies, b)
			}
			continue
		}

		// `… | sh`: a pipeline whose last stage is a shell executes whatever
		// the earlier stages print. echo/printf literals are that output
		// (heredoc bodies are handled by heredocFeedsShell).
		end := k
		for end+1 < len(segs) && segs[end].trailingOp == "|" {
			end++
		}
		if end == k {
			continue
		}
		last := skipShellWrappers(segs[end].words)
		if len(last) > 0 && isShellWord(last[0].value) {
			for p := k; p < end; p++ {
				pw := skipShellWrappers(segs[p].words)
				if len(pw) > 0 && echoCommandWords[strings.ToLower(pw[0].value)] {
					if b := joinShellWords(pw[1:], true); b != "" {
						bodies = append(bodies, b)
					}
				}
			}
		}
		k = end
	}
	return bodies
}

// executableScriptBodies lists every quoted/heredoc body of cmd that a shell
// will execute as a program.
func executableScriptBodies(cmd string) []string {
	var bodies []string

	// Lines inside a heredoc are data until proven otherwise: a heredoc written
	// to a file (`cat <<EOF > x.sh`) must not be gated as if it were run.
	term := ""
	for _, line := range strings.Split(cmd, "\n") {
		if term != "" {
			if strings.TrimSpace(line) == term {
				term = ""
			}
			continue
		}
		bodies = append(bodies, scriptBodiesFromLine(line)...)
		if m := heredocOpenerRe.FindStringSubmatch(strings.ReplaceAll(line, "<<<", "   ")); m != nil && len(m) > 1 {
			term = m[1]
		}
	}

	for _, hr := range heredocRegions(cmd) {
		if heredocFeedsShell(hr.header) {
			if b := strings.TrimSpace(hr.body); b != "" {
				bodies = append(bodies, b)
			}
		}
	}
	return bodies
}
