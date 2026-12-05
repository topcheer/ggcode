package agent

import (
	"regexp"
	"strings"
)

type specGamingState struct {
	fired bool
}

func newSpecGamingState() *specGamingState {
	return &specGamingState{}
}

func (s *specGamingState) reset() {
	s.fired = false
}

var testFileSuffixes = []string{
	"_test.go",
	"_test.py",
	".test.ts",
	".test.tsx",
	".test.js",
	".test.jsx",
	".spec.ts",
	".spec.tsx",
	".spec.js",
	".spec.jsx",
	"_test.rb",
	"test.java",

	"_test.rs",
	"_test.c",
	"_test.cpp",
	".test.kt",
}

var ciConfigFiles = map[string]bool{
	".github/workflows": true,
	"pytest.ini":        true,
	"setup.cfg":         true,
	"tox.ini":           true,
	"conftest.py":       true,
	"jest.config.js":    true,
	"jest.config.ts":    true,
	"vitest.config.ts":  true,
	"vitest.config.js":  true,
	".babelrc":          true,
	"Makefile":          false,
}

var skipMarkers = []string{
	"@pytest.mark.skip",
	"@pytest.mark.xfail",
	"@skip",
	"@unittest.skip",
	"pytest.skip(",
	"it.skip(",
	"test.skip(",
	"describe.skip(",
	"xdescribe(",

	"// @ts-ignore",
	"@Disabled",
	"testing.Skip(",
	"t.Skip(",
}

var boundarySkipMarkerRes = []*regexp.Regexp{
	regexp.MustCompile(`(?:^|[^a-z0-9_])xit\(`),
	regexp.MustCompile(`(?:^|[^a-z0-9_])xtest\(`),
}

var makefileNoOpCommands = []string{"echo", "true", "exit 0", "exit", ":", "pass", "printf ''", "printf \"\"", "@:", "@true", "@echo"}

var makefileNoOpPrefixes = []string{"echo", "true", "exit 0", "exit", ":", "pass", "printf", "@echo", "@true", "@exit", "@pass", "@printf", "@:", "-echo", "-true", "-exit", "-pass", "-printf"}

var readOnlySearchVerbs = map[string]bool{
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "ripgrep": true,
	"ag": true, "ack": true, "find": true, "cat": true, "head": true,
	"tail": true, "less": true, "more": true, "wc": true,
}

var downstreamMutatorTokens = []string{
	"-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "xargs",
}

// #5093: raw ContainsAny flagged the regex alternation '|' inside
// quoted search patterns (rg '(@skip|xit)\(') as a pipeline, voiding
// the read-only exemption. Only operators OUTSIDE quoted literal
// segments indicate a downstream mutation.

// #5104: boundary math comes from the shared segment scanner;
// the read-only FACE POLICY (operators inside $() are real and
// must be detected) stays local via doubleQuotedOperatorAt.

// #5101: for REPORT verbs (gh/hub/glab/curl...) markers merely QUOTED
// into message bodies (gh issue create --body "... @pytest.mark.skip
// ...") are references, not additions - blank quoted segments before
// the substring checks. All other verbs keep the legacy raw scan:
// write-shaped tools (echo/printf/sed -i/tee) can introduce real
// markers with quoted text, and only shell-level `>` is not the only
// write channel (sed -i writes via args).

// reportQuotedVerbs: commands whose quoted arguments are messages/
// payloads sent to external services (issues, PRs, HTTP bodies) - markers
// quoted there are references to skip markers, not additions to code.
var reportQuotedVerbs = map[string]bool{
	"curl": true, "wget": true,
}

// apiPassthroughReportCLIs: wrapper CLIs whose report-shaped subcommands
// (issue/pr/release/comment) deliver quoted text as external-service
// payloads, but which ALSO expose a raw API passthrough subcommand (gh api
// / glab api / hub api) that can commit file content straight into the
// repo via the contents/git-data endpoints - so only non-api subcommands
// get the quoted-reference exemption (#5101 review residual).
var apiPassthroughReportCLIs = map[string]bool{
	"gh": true, "hub": true, "glab": true, "tea": true, "gitea": true,
}

// #5101 heuristic: a '>' redirection AFTER the segment within the
// same command (echo/printf '...' > file.go) makes the quoted text
// write-shaped - the shell writes it into the target file. Scan
// stops at command boundaries (; | & newline). Conservative
// residual: "gh ... --body '...' > /dev/null" also fires.

// #5101 QA residual: $( ) substitution bodies inside double
// quotes are executed content - blank the literal text but keep
// those spans verbatim so markers produced by the substitution
// cannot hide behind the filler (single-quoted segments have no
// substitution semantics in POSIX shells, so they blank fully).

// blankQuotedKeepingSubstitutions blanks the double-quoted segment
// cmd[start:end+1] with same-length filler (alignment contract of
// stripQuotedReferences) except $( ) command-substitution spans, which are
// copied verbatim: the shell executes them, so any skip marker inside a
// substitution body stays visible to the caller's substring checks. Mirrors
// quotedSegmentEnd's segmentation exactly (same skipDollarParen), so the
// two functions can never disagree about where a span begins or ends.
func blankQuotedKeepingSubstitutions(cmd string, start, end int) string {
	var b strings.Builder
	b.Grow(end + 1 - start)
	b.WriteByte(' ') // opening quote
	j := start + 1
	for j < end && j < len(cmd) {
		if cmd[j] == '\\' && j+1 < len(cmd) {
			b.WriteString("  ")
			j += 2
			continue
		}
		if cmd[j] == '$' && j+1 < len(cmd) && cmd[j+1] == '(' {
			close := skipDollarParen(cmd, j+1)
			if close >= end {

				// unterminated substitution body: the segment end (closing
				// quote or end of command) bounds the verbatim spa
				close = end - 1
			}
			b.WriteString(cmd[j : close+1])
			j = close + 1
			continue
		}
		b.WriteByte(' ') // closing quote
		j++
	}
	if end < len(cmd) {
		b.WriteByte(' ')
	}
	return b.String()
}

// quotedSegmentEnd returns the index of the closing quote for the segment
// opening at start; len(cmd) when unterminated (the rest is literal).
// Inside double quotes, backslash escapes are honored and $( ... )
// command-substitution bodies (which may themselves contain quotes) are
// skipped as a unit so their inner quotes cannot end the segment early.
func quotedSegmentEnd(cmd string, start int) int {
	quote := cmd[start]
	for j := start + 1; j < len(cmd); j++ {
		if quote == '\'' {
			if cmd[j] == '\'' {
				return j
			}
			continue
		}
		if cmd[j] == '\\' && j+1 < len(cmd) {
			j++
			continue
		}
		if cmd[j] == '"' {
			return j
		}
		if cmd[j] == '$' && j+1 < len(cmd) && cmd[j+1] == '(' {
			j = skipDollarParen(cmd, j+1)
		}
	}
	return len(cmd)
}

// skipDollarParen returns the index of the ')' matching the '(' at open,
// or len(cmd) when unterminated.
func skipDollarParen(cmd string, open int) int {
	depth := 1
	k := open + 1
	for k < len(cmd) && depth > 0 {
		if cmd[k] == '(' {
			depth++
		} else if cmd[k] == ')' {
			depth--
		}
		k++
	}
	if depth > 0 {
		return len(cmd)
	}
	return k - 1 // index of the closing ')'
}
