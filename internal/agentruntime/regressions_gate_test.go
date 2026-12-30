// gate regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_bon_gap_ledger_test.go ----

func mkRep(n int, successes int, winnerUsable, degraded bool) BestOfNReport {
	rep := BestOfNReport{N: n, WinnerIndex: -1, Degraded: degraded}
	for i := 0; i < n; i++ {
		st, vd := "failed", "failed"
		if i < successes {

			st, vd = "completed", "succeeded"
		}
		rep.Candidates = append(rep.Candidates, CandidateOutcome{
			Name: "c", ID: "id", Status: st, Verdict: vd,
		})
	}
	if winnerUsable {
		rep.WinnerIndex = 0
		rep.Candidates[0].Status = "completed"
		rep.Candidates[0].Verdict = "succeeded"
	}
	return rep
}

func mkRepCompletedOnly(n int, winnerUsable, degraded bool, partials int) BestOfNReport {
	rep := BestOfNReport{N: n, WinnerIndex: -1, Degraded: degraded}
	for i := 0; i < n; i++ {
		vd := "failed"
		if i < partials {
			vd = "partial"
		}
		rep.Candidates = append(rep.Candidates, CandidateOutcome{
			Name: "c", ID: "id", Status: "completed", Verdict: vd,
		})
	}
	if winnerUsable {
		rep.WinnerIndex = 0
	}
	return rep
}

func TestBONGapLedgerHeadroomHint(t *testing.T) {
	l := NewBONGapLedger("")

	for i := 0; i < 5; i++ {
		l.Record("patrol the repo", mkRep(3, 0, false, true))
	}
	hint, ok := l.AdmissionHint("patrol the repo")
	if !ok {
		t.Fatal("low-headroom history must produce an admission hint")
	}
	if !strings.Contains(hint, "headroom") {
		t.Fatalf("hint should name coverage headroom, got: %s", hint)
	}
}

func TestBONGapLedgerCompletedOnlyIsZeroHeadroom(t *testing.T) {
	l := NewBONGapLedger("")
	for i := 0; i < 5; i++ {
		l.Record("fix flaky test X", mkRepCompletedOnly(3, false, true, 1))
	}
	hint, ok := l.AdmissionHint("fix flaky test X")
	if !ok {
		t.Fatal("all-completed-none-succeeded history must produce a hint")
	}
	if !strings.Contains(hint, "headroom") {
		t.Fatalf("hint should name coverage headroom (generator pool exhausted), got: %s", hint)
	}
	if strings.Contains(hint, "verifier_models") {
		t.Fatalf("misdiagnosis (#4136): hint recommends selector fix but the generator pool has zero true successes: %s", hint)
	}
}

func TestBONGapLedgerSelectorHint(t *testing.T) {
	l := NewBONGapLedger("")

	for i := 0; i < 4; i++ {
		l.Record("fix flaky test", mkRep(2, 2, false, true))
	}
	l.Record("fix flaky test", mkRep(2, 2, true, false))
	hint, ok := l.AdmissionHint("fix flaky test")
	if !ok {
		t.Fatal("weak-selector history must produce an admission hint")
	}
	if !strings.Contains(hint, "verifier_models") {
		t.Fatalf("hint should recommend verifier_models, got: %s", hint)
	}
}

func TestBONGapLedgerHealthyHistorySilent(t *testing.T) {
	l := NewBONGapLedger("")
	for i := 0; i < 8; i++ {
		l.Record("clean task", mkRep(3, 3, true, false))
	}
	if hint, ok := l.AdmissionHint("clean task"); ok {
		t.Fatalf("healthy history must stay silent, got: %s", hint)
	}
}

func TestBONGapLedgerSampleGate(t *testing.T) {
	l := NewBONGapLedger("")
	for i := 0; i < bonLedgerMinSamples-1; i++ {
		l.Record("sparse task", mkRep(2, 0, false, true))
	}
	if _, ok := l.AdmissionHint("sparse task"); ok {
		t.Fatal("below the minimum sample count the ledger must not speak")
	}

	if _, ok := l.AdmissionHint("different task entirely"); ok {
		t.Fatal("unrelated task must have no history")
	}
}

func TestBONGapLedgerWindowTrim(t *testing.T) {
	l := NewBONGapLedger("")

	for i := 0; i < bonLedgerWindow; i++ {
		l.Record("recovering task", mkRep(2, 0, false, true))
	}
	if _, ok := l.AdmissionHint("recovering task"); !ok {
		t.Fatal("pre-trim history should hint")
	}
	for i := 0; i < bonLedgerWindow; i++ {
		l.Record("recovering task", mkRep(2, 2, true, false))
	}
	if hint, ok := l.AdmissionHint("recovering task"); ok {
		t.Fatalf("post-trim healthy window must be silent, got: %s", hint)
	}
}

func TestBONGapLedgerSkipsPartialAndErrored(t *testing.T) {
	l := NewBONGapLedger("")
	partial := mkRep(3, 3, true, false)
	partial.Partial = true
	l.Record("t", partial)
	errored := mkRep(3, 3, true, false)
	errored.Err = "launch failure"
	l.Record("t", errored)
	if _, ok := l.AdmissionHint("t"); ok {
		t.Fatal("partial/errored runs carry no admission signal and must not be recorded")
	}
}

func TestBONGapLedgerPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "bon-gap-ledger.json")
	l1 := NewBONGapLedger(path)
	for i := 0; i < bonLedgerMinSamples; i++ {
		l1.Record("persisted task", mkRep(3, 0, false, true))
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("ledger must persist after record: %v", err)
	}
	l2 := NewBONGapLedger(path)
	if _, ok := l2.AdmissionHint("persisted task"); !ok {
		t.Fatal("reopened ledger must retain the recorded history")
	}
}

func TestBONGapLedgerCorruptStateQuarantined(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bon-gap-ledger.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := NewBONGapLedger(path)
	if _, ok := l.AdmissionHint("anything"); ok {
		t.Fatal("corrupt state must behave as an empty ledger")
	}
}

func TestBONGapLedgerNilAndTestModeSafe(t *testing.T) {
	var nilLedger *BONGapLedger
	nilLedger.Record("t", mkRep(2, 2, true, false))
	if _, ok := nilLedger.AdmissionHint("t"); ok {
		t.Fatal("nil ledger must not speak")
	}

	RecordBestOfNGap("t", mkRep(2, 2, true, false))
	if _, ok := BestOfNAdmissionHint("t"); ok {
		t.Fatal("test mode must not consult or mutate real user state")
	}
}

func TestBONTaskFingerprintStableAndBinning(t *testing.T) {
	a := bonTaskFingerprint("Patrol   the repo\nfor regressions ")
	b := bonTaskFingerprint("patrol the repo for regressions")
	if a != b {
		t.Fatal("whitespace/case churn must not shard one recurring task")
	}
	if bonTaskFingerprint("completely different") == a {
		t.Fatal("different tasks must bin differently")
	}
}

func TestBestOfNReportRendersAdmissionHint(t *testing.T) {
	rep := mkRep(2, 2, true, false)
	rep.AdmissionHint = "ensemble admission: history says stop"
	out := formatBestOfNReport(rep, "succeeded")
	if !strings.Contains(out, "Note: ensemble admission: history says stop") {
		t.Fatalf("admission hint must render as a trailing Note, got: %s", out)
	}

	rep2 := mkRep(2, 2, true, false)
	if out2 := formatBestOfNReport(rep2, "succeeded"); strings.Contains(out2, "Note:") {
		t.Fatalf("no-hint report must not contain a Note line, got: %s", out2)
	}
}

// ---- from zz_issue1484_gate_test.go ----

type gateFakeProvider struct {
	provider.Provider
	block chan struct{}
}

func (f *gateFakeProvider) Name() string { return "fake" }
func (f *gateFakeProvider) Chat(ctx context.Context, msgs []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	if f.block != nil {
		<-f.block
	}
	resp := provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("ok")}},
	}
	return &resp, nil
}

func resetSamplingGate() {
	samplingGateMu.Lock()
	samplingWindowStart = samplingWindowStart.Add(-2 * samplingRateWindow)
	samplingWindowCount = 0
	samplingInFlight = 0
	samplingGateMu.Unlock()
}

func TestIssue1484D_DisabledSwitchRefuses(t *testing.T) {
	resetSamplingGate()
	defer resetSamplingGate()
	h := newMCPSamplingHandler(func() provider.Provider { return &gateFakeProvider{} }, true)
	_, err := h(context.Background(), mcp.SamplingParams{MaxTokens: 16})
	if err == nil || !strings.Contains(err.Error(), "mcp_sampling_disabled") {
		t.Fatalf("disabled switch must refuse with an explanatory error, got %v", err)
	}
}

func TestIssue1484D_EnabledPasses(t *testing.T) {
	resetSamplingGate()
	defer resetSamplingGate()
	h := newMCPSamplingHandler(func() provider.Provider { return &gateFakeProvider{} }, false)
	res, err := h(context.Background(), mcp.SamplingParams{MaxTokens: 16})
	if err != nil {
		t.Fatal(err)
	}
	if res.Content.Text != "ok" {
		t.Fatalf("enabled sampling must pass, got %q", res.Content.Text)
	}
}

func TestIssue1484D_RateCapRefuses(t *testing.T) {
	resetSamplingGate()
	defer resetSamplingGate()
	h := newMCPSamplingHandler(func() provider.Provider { return &gateFakeProvider{} }, false)
	var lastErr error
	for i := 0; i < samplingRateLimit+1; i++ {
		_, lastErr = h(context.Background(), mcp.SamplingParams{MaxTokens: 16})
	}
	if lastErr == nil || !strings.Contains(lastErr.Error(), "rate limit") {
		t.Fatalf("request %d must hit the rate cap, got %v", samplingRateLimit+1, lastErr)
	}
}

func TestIssue1484D_ConcurrencyCapRefuses(t *testing.T) {
	resetSamplingGate()
	defer resetSamplingGate()
	block := make(chan struct{})
	p := &gateFakeProvider{block: block}
	h := newMCPSamplingHandler(func() provider.Provider { return p }, false)

	var wg sync.WaitGroup
	for i := 0; i < samplingMaxInFlight; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = h(context.Background(), mcp.SamplingParams{MaxTokens: 16})
		}()
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		samplingGateMu.Lock()
		inFlight := samplingInFlight
		samplingGateMu.Unlock()
		if inFlight >= samplingMaxInFlight || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err := h(context.Background(), mcp.SamplingParams{MaxTokens: 16})
	if err == nil || !strings.Contains(err.Error(), "concurrency limit") {
		t.Fatalf("third concurrent sampling must be refused, got %v", err)
	}
	close(block)
	wg.Wait()
}

// ---- from zz_issue5401_describe_test.go ----

// TestIssue5401SelectorLessDryRun pins the describe/dry-run face for the
// selector-less merge-gate forms introduced with #5401 ("gh pr merge",
// "gh pr merge feature-branch"): the output must flag the missing PR
// selector AND the preflight guidance must not instruct the agent to run
// merge_preflight on PR number 0, which the tool would reject - it must
// ask to identify the PR first.
func TestIssue5401SelectorLessDryRun(t *testing.T) {
	access := newGatesTestAccess(t)
	adapter := gatesAccessAdapter{inner: access}

	for _, cmd := range []string{
		"gh pr merge",
		"gh pr merge feature-branch",
	} {
		out, err := adapter.Test(cmd)
		if err != nil {
			t.Fatalf("test %q: %v", cmd, err)
		}
		for _, want := range []string{
			"protected: yes",
			"pr selector: none in command",
			"dry-run only",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("dry-run for %q missing %q:\n%s", cmd, want, out)
			}
		}
		if strings.Contains(out, `"pr_number":0`) {
			t.Errorf("dry-run for %q must not direct preflight at PR 0:\n%s", cmd, out)
		}
		if !strings.Contains(out, "identify the PR") {
			t.Errorf("dry-run for %q must ask to identify the PR first:\n%s", cmd, out)
		}
	}
}

// TestIssue5401GateDocMatchesBehavior guards the DefaultMergeGateCommands
// doc comment (QA #5401 nit 1): it must describe the selector-aware
// grammar the matcher actually implements (flags/URL/branch/no-selector
// forms match), not the stale "next token is the PR number" wording that
// described the pre-#5401 bug.
func TestIssue5401GateDocMatchesBehavior(t *testing.T) {
	src, err := os.ReadFile("../../internal/config/gates.go")
	if err != nil {
		t.Fatalf("read gates.go: %v", err)
	}
	for _, stale := range []string{
		"next token is the PR number",
	} {
		if strings.Contains(string(src), stale) {
			t.Errorf("gates.go still carries stale grammar wording %q - describe the selector-aware matcher instead", stale)
		}
	}
	for _, want := range []string{"gh pr merge [<number>", "| <url>", "| <branch>]"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gates.go should document the gh grammar (missing %q)", want)
		}
	}
}

// ---- from zz_issue5530_test.go ----

// TestIssue5530StripDocSyncReminderRoundTrip pins the wrap/strip pair the
// cron outcome correlation depends on: whatever WithDocSyncReminder appends,
// StripDocSyncReminder must remove exactly, and undecorated prompts must
// pass through untouched.
func TestIssue5530StripDocSyncReminderRoundTrip(t *testing.T) {
	for _, p := range []string{
		"check deps",
		"sentinel: weekly sweep",
		"多行\n任务",
		"",
	} {
		wrapped := WithDocSyncReminder(p)
		if got := StripDocSyncReminder(wrapped); got != p {
			t.Fatalf("roundtrip failed for %q: wrapped=%q stripped=%q", p, wrapped, got)
		}
	}

	// Doc-keyword prompts are not decorated and must survive stripping.
	p := "update the readme index"
	if WithDocSyncReminder(p) != p {
		t.Fatal("doc-keyword prompt must not be wrapped")
	}
	if got := StripDocSyncReminder(p); got != p {
		t.Fatalf("undecorated prompt must pass through, got %q", got)
	}
}

// TestIssue5530ReflectionReportsWrappedCronPrompt drives the exact TUI
// composition from the reflection callback: the run stats carry the cron
// prompt WITH the doc-sync reminder appended (handleCronPromptMsg submits
// WithDocSyncReminder(prompt)), and the adapter must strip the decoration
// and record the round against the originating job.
func TestIssue5530ReflectionReportsWrappedCronPrompt(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	const jobPrompt = "sentinel: patrol the backlog"
	job, err := s.Create("0 * * * *", jobPrompt, true, false)
	if err != nil {
		t.Fatal(err)
	}
	// Idle no-op round: no files edited -> no-diff streak increment.
	live := func() *cron.Scheduler { return s }
	stats := agent.RunStats{UserPromptFull: WithDocSyncReminder(jobPrompt)}
	if got := ReportCronRunOutcome(live, stats, StripDocSyncReminder); got != job.ID {
		t.Fatalf("wrapped cron run must resolve to its job, got %q", got)
	}
	if j, _ := s.Get(job.ID); j.NoDiffStreak != 1 {
		t.Fatalf("no-diff round must be recorded, got %+v", j)
	}

	// Producing round: files edited -> streak reset.
	stats2 := agent.RunStats{
		UserPromptFull: WithDocSyncReminder(jobPrompt),
		FilesEdited:    []string{"internal/x.go"},
	}
	if got := ReportCronRunOutcome(live, stats2, StripDocSyncReminder); got != job.ID {
		t.Fatalf("producing cron run must resolve to its job, got %q", got)
	}
	if j, _ := s.Get(job.ID); j.NoDiffStreak != 0 {
		t.Fatalf("producing round must reset the streak, got %+v", j)
	}
}

// TestIssue5530ReflectionReportsBeforeGateAnchor pins the placement of the
// cron outcome report inside SetupReflection's callback: it must run BEFORE
// the ShouldReflect gate, because an idle no-op round (no tool calls, no
// edits) - the exact shape the no-diff guard exists to detect - is rejected
// by that gate.
func TestIssue5530ReflectionReportsBeforeGateAnchor(t *testing.T) {
	src, err := os.ReadFile("reflection.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	reportIdx := strings.Index(text, "ReportCronRunOutcome(")
	gateIdx := strings.Index(text, "ShouldReflect(")
	if reportIdx < 0 {
		t.Fatal("the reflection pipeline must report cron run outcomes (#5530)")
	}
	if gateIdx < 0 || reportIdx > gateIdx {
		t.Fatal("cron outcome report must run before the ShouldReflect gate")
	}
}
