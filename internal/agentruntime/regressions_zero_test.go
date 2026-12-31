// zero regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue2997_test.go ----

func TestIssue2997NoErrorIsProgress(t *testing.T) {
	s := SummarizeTrajectory([]TrajectoryEntry{
		{Kind: "result", Text: "go build: no error, all packages compile"},
	})
	if s.Verdict != "succeeded" {
		t.Fatalf("#2997: 'no error' result must be progress (verdict=succeeded), got %q with failures %v", s.Verdict, s.Failures)
	}
	if len(s.Failures) != 0 {
		t.Fatalf("#2997: no failures expected, got %v", s.Failures)
	}
}

func TestIssue2997FixedErrorIsProgress(t *testing.T) {
	s := SummarizeTrajectory([]TrajectoryEntry{
		{Kind: "result", Text: "fixed the error in parser.go; test now passes"},
	})
	if s.Verdict != "succeeded" {
		t.Fatalf("#2997: resolution phrasing must be progress, got %q with failures %v", s.Verdict, s.Failures)
	}
	if len(s.Failures) != 0 {
		t.Fatalf("#2997: no failures expected, got %v", s.Failures)
	}
}

func TestIssue2997KindErrorStillFailure(t *testing.T) {

	s := SummarizeTrajectory([]TrajectoryEntry{
		{Kind: "result", Text: "tests pass"},
		{Kind: "error", Text: "stderr mentioned: no error but exit 2"},
	})
	if s.Verdict != "partial" {
		t.Fatalf("#2997: kind=error must stay structural failure (partial), got %q", s.Verdict)
	}
	if len(s.Failures) != 1 {
		t.Fatalf("#2997: exactly one failure expected, got %v", s.Failures)
	}
}

func TestIssue2997FixFailedStaysFailure(t *testing.T) {

	s := SummarizeTrajectory([]TrajectoryEntry{
		{Kind: "result", Text: "the previously applied patch: fix failed, tests error out"},
	})
	if s.Verdict == "succeeded" {
		t.Fatalf("#2997: live failure wording must not be rescued, got %q", s.Verdict)
	}
	if len(s.Failures) == 0 {
		t.Fatalf("#2997: expected failure classification")
	}
}

func TestIssue2997ZeroErrorsIsProgress(t *testing.T) {
	s := SummarizeTrajectory([]TrajectoryEntry{
		{Kind: "note", Text: "vet: 0 errors"},
	})
	if s.Verdict != "succeeded" {
		t.Fatalf("#2997: '0 errors' must be progress, got %q", s.Verdict)
	}
}

// ---- from zz_issue543_544_test.go ----

func TestIssue543ApplyToolCallBudgetZeroResets(t *testing.T) {
	ag := agent.NewAgent(nil, nil, "sys", 5)
	defer ag.Close()

	cfg := &config.Config{ToolCallBudget: 77}
	ApplyToolCallBudget(ag, cfg)
	if got := ag.ToolCallBudget(); got != 77 {
		t.Fatalf("after ApplyToolCallBudget(77): want 77, got %d", got)
	}

	cfgNoBudget := &config.Config{ToolCallBudget: 0}
	ApplyToolCallBudget(ag, cfgNoBudget)
	if got := ag.ToolCallBudget(); got != 0 {
		t.Fatalf("after ApplyToolCallBudget(0): want 0 (reset for auto-derive), got %d", got)
	}
}

func TestIssue543ApplyToolCallBudgetNilSafety(t *testing.T) {

	ApplyToolCallBudget(nil, &config.Config{ToolCallBudget: 5})
	ag := agent.NewAgent(nil, nil, "sys", 5)
	defer ag.Close()
	ApplyToolCallBudget(ag, nil)
	if got := ag.ToolCallBudget(); got != 0 {
		t.Fatalf("nil config must leave budget untouched, got %d", got)
	}
}

// ---- from zz_workflow_retry_test.go ----

type wfRetryFake struct {
	mu       sync.Mutex
	launches int
	attempts map[string]int
	outcomes map[string][]string
	outcome  map[string]string
	tasks    map[string]string
	running  map[string]bool
}

func newWfRetryFake() *wfRetryFake {
	return &wfRetryFake{
		attempts: map[string]int{},
		outcomes: map[string][]string{},
		outcome:  map[string]string{},
		tasks:    map[string]string{},
		running:  map[string]bool{},
	}
}

func (f *wfRetryFake) set(name string, outs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outcomes[name] = outs
}

func (f *wfRetryFake) Launch(ctx context.Context, opts tool.LaunchOptions) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launches++
	n := f.attempts[opts.Name]
	f.attempts[opts.Name] = n + 1
	id := fmt.Sprintf("retry-fake-%s-%d", opts.Name, n)
	outs := f.outcomes[opts.Name]
	outcome := "ok:result of " + opts.Name
	if n < len(outs) {
		outcome = outs[n]
	} else if len(outs) > 0 {
		outcome = outs[len(outs)-1]
	}
	if !strings.HasPrefix(outcome, "fail") && !strings.HasPrefix(outcome, "REJECTED") && !strings.HasPrefix(outcome, "ok:") {
		outcome = "ok:" + outcome
	}
	if strings.Contains(opts.Name, "synthesis") {
		outcome = "ok:SYNTH-OK"
	}
	_ = outcome
	f.outcome[id] = outcome
	f.tasks[opts.Name] = opts.Task
	f.running[id] = true
	return id, "", nil
}

func (f *wfRetryFake) Snapshot(id string) (subagent.Snapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running[id] {
		f.running[id] = false
		return subagent.Snapshot{ID: id, Status: subagent.StatusRunning}, true
	}
	out := f.outcome[id]
	if strings.HasPrefix(out, "fail") {
		return subagent.Snapshot{ID: id, Status: subagent.StatusFailed, Result: out}, true
	}
	if strings.HasPrefix(out, "REJECTED") {

		return subagent.Snapshot{ID: id, Status: subagent.StatusCompleted, Result: out}, true
	}
	return subagent.Snapshot{ID: id, Status: subagent.StatusCompleted, Result: strings.TrimPrefix(out, "ok:")}, true
}

func (f *wfRetryFake) RunningCount() int { return 0 }

func (f *wfRetryFake) totalLaunches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.launches
}

func (f *wfRetryFake) launchesFor(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts[name]
}

func (f *wfRetryFake) taskFor(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tasks[name]
}

func TestWorkflowStepRetryRecoversFromTransientFailure(t *testing.T) {
	f := newWfRetryFake()

	f.set("wf-upstream", "fail:LLM 503", "ok:UPSTREAM-OK")

	spec := WorkflowSpec{
		Steps: []WorkflowStep{
			{ID: "upstream", Task: "produce evidence", Retries: 1},
			{ID: "downstream", Task: "consume evidence", DependsOn: []string{"upstream"}},
		},
		Synthesis: "fold the outputs",
	}
	rep := RunWorkflow(context.Background(), f, f, spec, wfPoll)

	if rep.Err != "" {
		t.Fatalf("unexpected workflow error: %s", rep.Err)
	}
	if rep.Partial {
		t.Fatalf("unexpected partial: %+v", rep.LiveStepID)
	}
	joined := strings.Join(rep.StepLines, "\n")
	if !strings.Contains(joined, "retrying (attempt 1/1)") {
		t.Fatalf("expected a retry StepLine, got:\n%s", joined)
	}
	if !strings.Contains(rep.Synthesis, "UPSTREAM-OK") && !strings.Contains(joined, "upstream") {
		t.Fatalf("upstream result missing from synthesis:\n%s\n---\n%s", joined, rep.Synthesis)
	}

	for _, ln := range rep.StepLines {
		if strings.Contains(ln, "downstream") && strings.Contains(ln, "BLOCKED") {
			t.Fatalf("downstream was poisoned despite retry:\n%s", joined)
		}
	}

	if got := f.totalLaunches(); got != 4 {
		t.Fatalf("expected 4 launches (upstream x2 + downstream + synthesis), got %d:\n%s", got, joined)
	}
}

func TestWorkflowRetryExhaustedFailsForReal(t *testing.T) {
	f := newWfRetryFake()
	f.set("wf-flaky", "fail:always fails")

	spec := WorkflowSpec{
		Steps: []WorkflowStep{
			{ID: "flaky", Task: "doomed step", Retries: 1},
			{ID: "victim", Task: "runs without doomed output", DependsOn: []string{"flaky"}},
		},
		Synthesis: "fold the outputs",
	}
	rep := RunWorkflow(context.Background(), f, f, spec, wfPoll)

	joined := strings.Join(rep.StepLines, "\n")
	if !strings.Contains(joined, "retrying (attempt 1/1)") {
		t.Fatalf("expected one retry StepLine, got:\n%s", joined)
	}
	if strings.Count(joined, "retrying") != 1 {
		t.Fatalf("budget 1 must not retry twice:\n%s", joined)
	}

	if got := f.launchesFor("wf-flaky"); got != 2 {
		t.Fatalf("expected wf-flaky launched twice (initial + 1 retry), got %d", got)
	}
	if got := f.launchesFor("wf-victim"); got != 1 {
		t.Fatalf("expected wf-victim launched once, got %d", got)
	}
	if synth := f.taskFor("wf-synthesis"); !strings.Contains(synth, "flaky: failed") {
		t.Fatalf("synthesis input must surface flaky's terminal failure:\n%s", synth)
	}
}

func TestWorkflowRetriesValidation(t *testing.T) {
	spec := WorkflowSpec{
		Steps: []WorkflowStep{
			{ID: "a", Task: "t", Retries: 3},
		},
		Synthesis: "s",
	}
	if _, err := spec.Validate(); err == nil || !strings.Contains(err.Error(), "retries") {
		t.Fatalf("expected retries range error, got %v", err)
	}
	spec.Steps[0].Retries = -1
	if _, err := spec.Validate(); err == nil || !strings.Contains(err.Error(), "retries") {
		t.Fatalf("expected negative retries error, got %v", err)
	}
}

func TestWorkflowRetryDefaultZeroBehaviorUnchanged(t *testing.T) {
	f := newWfRetryFake()
	f.set("wf-once", "fail:boom")

	spec := WorkflowSpec{
		Steps: []WorkflowStep{
			{ID: "once", Task: "fails once, no budget"},
			{ID: "child", Task: "child", DependsOn: []string{"once"}},
		},
		Synthesis: "s",
	}
	rep := RunWorkflow(context.Background(), f, f, spec, wfPoll)

	joined := strings.Join(rep.StepLines, "\n")
	if strings.Contains(joined, "retrying") {
		t.Fatalf("no retry expected with Retries=0:\n%s", joined)
	}
	if got := f.launchesFor("wf-once"); got != 1 {
		t.Fatalf("expected exactly 1 launch of the failing step, got %d", got)
	}
	if synth := f.taskFor("wf-synthesis"); !strings.Contains(synth, "once: failed") {
		t.Fatalf("synthesis input must surface the failure:\n%s", synth)
	}
}
