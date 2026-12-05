//go:build goolm

package agent

import (
	"strings"
	"testing"
)

func TestIssue4516_SubagentInjectionDoesNotFlagBudget(t *testing.T) {
	b, err := readAgentAndProcessingSources()
	if err != nil {
		t.Skip("source not readable in this environment")
	}
	s := string(b)
	idx := strings.Index(s, "injectSubagentCompletions()")
	if idx < 0 {
		t.Fatal("injectSubagentCompletions site not found")
	}
	end := idx + 800
	if end > len(s) {
		end = len(s)
	}
	window := s[idx:end]
	if strings.Contains(window, "guidanceAtBudget = true") {
		t.Fatal("#4516 regression: subagent injection sets guidanceAtBudget again")
	}

	sets := strings.Count(s, "guidanceAtBudget = true")
	if sets < 2 {
		t.Fatalf("guidance/interruption paths lost their flag sets (found %d)", sets)
	}
}
