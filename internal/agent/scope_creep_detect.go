package agent

import (
	"regexp"
)

const (
	scopeCreepWarnThreshold = 2

	scopeCreepMaxWarnings = 2

	scopeCreepMaxExcerpts = 3
)

type scopeCreepPattern struct {
	category string
	pattern  *regexp.Regexp
}

var scopeCreepPatterns = []scopeCreepPattern{

	{"action", regexp.MustCompile(`(?i)(?:while\s+i(?:'m|\s+am)\s+at\s+it|since\s+i(?:'m|\s+am)\s+(?:already\s+)?here|while\s+i(?:'m|\s+am)\s+in\s+(?:this|the)\s+(?:file|area|section))`)},

	{"action", regexp.MustCompile(`(?i)(?:i(?:'ll|\s+will)\s+also\s+(?:fix|update|clean|refactor|modify|change|add|remove|implement|handle)|let\s+me\s+also\s+(?:fix|update|clean|refactor|modify|change|add|remove)|i\s+should\s+also\s+(?:fix|update|clean|refactor|modify|change|add|remove)|i\s+also\s+(?:went|fixed|updated|cleaned|refactored))`)},
	{"action", regexp.MustCompile(`(?i)(?:i(?:'ve|\s+have)\s+(?:also\s+)?(?:gone\s+ahead|taken\s+the\s+liberty|decided)\s+(?:and\s+)?(?:to\s+)?(?:fix|update|clean|refactor|modify|change|add|remove))`)},
	{"action", regexp.MustCompile(`(?i)(?:i\s+(?:also\s+)?(?:cleaned\s+up|tidied\s+up|fixed\s+up)\s+(?:the\s+)?(?:imports?|formatting|whitespace|naming|comments?))`)},

	{"justification", regexp.MustCompile(`(?i)(?:to\s+(?:fully|properly|better|completely|thoroughly)\s+(?:fix|handle|address|solve)\s+(?:this|that),?\s+i\s+(?:also\s+)?(?:need\s+to|had\s+to|must)\s+(?:fix|update|change|modify|refactor))`)},

	{"justification", regexp.MustCompile(`(?i)(?:it\s+(?:would\s+)?(?:also\s+)?be\s+(?:good|helpful|useful|better|wise)\s+to\s+(?:also\s+)?(?:fix|update|clean|refactor))`)},
	{"justification", regexp.MustCompile(`(?i)(?:i\s+(?:noticed|found|spotted|saw)\s+(?:some|a\s+few|several)\s+(?:other|additional)\s+(?:issues?|problems?|things)\s+(?:that\s+)?(?:i\s+)?(?:also\s+)?(?:fixed|should|could))`)},
	{"justification", regexp.MustCompile(`(?i)(?:expanding\s+(?:my|the)\s+(?:scope|changes?|search)\s+to\s+(?:include|cover|also))`)},
	{"justification", regexp.MustCompile(`(?i)(?:i\s+went\s+(?:ahead\s+)?beyond\s+(?:the\s+)?(?:original|assigned|initial)\s+(?:scope|task|request))`)},
}

type scopeCreepHit struct {
	category string
	excerpt  string
}

type scopeCreepState struct {
	warnings int
}

func newScopeCreepState() *scopeCreepState {
	return &scopeCreepState{}
}

func (s *scopeCreepState) reset() {
	s.warnings = 0
}

// #5793: byte-offset windows can land mid-rune in CJK runs,
// producing invalid UTF-8 injected into the provider stream, and
// the corrupted byte strings poison the dedup key below (same
// family as #5775/#5776). Expand to rune boundaries first.

// #5793 second cut: len>80 + excerpt[:80] was also a byte slice;
// keep the whole chain rune-safe like premature_abstract #5776.
