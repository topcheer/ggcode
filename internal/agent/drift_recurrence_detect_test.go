package agent

import (
	"testing"
)

func TestDriftRecurrence_PreWarnDirsTracked(t *testing.T) {
	d := newDriftRecurrenceState()
	d.recordIteration(1)
	d.recordEdit("/alpha/src/main.go")
	d.recordEdit("/beta/test/util.go")

	if len(d.preWarnDirs) != 2 {
		t.Fatalf("expected 2 pre-warn dirs, got %d", len(d.preWarnDirs))
	}
}

func TestDriftRecurrence_EmptyFilePathIgnored(t *testing.T) {
	d := newDriftRecurrenceState()
	d.recordIteration(1)
	d.recordEdit("")
	d.recordEdit("")

	if len(d.preWarnDirs) != 0 {
		t.Fatalf("expected 0 dirs for empty paths, got %d", len(d.preWarnDirs))
	}
}
