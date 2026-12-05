package agent

import (
	"regexp"
)

const (
	truncClaimMaxWarnings  = 2
	truncClaimMaxEvents    = 8
	truncClaimExcerptLimit = 120
)

type truncationEvent struct {
	toolName  string
	iteration int
}

type truncClaimState struct {
	events       []truncationEvent
	warnings     int
	lastWarnIter int
}

func newTruncClaimState() *truncClaimState {
	return &truncClaimState{lastWarnIter: -1}
}

func (s *truncClaimState) reset() {
	s.events = nil
	s.warnings = 0
	s.lastWarnIter = -1
}

func (s *truncClaimState) recordTruncation(toolName string, iteration int) {
	if len(s.events) >= truncClaimMaxEvents {
		s.events = s.events[1:]
	}
	s.events = append(s.events, truncationEvent{
		toolName:  toolName,
		iteration: iteration,
	})
}

var completenessClaimPatterns = []*regexp.Regexp{

	regexp.MustCompile(`(?i)\b(?:only|exactly|just|precisely)\s+\d+\s+(?:file|match|result|occurrence|reference|instance)(?:es|s)?\b`),
	regexp.MustCompile(`(?i)\b\d+\s+(?:file|match|result|occurrence|reference|instance)(?:es|s)?\s+(?:in total|total|altogether|found)\b`),
	regexp.MustCompile(`(?i)\btotal\s+of\s+\d+\s+(?:file|match|result|occurrence|reference|instance)(?:es|s)?\b`),

	regexp.MustCompile(`(?i)\b(?:these|the|those)\s+(?:are\s+)?(?:all|the only|every)\s+(?:the\s+)?(?:file|match|result|occurrence|reference|instance|location)(?:es|s)?\b`),
	regexp.MustCompile(`(?i)\b(?:that'?s|this is|it is|those are|these are)\s+(?:all|everything)(?:\s+we)?\s+(?:found|see|have)?\b`),
	regexp.MustCompile(`(?i)\b(?:all|every|each)\s+(?:occurrence|instance|reference|match|location)(?:es|s)?\s+(?:of|to)\b`),

	regexp.MustCompile(`(?i)\bno\s+(?:other|more|further|additional)\s+(?:file|match|result|occurrence|reference|instance|location)(?:es|s)?\b`),
	regexp.MustCompile(`(?i)\b(?:nothing|no)\s+else\s+(?:match|found|exist|appear)(?:es|s)?\b`),
	regexp.MustCompile(`(?i)\bthere\s+(?:are|is)\s+no\s+(?:other|more|further)\s+(?:file|match|result|reference|occurrence|instance|location)(?:es|s)?\b`),
	regexp.MustCompile(`(?i)\b(?:couldn'?t|can'?t|did not|didn'?t)\s+find\s+(?:any\s+)?(?:other|more|further)\s+(?:file|match|result|reference|occurrence|instance)(?:es|s)?\b`),

	regexp.MustCompile(`(?i)\bfound\s+(?:all|every)\s+(?:the\s+)?(?:match|result|occurrence|reference|instance|location)(?:es|s)?\b`),
	regexp.MustCompile(`(?i)\b(?:search|grep|scan)\s+(?:found|returned|revealed)\s+(?:all|every)\b`),

	regexp.MustCompile(`(?i)\b(?:here'?s|here is)\s+(?:the\s+)?(?:complete|full|comprehensive|exhaustive)\s+(?:list|set|overview|summary)s?\b`),
}
