package agent

import (
	"regexp"
)

const (
	toolTargetMaxWarnings = 2

	toolTargetMinConfidence = 2
)

var toolTargetIntentRe = regexp.MustCompile(
	`(?i)(?:i(?:'ll|\s+will|\s+need\s+to)?\s+(?:read|edit|check|look\s+at|open|modify|update|examine|inspect|review|search|find|grep|scan)\s+(?:for\s+)?|let\s+me\s+(?:read|edit|check|look\s+at|open|modify|update|examine|inspect|review|search\s+for|find|grep|scan)\s+(?:for\s+)?)([^\s.,;:!?\n]+(?:/[^\s.,;:!?\n]+)*\.?[^\s.,;:!?\n]*)`,
)

var toolTargetSearchIntentRe = regexp.MustCompile(
	"(?i)(?:i(?:'ll|\\s+will|\\s+need\\s+to)?\\s+(?:search|grep|look\\s+for|find)\\s+for\\s+|let\\s+me\\s+(?:search|grep|look\\s+for|find)\\s+for\\s+)(?:[\"'`])([^\"'`]+)(?:[\"'`])",
)

type statedTarget struct {
	intentType string
	value      string
}

type toolTarget struct {
	toolName string
	targets  []string
}

type toolTargetState struct {
	warnings int
	curIter  int
}

func newToolTargetState() *toolTargetState {
	return &toolTargetState{}
}
