package agent

import (
	"regexp"
)

const (
	circularMaxWarnings = 2

	circularThreshold = 2

	circularMaxExcerpts = 4

	circularExcerptRadius = 60
)

type circularPattern struct {
	id      string
	pattern *regexp.Regexp
	desc    string
}

var qualityAdjRe = `(?:correct|right|proper|appropriate|necessary|essential|important|best|optimal)`

var qualityNounRe = `(?:way|approach|method|solution|strategy|technique)`

var failureVerbRe = `(?:fails?|doesn't work|is broken|is wrong|is incorrect|has an? error|is failing|errors? out)`

var solveVerbRe = `(?:fix|solve|resolve|address|handle|correct)`

var needVerbRe = `(?:need|require|must have)`

var circularPatterns = []circularPattern{

	{
		id:      "identity_because",
		pattern: regexp.MustCompile(`(?i)\b` + qualityAdjRe + `\s+(?:` + qualityNounRe + ` )?because\s+(?:it(?:'s| is)|this is|that's|its)\s+(?:the\s+)?(?:most\s+)?` + qualityAdjRe + `\b`),
		desc:    "identity justification (correct because it's correct)",
	},

	{
		id:      "restate_solution",
		pattern: regexp.MustCompile(`(?i)\b(?:to|in order to)\s+` + solveVerbRe + `\s+([^,.;\n]{3,60}?),\s*(?:we\s+)?(?:should|need to|must|will|can)\s+` + solveVerbRe + `\s+([^,.;\n]{3,60}?)(?:[.,;\n]|$)`),
		desc:    "problem restated as solution (fix X to fix X)",
	},

	{
		id:      "circular_failure",
		pattern: regexp.MustCompile(`(?i)\b` + failureVerbRe + `\s+(?:because|since|as)\s+(?:it\s+)?` + failureVerbRe + `\b`),
		desc:    "circular failure explanation (fails because it fails)",
	},

	{
		id:      "synonym_tautology",
		pattern: regexp.MustCompile(`(?i)\b(?:this|that|it)\s+is\s+(?:the\s+)?` + qualityAdjRe + `\s+` + qualityNounRe + `\s+(?:to\s+(?:do|handle|approach)\s+(?:this|that|it)\s+)?because\s+(?:it's|it is|that's|that is)\s+(?:the\s+)?` + qualityAdjRe + `\s+` + qualityNounRe + `\b`),
		desc:    "synonym-based tautological justification",
	},

	{
		id:      "needs_circular",
		pattern: regexp.MustCompile(`(?i)\b(?:we\s+)?need\s+([^,.;\n]{3,50}?)\s+because\s+(?:we\s+)?` + needVerbRe + `\s+([^,.;\n]{3,60}?)(?:[.,;\n]|$)`),
		desc:    "circular needs justification (need X because we need X)",
	},

	{
		id:      "vacuous_implication",
		pattern: regexp.MustCompile(`(?i)\bsince\s+([^,.;\n]{3,50}?)\s+is\s+(?:required|needed|necessary),?\s+([^,.;\n]{0,30}?)\s*(?:must be|should be|needs? to be|has to be)\s+(?:implemented|added|created|done)\b`),
		desc:    "vacuous implication (requirement restated as implementation)",
	},

	{
		id:      "purpose_equals_action",
		pattern: regexp.MustCompile(`(?i)\b(?:the\s+)?reason\s+(?:for|to)\s+([^,.;\n]{3,50}?)\s+is\s+to\s+([^,.;\n]{3,60}?)(?:[.,;\n]|$)`),
		desc:    "purpose equals action tautology (reason for X is to X)",
	},
}

type circularInstance struct {
	patternID string
	desc      string
	excerpt   string
	iteration int
}

type circularReasoningState struct {
	instances []circularInstance
	warnings  int
}

func newCircularReasoningState() *circularReasoningState {
	return &circularReasoningState{}
}

func (s *circularReasoningState) reset() {
	s.instances = nil
	s.warnings = 0
}

var identityCheckPatterns = map[string]bool{
	"restate_solution":      true,
	"needs_circular":        true,
	"vacuous_implication":   true,
	"purpose_equals_action": true,
}
