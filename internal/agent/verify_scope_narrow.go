package agent

import (
	"regexp"
)

type scopeNarrowState struct {
	history               []scopeEntry
	fired                 bool
	lastCoverageWarnedCmd string
}

type scopeEntry struct {
	toolName   string
	rawCommand string
	scope      string
	category   string
	passed     bool
}

func newScopeNarrowState() *scopeNarrowState {
	return &scopeNarrowState{}
}

func (s *scopeNarrowState) reset() {
	s.history = s.history[:0]
	s.fired = false
}

var (
	goTestScopeRe = regexp.MustCompile(`go\s+test\s+(?:-tags\s+\S+\s+)?(.*)`)
	goTestRunRe   = regexp.MustCompile(`-run(?:\s+|=)\s*(\S+)`)
	goTestPkgRe   = regexp.MustCompile(`(?:^|\s)(\./\S*|internal/\S*|cmd/\S*|\.\.\.|[a-zA-Z0-9][a-zA-Z0-9.-]*\.[a-zA-Z]{2,}(?:/\S*)?)`)

	pytestScopeRe = regexp.MustCompile(`pytest\s+(.*)`)
	pytestKRe     = regexp.MustCompile(`-k(?:\s+|=)\s*(\S+)`)

	npmTestGrepRe = regexp.MustCompile(`--grep(?:\s+|=)\s*(\S+)`)
)
