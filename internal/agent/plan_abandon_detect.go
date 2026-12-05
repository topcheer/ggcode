package agent

import (
	"regexp"
)

const (
	planAbandonMinSteps = 3

	planAbandonMaxWarnings = 2

	planAbandonMaxStepsShown = 4
)

var planStepRe = regexp.MustCompile(`(?im)^\s*\d+[.)]\s+(.+)`)

var planFutureVerbRe = regexp.MustCompile(`(?i)(?:i(?:'ll|\s+will|\s+won't)(?:\s+need\s+to)?\s+|i\s+need\s+to\s+|i'm\s+going\s+to\s+|i\s+am\s+going\s+to\s+|next,?\s*i(?:'ll|\s+will)?\s+|then\s+i(?:'ll|\s+will)?\s+|finally,?\s*i(?:'ll|\s+will)?\s+|i\s+plan\s+to\s+|let\s+me\s+(?:also\s+)?(?:read|fix|update|check|run|create|add|remove|modify|verify|test|write|implement|refactor))`)

var planCompletionRe = regexp.MustCompile(`(?i)(?:^|[\n.])\s*(?:the\s+)?(?:task|work|fix|change|update|implementation|feature|bug)\s+(?:(?:is|has\s+been)\s+)?(?:now\s+)?(?:done|complete|finished|ready|applied|implemented|resolved)|^done[.!]|all\s+done|finished\s+(?:the\s+)?(?:task|work|fix|implementation)|that\s+(?:should\s+\w*\s*it|wraps?\s+up|completes?)|this\s+completes`)

var planStepEditVerbRe = regexp.MustCompile(`(?i)\b(?:fix(?:es|ed)?|updat(?:e|es|ed)|cre(?:ate|ates|ated)|add(?:s|ed)?|remov(?:e|es|ed)|modif(?:y|ies|ied)|writ(?:e|es|ing)|implement(?:s|ed)?|refactor(?:s|ed)?|renam(?:e|es|ed)|delet(?:e|es|ed)|patch(?:es|ed)?)\b`)

var planStepRunVerbRe = regexp.MustCompile(`(?i)\b(?:run(?:s|ning)?|ra\b|ran\b|test(?:s|ed|ing)?|verif(?:y|ies|ied)|build(?:s|ing)?|built\b|buil[dt]|check(?:s|ed|ing)?|execut(?:e|es|ed))\b`)

// #5775: byte-slice truncation produced invalid UTF-8 on CJK-mixed steps;
// use the shared rune-safe helper with the ellipsis within the budget.

type planAbandonState struct {
	declaredSteps []string
	planIter      int
	warnings      int
	curIter       int
}

func newPlanAbandonState() *planAbandonState {
	return &planAbandonState{planIter: -1}
}

func (s *planAbandonState) reset() {
	s.declaredSteps = nil
	s.planIter = -1
	s.warnings = 0
	s.curIter = 0
}
