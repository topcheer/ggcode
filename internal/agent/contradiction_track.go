package agent

import (
	"regexp"
)

const (
	contradictionMaxWarnings = 2

	contradictionThreshold = 2

	contradictionMaxClaims = 30

	contradictionMaxExcerpts = 4
)

type contradictionClaim struct {
	entity       string
	excerpt      string
	iteration    int
	acknowledged bool
	superseded   bool
	revision     bool
}

type contradictionInstance struct {
	priorClaim contradictionClaim
	newClaim   contradictionClaim
}

type contradictionState struct {
	claims         []contradictionClaim
	contradictions []contradictionInstance
	warnings       int
}

func newContradictionState() *contradictionState {
	return &contradictionState{}
}

func (s *contradictionState) reset() {
	s.claims = nil
	s.contradictions = nil
	s.warnings = 0
}

var contradictionClaimPatterns = []*regexp.Regexp{

	regexp.MustCompile(`(?i)\b(?:the\s+)?(?:bug|issue|problem|error|failure|crash)\s+is\s+(?:in|located in|found in|coming from|from)\s+([A-Za-z_][\w./-]{2,60})`),

	regexp.MustCompile(`(?i)\b(?:the\s+)?root cause\s+is\s+(?:(?:the|a|an)\s+)?([A-Za-z_][\w. /-]{2,60})`),

	regexp.MustCompile(`(?i)\b(?:the\s+)?source of (?:the\s+)?(?:problem|error|bug)\s+is\s+(?:(?:in|the|a|an)\s+)?([A-Za-z_][\w. /-]{2,60})`),

	regexp.MustCompile(`(?i)\b([A-Za-z]\w*(?:\s+\w+){0,4})\s+is\s+causing\s+(?:the\s+|a\s+|an\s+)?\w+`),

	regexp.MustCompile(`(?i)\b([A-Za-z]\w*(?:\s+\w+){0,4})\s+is\s+(?:the\s+)?(?:root cause|source of (?:the\s+)?(?:problem|error|bug))`),

	regexp.MustCompile(`(?i)\b(?:the\s+)?real (?:issue|problem|cause)\s+is\s+(?:in\s+)?([A-Za-z_][\w./-]{2,60})`),
}

var contradictionStopWords = map[string]bool{
	"that": true, "this": true, "the": true, "a": true, "an": true,
	"not": true, "yes": true, "no": true, "it": true, "our": true,
	"some": true, "most": true, "more": true, "very": true,
}
