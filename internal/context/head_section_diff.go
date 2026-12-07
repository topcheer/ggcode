// head_section_diff.go: names the section where two system heads diverge.
//
// Attached to every "system head rewritten" log line (#5807 follow-up): a
// rewrite invalidates the cache of the whole history, and a token count
// alone left the drifting input to be found by diffing two ~20K heads by
// hand. The section name points straight at it.
package context

import (
	"strings"

	"github.com/topcheer/ggcode/internal/provider"
)

// firstChangedHeadSection reports the first "## " section whose text differs
// between two system heads. Sections are compared in order; a section present
// on one side only is reported as added/removed; text before the first header
// is "(preamble)".
func firstChangedHeadSection(oldMsg, newMsg provider.Message) string {
	oldSections := splitHeadSections(systemMessageText(oldMsg))
	newSections := splitHeadSections(systemMessageText(newMsg))

	n := len(oldSections)
	if len(newSections) < n {
		n = len(newSections)
	}
	for i := 0; i < n; i++ {
		if oldSections[i] != newSections[i] {
			oldHeader, newHeader := headSectionHeader(oldSections[i]), headSectionHeader(newSections[i])
			if oldHeader == newHeader {
				return oldHeader
			}
			return oldHeader + " -> " + newHeader
		}
	}
	switch {
	case len(oldSections) > n:
		return "removed " + headSectionHeader(oldSections[n])
	case len(newSections) > n:
		return "added " + headSectionHeader(newSections[n])
	}
	return "(none)"
}

// splitHeadSections cuts a head at every line that opens a "## " header,
// keeping the header line with the section it introduces.
func splitHeadSections(text string) []string {
	sections := make([]string, 0, 16)
	start := 0
	for i := 0; i < len(text); {
		j := strings.IndexByte(text[i:], '\n')
		if j < 0 {
			break
		}
		if strings.HasPrefix(text[i+j:], "\n## ") {
			// A section followed by a blank line would otherwise carry one
			// trailing newline more than the same section at the end of the
			// head, and compare unequal to itself.
			sections = append(sections, strings.TrimRight(text[start:i+j], "\n"))
			start = i + j + 1
		}
		i += j + 1
	}
	return append(sections, strings.TrimRight(text[start:], "\n"))
}

func headSectionHeader(section string) string {
	if strings.HasPrefix(section, "## ") {
		if nl := strings.IndexByte(section, '\n'); nl >= 0 {
			return section[:nl]
		}
		return section
	}
	return "(preamble)"
}
