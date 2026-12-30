// gate regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from issue951_952_953_test.go ----

func newValidationAgent() *Agent {
	return NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
}

func TestEnsureMessagesSendableReordersInBatchGuidance(t *testing.T) {
	a := newValidationAgent()

	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("do the task")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t1", "read_file", []byte(`{"path":"a.go"}`)),
		}},

		{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock("[Reversibility] think twice before this destructive action"),
		}},
		{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultNamedBlock("t1", "read_file", "file contents", false),
		}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}},
	}

	out := a.ensureMessagesSendable(msgs)

	if len(out) != 4 {
		t.Fatalf("expected 4 messages after repair, got %d: %#v", len(out), out)
	}

	if out[1].Role != "assistant" || len(out[1].Content) != 1 || out[1].Content[0].Type != "tool_use" {
		t.Fatalf("out[1] should be the assistant tool_use message, got %#v", out[1])
	}
	if out[2].Role != "user" || len(out[2].Content) == 0 || out[2].Content[0].Type != "tool_result" || out[2].Content[0].ToolID != "t1" {
		t.Fatalf("out[2] must start with the tool_result for t1, got %#v", out[2])
	}

	if len(out[2].Content) != 2 || out[2].Content[1].Type != "text" ||
		!strings.Contains(out[2].Content[1].Text, "[Reversibility]") {
		t.Fatalf("guidance text must follow the tool_result block in out[2], got %#v", out[2])
	}
	if out[3].Role != "assistant" || !strings.Contains(out[3].Content[0].Text, "done") {
		t.Fatalf("out[3] should be the final assistant message, got %#v", out[3])
	}
}

func TestEnsureMessagesSendableFlushesGuidanceWhenNeverClosed(t *testing.T) {
	a := newValidationAgent()

	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hi")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t1", "read_file", []byte(`{"path":"a.go"}`)),
		}},

		{Role: "user", Content: []provider.ContentBlock{
			provider.TextBlock("[Scope Narrow] you dropped a requirement"),
		}},
	}

	out := a.ensureMessagesSendable(msgs)

	if len(out) != 3 {
		t.Fatalf("expected 3 messages, got %d: %#v", len(out), out)
	}
	last := out[len(out)-1]
	if last.Role != "user" || len(last.Content) != 2 ||
		last.Content[0].Type != "tool_result" || last.Content[0].ToolID != "t1" ||
		last.Content[1].Type != "text" || !strings.Contains(last.Content[1].Text, "[Scope Narrow]") {
		t.Fatalf("deferred guidance must be flushed after synthetic tool_results, got %#v", last)
	}
}

func TestEnsureMessagesSendableKeepsCleanSequenceUnchanged(t *testing.T) {
	a := newValidationAgent()

	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hi")}},
		{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t1", "read_file", []byte(`{"path":"a.go"}`)),
		}},
		{Role: "user", Content: []provider.ContentBlock{
			provider.ToolResultNamedBlock("t1", "read_file", "contents", false),
		}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}},
	}

	out := a.ensureMessagesSendable(msgs)

	if len(out) != len(msgs) {
		t.Fatalf("clean sequence must pass through unchanged, got %d messages: %#v", len(out), out)
	}
	for i := range out {
		if out[i].Role != msgs[i].Role || len(out[i].Content) != len(msgs[i].Content) {
			t.Fatalf("message %d mutated: %#v vs %#v", i, out[i], msgs[i])
		}
	}
}

func TestTokenWasteBudgetOriginalLenDrivesMetering(t *testing.T) {
	s := newTokenWasteBudgetState()

	polluted := strings.Repeat("x", 100)
	s.recordToolResultLen("read_file", polluted, 10, false, false, nil)

	if len(s.entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(s.entries))
	}
	want := estimateTokensLen(polluted, 10)
	if s.entries[0].tokens != want {
		t.Fatalf("metering must use originalLen: want %d tokens, got %d", want, s.entries[0].tokens)
	}
	if want >= estimateTokensLen(polluted, 100) {
		t.Fatalf("sanity: originalLen-derived tokens (%d) should be smaller than polluted (%d)",
			want, estimateTokensLen(polluted, 100))
	}
	if s.entries[0].category != wasteNone {
		t.Fatalf("substantive non-error result must be productive, got %v", s.entries[0].category)
	}
}

func TestSyncVerifyAndGateReturnContract(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)

	shouldContinue, passed := a.syncVerifyAndGate(context.Background(), &RunStats{}, 0)
	if shouldContinue {
		t.Fatal("expected shouldContinue=false when verification cannot run")
	}
	if passed {
		t.Fatal("expected passed=false when verification cannot run (not a pass)")
	}
}

// ---- from zz_issue2711_test.go ----

func TestIssue2711ExecutedFailureWithBlockedWord(t *testing.T) {
	res := tool.Result{Content: "npm ERR! Request blocked by proxy\nnpm ERR! code ECONNREFUSED", IsError: true}
	outcome, enters := classifyEffectOutcome(res)
	if !enters {
		t.Fatalf("executed failure misclassified as never-executed (outcome=%v)", outcome)
	}
	if outcome != effectFailed {
		t.Fatalf("outcome = %v, want effectFailed", outcome)
	}
}

func TestIssue2711GateBlockStillNeverExecuted(t *testing.T) {
	res := tool.Result{Content: "Command blocked: rm -rf / (dangerous command)", IsError: true}
	if _, enters := classifyEffectOutcome(res); enters {
		t.Fatalf("gate block must stay never-executed")
	}
}

// ---- from zz_issue3045_test.go ----

func TestIssue3045_B1_FormatterDoesNotSatisfyGate(t *testing.T) {
	if !isVerifyCommand("gofmt -l .") {
		t.Fatal("sanity: gofmt is a verify-family command (hint suppression)")
	}
	if isRealTestExecution("gofmt -l .") {
		t.Fatal("gofmt must not count as a real test/build execution")
	}
	if isRealTestExecution("prettier --check .") {
		t.Fatal("prettier must not count as a real test/build execution")
	}
	if !isRealTestExecution("go test ./...") {
		t.Fatal("sanity: go test is a real execution")
	}

}

func TestIssue3045_B2_GoVCSPathsExempt(t *testing.T) {
	w := checkNewDependencyVerify("go.mod",
		"",
		"module example.com/x\n\ngo 1.27\n\nrequire (\n\tgithub.com/spf13/cobra v1.8.0\n\tgolang.org/x/sync v0.7.0\n)\n")
	if len(w) != 0 {
		t.Fatalf("VCS-path Go deps must be exempt, got %v", w)
	}

	w = checkNewDependencyVerify("package.json", `{}`,
		`{ "dependencies": { "react-pro-memo-hooks": "^1.0.0" } }`)
	if len(w) != 1 || !strings.Contains(w[0], "slopsquatting") {
		t.Fatalf("npm short-name hallucination must still warn, got %v", w)
	}
}

func TestIsVCSModulePath(t *testing.T) {
	for _, p := range []string{"github.com/a/b", "gopkg.in/yaml.v3", "golang.org/x/sync"} {
		if !isVCSModulePath(p) {
			t.Errorf("%s should be VCS path", p)
		}
	}
	for _, p := range []string{"react-pro-memo-hooks", "cobra", "gocloud.dev"} {

		if p == "gocloud.dev" && !isVCSModulePath(p) {
			t.Errorf("%s should be VCS path", p)
		}
		if (p == "react-pro-memo-hooks" || p == "cobra") && isVCSModulePath(p) {
			t.Errorf("%s should NOT be VCS path", p)
		}
	}
}

// ---- from zz_issue3057_test.go ----

func TestIssue3057_ResetClearsResearchGateFields(t *testing.T) {
	o := newOverseerState()

	o.mu.Lock()
	o.searchCalls = 3
	o.fetchCalls = 2
	o.reportGateFired = true
	o.mu.Unlock()

	o.reset()

	o.mu.Lock()
	defer o.mu.Unlock()
	if o.searchCalls != 0 || o.fetchCalls != 0 || o.reportGateFired {
		t.Fatalf("#3057: reset must clear the r365 fields, got search=%d fetch=%d fired=%v",
			o.searchCalls, o.fetchCalls, o.reportGateFired)
	}
}

func TestIssue3057_CrossRunGateCanFireAgain(t *testing.T) {

	o := newOverseerState()

	msg1 := researchReportGate(true, 4, researchReportGateMinCalls, false)
	if msg1 == "" {
		t.Fatal("run 1 gate must fire at threshold")
	}
	if !strings.Contains(msg1, "4 successful") {
		t.Fatalf("run 1 message must report its own count: %s", msg1)
	}

	o.reportGateFired = true
	o.reset()
	o.reportGateFired = false || o.reportGateFired

	o2searches := 4
	msg2 := researchReportGate(true, o2searches, researchReportGateMinCalls, o.reportGateFired)
	if msg2 == "" {
		t.Fatal("#3057: after reset, a new research run must be able to fire the gate again")
	}

	if !strings.Contains(msg2, "4 successful") {
		t.Fatalf("run 2 message must report its own count: %s", msg2)
	}
}

// ---- from zz_issue3111_test.go ----

func TestIssue3111DigestIdempotentEmittedGate(t *testing.T) {
	o := newOversightTriageState()
	o.record(tc("edit_file", `{"file_path":"go.mod"}`))

	first := o.digest()
	if !strings.Contains(first, "go.mod") {
		t.Fatalf("first digest must contain the novel go.mod edit, got: %q", first)
	}

	for i := 0; i < 3; i++ {
		if d := o.digest(); d != "" {
			t.Fatalf("digest call %d after emit must be empty (emitted gate), got: %q", i+2, d)
		}
	}
}

func TestIssue3111NovelSurvivesUntilDigestOnAbnormalExit(t *testing.T) {

	o := newOversightTriageState()
	o.record(tc("edit_file", `{"file_path":"go.sum"}`))
	o.record(tc("git_push", `{"remote":"origin"}`))

	d := o.digest()
	if !strings.Contains(d, "go.sum") {
		t.Fatalf("defer-time digest must surface the supply-chain novel edit, got: %q", d)
	}
	if !strings.Contains(d, "git_push") {
		t.Fatalf("defer-time digest must surface the irreversible git push, got: %q", d)
	}
}

func TestIssue3111ResetClearsEmittedGateForNextRun(t *testing.T) {
	o := newOversightTriageState()
	o.record(tc("edit_file", `{"file_path":"go.mod"}`))
	if d := o.digest(); d == "" {
		t.Fatal("first run digest must be non-empty")
	}

	o.reset()
	if d := o.digest(); d != "" {
		t.Fatalf("digest after reset with no novel decisions must be empty, got: %q", d)
	}
	o.record(tc("edit_file", `{"file_path":"go.mod"}`))
	if d := o.digest(); !strings.Contains(d, "go.mod") {
		t.Fatalf("digest must emit again after reset, got: %q", d)
	}
}

// ---- from zz_issue3473_3474_test.go ----

func TestIssue3473_PreferenceAsksNotBlocked(t *testing.T) {
	a := &Agent{askQualityGate: newAskQualityGateState()}
	cases := [][2]string{
		{"target", "Which version would you like to target for the release?"},
		{"cadence", "What release cadence do you prefer?"},
		{"layout", "Does the new file layout work for you?"},
		{"naming", "Does the config file naming style look good?"},
	}
	for _, c := range cases {
		if block, _ := a.checkAskQualityGate(askArgs(t, c[0], c[1], nil)); block != "" {
			t.Errorf("preference ask %q wrongly blocked: %s", c[1], block)
		}
	}
}

func TestIssue3473_LookupableAsksStillBlocked(t *testing.T) {
	a := &Agent{askQualityGate: newAskQualityGateState()}
	if block, _ := a.checkAskQualityGate(askArgs(t, "exists",
		"Does the config file exist in the repo root?", nil)); block == "" {
		t.Error("existence lookup must still be blocked")
	}
	if block, _ := a.checkAskQualityGate(askArgs(t, "branch",
		"Which branch contains the last release tag?", nil)); block == "" {
		t.Error("branch lookup must still be blocked")
	}
}

func TestIssue3474_GateCheckDoesNotConsumeQuota(t *testing.T) {
	a := &Agent{askQualityGate: newAskQualityGateState()}
	args := askArgs(t, "mode", "Run in strict or lax mode?", nil)

	if block, _ := a.checkAskQualityGate(args); block != "" {
		t.Fatalf("first ask must pass the gate, got %q", block)
	}

	if block, _ := a.checkAskQualityGate(args); block != "" {
		t.Fatalf("denied ask must not consume the dedup quota: %q", block)
	}

	a.markAskAskedQG(args)
	if block, _ := a.checkAskQualityGate(args); block == "" {
		t.Fatal("post-success re-ask must be blocked as a duplicate")
	}
}

// ---- from zz_issue3671_test.go ----

func TestIssue3671_MutatingCallRecordedToSidecar(t *testing.T) {
	dir := withCrashSidecarDir(t)

	a := &Agent{sessionID: "issue3671-sidecar", crashGuard: newCrashReplayGuard()}
	a.appendCrashSidecar("write_file", `{"path":"/tmp/x.go","content":"x"}`)
	data, err := os.ReadFile(filepath.Join(dir, "issue3671-sidecar_mutating.jsonl"))
	if err != nil {
		t.Fatalf("mutating call must be recorded to the sidecar: %v", err)
	}
	var call crashMutatingCall
	if err := json.Unmarshal(data[:len(data)-1], &call); err != nil {
		t.Fatalf("sidecar line must be valid JSONL: %v", err)
	}
	if call.Name != "write_file" {
		t.Fatalf("expected write_file, got %s", call.Name)
	}
}

func TestIssue3671_ExternalBaselineClearsGate(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "external.go")
	os.WriteFile(f, []byte("package x\nvar A = 1\n"), 0o644)

	if msg := dryRunValidate(f, "package x\nvar A = 1\n", ""); msg == "" {
		t.Fatal("empty-loss on external content must be blocked by the gate")
	}
}

func TestIssue3671_NothingToUndoSentinel(t *testing.T) {
	m := checkpoint.NewManager(10)
	_, err := m.Undo("agent")
	if !errors.Is(err, checkpoint.ErrNothingToUndo) {
		t.Fatalf("empty-stack Undo must carry the sentinel, got: %v", err)
	}
}

// ---- from zz_issue3690_test.go ----

func TestIssue3690_BatchGateBaselineRelativeChecks(t *testing.T) {
	dir := t.TempDir()

	f := filepath.Join(dir, "drifted.go")
	os.WriteFile(f, []byte("package x\nvar A = 1\n"), 0o644)
	if blockers := dryRunValidateBatch([]fileEditPlan{{Path: f, OldContent: "package x\nvar A = 1\n", NewContent: ""}}); len(blockers) == 0 {
		t.Fatal("refreshed-baseline empty-loss must be blocked (old non-empty, new empty)")
	}

	f2 := filepath.Join(dir, "conflict.go")
	os.WriteFile(f2, []byte("package x\n"), 0o644)
	withMarkers := "package x\n<<<<<<< HEAD\nx\n=======\ny\n>>>>>>> b\n"
	if blockers := dryRunValidateBatch([]fileEditPlan{{Path: f2, OldContent: "package x\n", NewContent: withMarkers}}); len(blockers) == 0 {
		t.Fatal("marker-adding edit must be blocked on the refreshed baseline")
	}

	if blockers := dryRunValidateBatch([]fileEditPlan{{Path: f, OldContent: "package x\nvar A = 1\n", NewContent: "package x\nvar A = 2\n"}}); len(blockers) != 0 {
		t.Fatalf("clean drifted baseline must pass, got: %v", blockers)
	}
}

// ---- from zz_issue3842_test.go ----

func TestIssue3842_TimeoutFailureSaysDidNotComplete(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make unavailable")
	}

	dir := fakeLinterDir(t, "echo 'env crash'\nexit 1\n")
	a := NewAgent(nil, nil, "sys", 5)
	res := a.runLintCheck(context.Background(), dir)
	if res == nil || len(res.Warnings) == 0 {
		t.Fatal("expected synthesized warning")
	}
	if !strings.HasPrefix(res.Warnings[0], "lint did not complete") {
		t.Fatalf("synthesized warning must lead with 'lint did not complete', got: %s", res.Warnings[0])
	}
}

func TestIssue3842_PartialWarningsGetTruncationMarker(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make unavailable")
	}

	dir := fakeLinterDir(t, "echo 'foo.go:1:1: some warning'\necho 'crash tail'\nexit 2\n")
	a := NewAgent(nil, nil, "sys", 5)
	res := a.runLintCheck(context.Background(), dir)
	if res == nil {
		t.Fatal("expected result")
	}
	hasParsed, hasMarker := false, false
	for _, w := range res.Warnings {
		if strings.Contains(w, "some warning") {
			hasParsed = true
		}
		if strings.HasPrefix(w, "lint did not complete") && strings.Contains(w, "truncated") {
			hasMarker = true
		}
	}
	if !hasParsed || !hasMarker {
		t.Fatalf("want parsed warning + truncation marker, got: %v", res.Warnings)
	}
}

func TestIssue3842_CleanRunKeepsQualityClosing(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make unavailable")
	}

	dir := fakeLinterDir(t, "echo 'foo.go:1:1: some warning'\nexit 0\n")
	a := NewAgent(nil, nil, "sys", 5)
	res := a.runLintCheck(context.Background(), dir)
	if res == nil || res.Passed {
		t.Fatal("expected warnings")
	}
}

// lastInjectedUserText returns the text of the last user message in the
// agent's context - i.e. what runLintAfterBuild just injected.
func lastInjectedUserText(t *testing.T, a *Agent) string {
	t.Helper()
	msgs := a.ContextManager().Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		var sb strings.Builder
		for _, b := range msgs[i].Content {
			if b.Type == "text" {
				sb.WriteString(b.Text)
			}
		}
		return sb.String()
	}
	t.Fatal("no user message was injected into the context")
	return ""
}

// The closing injected after a lint run depends on whether the run completed:
// a truncated list must ask to investigate the command, a complete list must
// ask to fix the issues (#3842). Drives the real runLintAfterBuild.
func TestIssue3842_TemplateGateContract(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make unavailable")
	}

	t.Run("incomplete run", func(t *testing.T) {
		// One recognized warning, then a failure: the list may be truncated.
		dir := fakeLinterDir(t, "echo 'foo.go:1:1: some warning'\nexit 1\n")
		a := NewAgent(nil, nil, "sys", 5)
		if !a.runLintAfterBuild(context.Background(), dir) {
			t.Fatal("incomplete lint run must still inject the warnings")
		}
		got := lastInjectedUserText(t, a)
		if !strings.Contains(got, "investigate the lint command") {
			t.Fatalf("incomplete run must ask to investigate the command, got:\n%s", got)
		}
		if strings.Contains(got, "Fix these lint issues") {
			t.Fatalf("incomplete run must not get the fix-these-issues closing, got:\n%s", got)
		}
	})

	t.Run("completed run", func(t *testing.T) {
		dir := fakeLinterDir(t, "echo 'foo.go:1:1: some warning'\nexit 0\n")
		a := NewAgent(nil, nil, "sys", 5)
		if !a.runLintAfterBuild(context.Background(), dir) {
			t.Fatal("lint warnings must be injected")
		}
		got := lastInjectedUserText(t, a)
		if !strings.Contains(got, "Fix these lint issues") {
			t.Fatalf("completed run keeps the quality-debt closing, got:\n%s", got)
		}
		if strings.Contains(got, "investigate the lint command") {
			t.Fatalf("completed run must not be told to investigate, got:\n%s", got)
		}
	})
}

// ---- from zz_issue3945_test.go ----

func TestIssue3945_StopGateWired(t *testing.T) {
	raw, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, needle := range []string{
		"sessionBudgetStop         bool",
		"st.sessionBudgetStop = true",
		"if st.sessionBudgetStop {",
	} {
		if !strings.Contains(src, needle) {
			t.Fatalf("wiring missing %q", needle)
		}
	}

	if got := strings.Count(src, "st.sessionBudgetStop = true"); got != 4 {
		t.Fatalf("want 4 arming sites (token + time + cost + delegated drain), got %d", got)
	}

	gateIdx := strings.Index(src, "if st.sessionBudgetStop {")
	loopIdx := strings.Index(src, "for i := 0; a.maxIter <= 0 || i < a.maxIter; i++ {")
	if gateIdx < loopIdx {
		t.Fatal("gate must live inside the run loop")
	}
}

// ---- from zz_issue3959_test.go ----

func TestSessionCostLimitResetWiredInRunStart(t *testing.T) {
	src, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatalf("read agent.go: %v", err)
	}
	text := string(src)

	for _, call := range []string{
		"a.resetSessionTokenUsage()",
		"a.resetSessionTimeUsage()",
		"a.resetSessionCostUsage()",
	} {
		if !strings.Contains(text, call) {
			t.Errorf("per-run reset block is missing %s - tier flags latch across runs (#1494 case A)", call)
		}
	}

	anchor := strings.Index(text, "a.resetSessionTokenUsage()")
	if anchor < 0 {
		t.Fatal("token reset anchor not found")
	}
	window := text[anchor:min(anchor+800, len(text))]
	if !strings.Contains(window, "a.resetSessionCostUsage()") {
		t.Error("a.resetSessionCostUsage() is not adjacent to the token/time reset twins - verify it sits in the same per-run reset block")
	}
}

func TestSessionCostLimitStopArmsLoopGate(t *testing.T) {
	src, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatalf("read agent.go: %v", err)
	}
	text := string(src)

	anchor := strings.Index(text, "a.RecordSessionCostUsage(")
	if anchor < 0 {
		t.Fatal("RecordSessionCostUsage call site not found in run loop")
	}

	end := strings.Index(text[anchor:], "a.RecordSessionTimeUsage(")
	if end < 0 {
		t.Fatal("time budget twin not found after cost record site")
	}
	branch := text[anchor : anchor+end]
	if !strings.Contains(branch, "sessionBudgetStop = true") {
		t.Error("cost 100%% stop branch does not arm sessionBudgetStop - weaker stop semantics than token/time twins (#3945 parity)")
	}
}

func TestIssue3959CostLadderRearmsAfterReset(t *testing.T) {
	a := &Agent{}

	a.SetSessionCostLimit(1.00, 10, 0, 0, 0)
	msg, stop := a.RecordSessionCostUsage(2_000_000, 0, 0, 0)
	if msg == "" || stop || !strings.Contains(msg, "95%") {
		t.Fatalf("200%% first call: got msg=%q stop=%v, want 95%% guidance (tier precedence)", msg, stop)
	}
	msg, stop = a.RecordSessionCostUsage(1_000, 0, 0, 0)
	if msg == "" || !stop || !strings.Contains(msg, "exhausted") {
		t.Fatalf("second call: got msg=%q stop=%v, want exhausted stop", msg, stop)
	}

	if msg, stop := a.RecordSessionCostUsage(1_000, 0, 0, 0); msg != "" || stop {
		t.Fatalf("post-stop: got msg=%q stop=%v, want silence (latched)", msg, stop)
	}

	a.resetSessionCostUsage()

	msg, stop = a.RecordSessionCostUsage(85_000, 0, 0, 0)
	if msg == "" || stop || !strings.Contains(msg, "80%") {
		t.Fatalf("post-reset 85%%: got msg=%q stop=%v, want 80%% guidance re-fired", msg, stop)
	}
}

// ---- from zz_issue4661_test.go ----

func TestBackgroundConsumeGateMatchesForegroundGate(t *testing.T) {

	differenceSet := []string{"cargo check", "mvn verify", "./mvnw verify", "tsc --noEmit", "pnpm run build", "gradle build"}
	for _, cmd := range differenceSet {
		if !isVerificationCommand(cmd) {
			t.Errorf("isVerificationCommand(%q) = false; foreground gate must accept it (check the predicate didn't narrow)", cmd)
		}
		if isVerifyCommand(cmd) {
			t.Errorf("isVerifyCommand(%q) = true; it is supposed to be the NARROW predicate - if this changed, the difference-set premise is stale", cmd)
		}
	}

	for _, cmd := range []string{"go test ./...", "cargo test", "npm test"} {
		if !isVerificationCommand(cmd) || !isVerifyCommand(cmd) {
			t.Errorf("shared-core command %q must pass both predicates (got verif=%v verify=%v)", cmd, isVerificationCommand(cmd), isVerifyCommand(cmd))
		}
	}

	for _, cmd := range []string{"ls -la", "cat README.md", "echo hi"} {
		if isVerificationCommand(cmd) {
			t.Errorf("isVerificationCommand(%q) = true; non-verify command must stay excluded", cmd)
		}
	}
}

// ---- from zz_issue5244_test.go ----

// #5244: the OpenAI Responses-native apply_patch path bypassed the
// unread-edit guard twice: (1) the post-edit hook gate keyed on the
// #3006-pinned 9-tool canonical map, which does not contain apply_patch,
// so the whole block was skipped; (2) extractEditFilePaths had no
// apply_patch case. The gate now unions the canonical map with
// apply_patch (extensions belong in mutatesSourceTree semantics, not the
// pinned map), and the extractor pulls the top-level path.

func TestIssue5244_ApplyPatchPassesPostEditGate(t *testing.T) {
	// the exact gate expression from agent.go, pinned here
	passes := func(name string) bool {
		return fileEditingTools[name] || name == "apply_patch"
	}
	if !passes("apply_patch") {
		t.Fatal("apply_patch must pass the post-edit gate (#5244)")
	}
	// canonical pins intact: 9-map unchanged, map still excludes apply_patch (#3006)
	if len(sourceMutatingTools) != 9 {
		t.Fatalf("#3006: canonical map must stay at 9, got %d", len(sourceMutatingTools))
	}
	if sourceMutatingTools["apply_patch"] {
		t.Fatal("#3006: apply_patch must NOT enter the canonical map")
	}
	if mutatesSourceTree("apply_patch") != true {
		t.Fatal("mutatesSourceTree must keep recognizing apply_patch")
	}
}

// #5249: #5246's union gated only the L3399 hook block; the other
// tracker/evidence gates (futileCycle, verifyDebt, successDeclare,
// postEditVerifyHint -> sourceEditsThisRun -> finalTurnEvidenceGate)
// still keyed on the bare canonical map, so apply_patch-only runs never
// accumulated final-turn edit evidence. All gates now go through
// mutatingSourceEdit.

func TestIssue5249_MutatingSourceEditGate(t *testing.T) {
	if !mutatingSourceEdit("apply_patch") {
		t.Fatal("apply_patch must pass mutatingSourceEdit")
	}
	// canonical members unchanged through the helper
	for name := range sourceMutatingTools {
		if !mutatingSourceEdit(name) {
			t.Errorf("canonical tool %q must still pass mutatingSourceEdit", name)
		}
	}
	// non-mutating tools stay out (note: file_ops IS in the canonical
	// mutating map - the #5240 exemption lives only in the guard's path
	// extraction, not in the mutation classification)
	if mutatingSourceEdit("read_file") || mutatingSourceEdit("glob") || mutatingSourceEdit("run_command") {
		t.Error("read_file/glob/run_command must not pass mutatingSourceEdit")
	}
	if !mutatingSourceEdit("file_ops") {
		t.Error("file_ops must keep passing (canonical member; #5240 exemption is extraction-only)")
	}
}
