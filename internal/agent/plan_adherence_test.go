package agent

import (
	"strings"
	"testing"
)

func TestComputePlanAdherence_NoItems(t *testing.T) {
	if got := computePlanAdherence(nil, &RunStats{}); got != 1 {
		t.Errorf("no items: got %.2f, want 1 (vacuous)", got)
	}
}

func TestAdherenceTrend_NilReceiverSafe(t *testing.T) {
	var tr *planAdherenceTrend
	tr.noteToolCall(nil, nil)
	if tr.Samples() != nil {
		t.Error("nil receiver Samples should be nil")
	}
}

func TestBuildPlanWorkCorpus(t *testing.T) {
	rs := &RunStats{}
	rs.FilesEdited = []string{"internal/agent/Plan_Drift.go"}
	rs.CommandsRun = []string{"go test ./..."}
	corpus := buildPlanWorkCorpus(rs)
	for _, want := range []string{"internal/agent/plan_drift.go", "plan_drift.go", "go test ./..."} {
		if !strings.Contains(corpus, want) {
			t.Errorf("corpus missing %q: %q", want, corpus)
		}
	}
}
