package agent

import (
	"regexp"
)

const (
	capBoundaryPivotThreshold = 3

	capBoundaryMaxWarnings = 1
)

var approachPivotRe = regexp.MustCompile(`(?i)(?:` +
	`let\s+me\s+try\s+(?:a\s+)?(?:different|another|alternative|new)\s+(?:approach|strategy|way|method|solution|tactic)` +
	`|alternatively[,!.]` +
	`|another\s+(?:approach|strategy|way|method|option)\s+(?:would|could|to|is)` +
	`|let\s+me\s+(?:reconsider|rethink|revisit|take\s+a\s+step\s+back)` +
	`|i\s*'ll\s+(?:try\s+)?(?:a\s+|an\s+)?(?:different|another|alternative)\s+(?:approach|strategy|way|tactic)` +
	`|switching\s+(?:to|approach|strategy)` +
	`|pivoting\s+(?:to|from)` +
	`|instead\s+of\s+.{2,60}[,;.]\s+let(?:'s|\s+me)\s+` +
	`|different\s+(?:tack|strategy|approach)` +
	`)`)

type approachPivotHit struct {
	excerpt string
}

type capabilityBoundaryState struct {
	warnings   int
	pivots     []approachPivotHit
	failErrors int
}

func newCapabilityBoundaryState() *capabilityBoundaryState {
	return &capabilityBoundaryState{}
}

func (s *capabilityBoundaryState) reset() {
	s.warnings = 0
	s.pivots = nil
	s.failErrors = 0
}

func (s *capabilityBoundaryState) recordToolResult(isError bool) {
	if isError {
		s.failErrors++
	} else {
		s.failErrors = 0
	}
}
