package agent

import (
	"regexp"
)

const (
	prematureAbstrWarnThreshold = 2

	prematureAbstrMaxWarnings = 2

	prematureAbstrMaxExcerpts = 3
)

type prematureAbstrPattern struct {
	category string
	pattern  *regexp.Regexp
}

var prematureAbstrPatterns = []prematureAbstrPattern{

	{
		"pattern_inflation",
		regexp.MustCompile(`(?i)(?:i\s+(?:have\s+)?(?:created?|implemented?|built|added|introduced)\s+(?:a\s+)?(?:factory|abstract\s+factory|builder|strategy|command|visitor|chain\s+of\s+responsibility)\s+(?:pattern|class|interface))`),
	},
	{
		"pattern_inflation",
		regexp.MustCompile(`(?i)(?:let\s+me\s+(?:create|implement)\s+(?:a\s+)?(?:factory|builder|strategy|provider|registry)\s+(?:pattern|class|to))`),
	},
	{
		"pattern_inflation",
		regexp.MustCompile(`(?i)(?:using\s+(?:the\s+)?(?:factory|builder|strategy|visitor|command)\s+pattern\s+(?:to|for|so\s+that))`),
	},

	{
		"abstraction_layers",
		regexp.MustCompile(`(?i)(?:i(?:'ve|\s+have)?\s+(?:defined|created|introduced)\s+(?:an?\s+)?(?:interface|abstract\s+(?:class|type)|base\s+(?:class|type))\s+(?:so\s+(?:that|we)|to\s+(?:allow|enable|support|facilitate)))`),
	},
	{
		"abstraction_layers",
		regexp.MustCompile(`(?i)(?:for\s+(?:future\s+)?(?:extensibility|flexibility|maintainability),?\s+i\s+(?:have\s+)?(?:created|defined|added|abstracted))`),
	},
	{
		"abstraction_layers",
		regexp.MustCompile(`(?i)(?:to\s+(?:allow|support|enable)\s+(?:swapping|swappable|interchangeable|multiple)\s+(?:implementations?|backends?|providers?|strategies?))`),
	},
	{
		"abstraction_layers",
		regexp.MustCompile(`(?i)(?:i(?:'ve|\s+have)?\s+(?:created|built)\s+(?:a\s+)?generic\s+(?:handler|processor|manager|resolver|wrapper|framework))`),
	},

	{
		"config_systems",
		regexp.MustCompile(`(?i)(?:i\s+(?:have\s+)?(?:created|added|built)\s+(?:a\s+)?(?:config(?:urable|uration)?|pluggable|extensible)\s+(?:system|framework|mechanism|layer))`),
	},
	{
		"config_systems",
		regexp.MustCompile(`(?i)(?:made\s+(?:this|it)\s+(?:fully\s+)?configurable\s+(?:so|to|for))`),
	},
	{
		"config_systems",
		regexp.MustCompile(`(?i)(?:i\s+(?:also\s+)?(?:added|created)\s+(?:a\s+)?(?:plugin|hook|extension)\s+(?:system|point|mechanism)\s+(?:so|to|for))`),
	},
}

type prematureAbstrHit struct {
	category string
	excerpt  string
}

type prematureAbstrState struct {
	warnings int
}

func newPrematureAbstrState() *prematureAbstrState {
	return &prematureAbstrState{}
}

func (s *prematureAbstrState) reset() {
	s.warnings = 0
}

// #5776: byte-offset windows can land mid-rune in CJK runs,
// producing invalid UTF-8. Expand to rune boundaries first.

// #5776 residual: the second cut excerpt[:80]+"..." was still a
// byte slice (a rune-safe 80-CJK-rune excerpt is ~240 bytes, so
// excerpt[:80] cut mid-rune again). Keep the whole chain rune-safe.
