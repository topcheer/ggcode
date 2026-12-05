package agent

import "testing"

func TestConfidence_Reset(t *testing.T) {
	c := newConfidenceState()
	c.recordResult("edit_file", true, "a.go")
	c.recordResult("edit_file", true, "b.go")
	c.recordResult("edit_file", true, "c.go")
	c.recordResult("edit_file", true, "d.go")
	c.recordResult("edit_file", true, "e.go")

	c.reset()

	if c.totalCalls != 0 || c.successCount != 0 || c.failureCount != 0 {
		t.Error("reset should clear all counters")
	}
	if len(c.uniqueTools) != 0 || len(c.uniqueFiles) != 0 {
		t.Error("reset should clear maps")
	}
	if c.lastLogprob != nil {
		t.Error("reset should clear lastLogprob")
	}
}
