package agentruntime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// syntheticSpawner mimics a CandidateSpawner that hands back a manager
// rejection (synthetic ID) instead of an error - the shape a spawner would
// have if it forgot to check IsSyntheticID itself.
type syntheticSpawner struct {
	calls int
}

func (f *syntheticSpawner) Launch(context.Context, tool.LaunchOptions) (string, string, error) {
	f.calls++
	return "sa-limit-1", "", nil
}

func syntheticSnaps() *fakeSnaps {
	return &fakeSnaps{m: map[string]subagent.Snapshot{
		"sa-limit-1": {
			ID:     "sa-limit-1",
			Status: subagent.StatusFailed,
			Error:  "concurrent sub-agent limit reached (2). Wait for existing sub-agents to finish before spawning new ones.",
		},
	}}
}

func TestRunBestOfNRejectsSyntheticCandidate(t *testing.T) {
	sp := &syntheticSpawner{}
	rep := RunBestOfN(context.Background(), sp, syntheticSnaps(), BestOfNOptions{
		Task:      "independent task",
		N:         2,
		Isolation: "none",
	})
	if rep.Err == "" {
		t.Fatal("expected an error report for a rejected candidate")
	}
	if !strings.Contains(rep.Err, "concurrent sub-agent limit reached") {
		t.Fatalf("report must carry the manager reason, got: %s", rep.Err)
	}
	if sp.calls != 1 {
		t.Fatalf("expected the run to abort after the first rejected candidate, launches = %d", sp.calls)
	}
	if len(rep.Candidates) != 0 {
		t.Fatalf("rejected candidate must not be recorded as launched, got %d", len(rep.Candidates))
	}
	if strings.Contains(rep.Report, "candidate 2/2") {
		t.Fatalf("rejected candidate must not be polled as a running agent: %s", rep.Report)
	}
}

func TestRunWorkflowRejectsSyntheticStep(t *testing.T) {
	sp := &syntheticSpawner{}
	spec := WorkflowSpec{
		Synthesis: "summarize",
		Steps:     []WorkflowStep{{ID: "step-a", Task: "do work"}},
	}
	rep := RunWorkflow(context.Background(), sp, syntheticSnaps(), spec, time.Millisecond)
	lines := strings.Join(rep.StepLines, "\n")
	if !strings.Contains(lines, "LAUNCH FAILED") {
		t.Fatalf("expected a launch failure line, got: %s", lines)
	}
	if !strings.Contains(lines, "concurrent sub-agent limit reached") {
		t.Fatalf("failure line must carry the manager reason, got: %s", lines)
	}
	if strings.Contains(lines, "completed") {
		t.Fatalf("a rejected step must not be reported as completed: %s", lines)
	}
}
