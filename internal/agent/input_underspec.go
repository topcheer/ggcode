package agent

import (
	"regexp"
)

const (
	inputUnderspecMinWords = 15

	inputUnderspecMaxWords = 5
)

type inputUnderspecState struct {
	warned bool
}

func newInputUnderspecState() *inputUnderspecState {
	return &inputUnderspecState{}
}

func (s *inputUnderspecState) reset() {
	s.warned = false
}

var inputIdentifierPatterns = []*regexp.Regexp{
	regexp.MustCompile(`[\w\-]+\.(go|js|ts|tsx|jsx|py|rs|java|rb|c|cpp|h|css|html|sql|yaml|yml|json|toml|md|sh)`),
	regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`),
	regexp.MustCompile(`\b[0-9a-f]{7,40}\b`),
	regexp.MustCompile("```"),
	regexp.MustCompile(`"[^"]{3,}"`),
	regexp.MustCompile(`'[^']{3,}'`),
	regexp.MustCompile(`\b(func|def|class|interface|struct|type|method|fn)\s+\w+`),
	regexp.MustCompile(`\b[A-Z]\w+\.[a-z]\w+\(`),
	regexp.MustCompile(`--?[a-z][-a-zA-Z]*`),
	regexp.MustCompile(`/[a-z][-a-zA-Z0-9/]*`),
	regexp.MustCompile(`:\d{2,5}\b`),
	regexp.MustCompile(`\b(line|L)\d+\b`),
}

var inputVagueWords = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(faster|slower|better|cleaner|nicer|smoother|more|less)\b`),
	regexp.MustCompile(`(?i)\b(improve|optimize|enhance|refactor|streamline)\b`),
}

var inputActionVerbs = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(fix|add|update|change|remove|delete|create|implement|write|build|test|deploy|debug)\b`),
}

var inputDeicticPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(this|that|the|it)\s+(bug|issue|problem|error|thing|file|function|feature|test)\b`),
	regexp.MustCompile(`(?i)\b(here|there)\b`),
}
