package agent

import (
	"strings"
	"unicode"
)

const (
	rrWindow        = 3
	rrMinWords      = 30
	rrSimilarityTh  = 0.55
	rrMaxWarnings   = 2
	rrMinTotalWords = 80
)

type rrTurn struct {
	words    map[string]bool
	wordList []string
	rawLen   int
}

type reasoningRedundancyState struct {
	turns     []rrTurn
	warnCount int
	totalFire int
}

func newReasoningRedundancyState() *reasoningRedundancyState {
	return &reasoningRedundancyState{
		turns: make([]rrTurn, 0, rrWindow+1),
	}
}

func (s *reasoningRedundancyState) reset() {
	s.turns = s.turns[:0]
	s.warnCount = 0
	s.totalFire = 0
}

func (s *reasoningRedundancyState) recordReasoning(text string, toolCalled bool) {
	if toolCalled {

		s.turns = s.turns[:0]
		return
	}

	words := tokenizeForRR(text)
	if len(words) < rrMinWords {

		s.turns = s.turns[:0]
		return
	}

	wordSet := make(map[string]bool, len(words))
	for _, w := range words {
		wordSet[w] = true
	}

	s.turns = append(s.turns, rrTurn{
		words:    wordSet,
		wordList: words,
		rawLen:   len(text),
	})

	if len(s.turns) > rrWindow+1 {
		s.turns = s.turns[1:]
	}
}

func tokenizeForRR(text string) []string {

	est := len(text) / 6
	if est < 16 {
		est = 16
	}
	tokens := make([]string, 0, est)

	var sb strings.Builder
	sb.Grow(32)

	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(unicode.ToLower(r))
		} else if sb.Len() > 0 {
			tokens = append(tokens, sb.String())
			sb.Reset()
		}
	}
	if sb.Len() > 0 {
		tokens = append(tokens, sb.String())
	}
	return tokens
}
