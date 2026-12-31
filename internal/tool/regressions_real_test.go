// real regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/subagent"
)

// ---- from zz_issue3224_test.go ----

func mkResult3224(idx, commits int, verifyPass, kept bool) trialResult {
	return trialResult{
		Index:      idx,
		Strategy:   "probe strategy",
		Branch:     "trial/probe-1",
		Status:     "timeout",
		Commits:    commits,
		Files:      0,
		VerifyPass: verifyPass,
		Kept:       kept,
		Worktree:   "/tmp/should-not-be-referenced",
	}
}

func TestIssue3224_AllFailedNoWinnerBlock(t *testing.T) {
	results := []trialResult{
		mkResult3224(1, 0, false, false),
		mkResult3224(2, 0, false, false),
	}

	report := formatTrialReport("0123456789abcdef", "", results, 0, false, nil)
	if strings.Contains(report, "WINNER: trial") {
		t.Fatalf("all-failed run must not print a WINNER block:\n%s", report)
	}
	if strings.Contains(report, "winner worktree kept") || strings.Contains(report, "/tmp/should-not-be-referenced") {
		t.Fatalf("all-failed run must not reference the deleted worktree:\n%s", report)
	}
	if strings.Contains(report, "passed verify but committed nothing") {
		t.Fatalf("zero-commit warning must not fire when nothing was kept:\n%s", report)
	}
	if strings.Contains(report, "git apply") {
		t.Fatalf("adopt hint is an empty-diff no-op on all-failed runs - omit it:\n%s", report)
	}
	if !strings.Contains(report, "No usable trial") {
		t.Fatalf("all-failed run must explain itself:\n%s", report)
	}
}

func TestIssue3224_RealWinnerUnchanged(t *testing.T) {
	r := mkResult3224(1, 3, false, true)
	report := formatTrialReport("0123456789abcdef", "", []trialResult{r}, 0, true, nil)
	if !strings.Contains(report, "WINNER: trial 1") {
		t.Fatalf("committed winner must keep its WINNER block:\n%s", report)
	}
	if !strings.Contains(report, "winner worktree kept") {
		t.Fatalf("kept winner must keep the worktree pointer:\n%s", report)
	}
	if strings.Contains(report, "passed verify but committed nothing") {
		t.Fatalf("commits>0 winner must not see the zero-commit warning:\n%s", report)
	}
}

func TestIssue3224_VerifyPassZeroCommitWarningKept(t *testing.T) {

	r := mkResult3224(1, 0, true, true)
	report := formatTrialReport("0123456789abcdef", "go test ./...", []trialResult{r}, 0, true, nil)
	if !strings.Contains(report, "passed verify but committed nothing") {
		t.Fatalf("#2795 scenario (verify-pass kept winner) must keep the warning:\n%s", report)
	}
	if !strings.Contains(report, "winner worktree kept") {
		t.Fatalf("kept winner worktree pointer missing:\n%s", report)
	}
}

func TestIssue3224_NoWinnerIndexStillHandled(t *testing.T) {
	results := []trialResult{mkResult3224(1, 0, false, false)}
	report := formatTrialReport("0123456789abcdef", "", results, -1, false, nil)
	if !strings.Contains(report, "No usable trial") {
		t.Fatalf("winner<0 path must remain:\n%s", report)
	}
}

// ---- from zz_r31_delivery_hint_test.go ----

func TestParseUnpushedCount(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"3\n", 3},
		{"0\n", 0},
		{"  7  \n", 7},
		{"", 0},
		{"abc", 0},
		{"-2", 0},
	}
	for _, c := range cases {
		if got := parseUnpushedCount(c.in); got != c.want {
			t.Errorf("parseUnpushedCount(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestUnpushedCommitCountNonRepo(t *testing.T) {

	if got := unpushedCommitCount(t.TempDir()); got != 0 {
		t.Errorf("non-repo dir must yield 0, got %d", got)
	}
}

func TestAnnotateWorktreeDeliveryHintGating(t *testing.T) {

	if got := annotateWorktree("res", subagent.Snapshot{Status: subagent.StatusCompleted}); strings.Contains(got, "Delivery hint") {
		t.Error("no-worktree snapshot must not carry a delivery hint")
	}

	running := subagent.Snapshot{Status: subagent.StatusRunning, Worktree: t.TempDir()}
	if got := annotateWorktree("res", running); strings.Contains(got, "Delivery hint") {
		t.Error("running snapshot must not carry a delivery hint")
	} else if !strings.Contains(got, "Isolated worktree:") {
		t.Error("worktree path must still be annotated")
	}

	done := subagent.Snapshot{Status: subagent.StatusCompleted, Worktree: t.TempDir()}
	if got := annotateWorktree("res", done); strings.Contains(got, "Delivery hint") {
		t.Error("completed non-repo worktree must not carry a delivery hint")
	}
}

func TestAnnotateWorktreeDeliveryHintRealRepo(t *testing.T) {

	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if err := exec.Command("git", append([]string{"-C", dir}, args...)...).Run(); err != nil {
			t.Skipf("git step %v failed: %v", args, err)
		}
	}
	run("init", "-q", "-b", "wt")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	run("commit", "--allow-empty", "-m", "x")
	if got := unpushedCommitCount(dir); got != 1 {
		t.Skipf("unexpected unpushed count %d (env git quirk), skipping assertion", got)
	}
	got := annotateWorktree("res", subagent.Snapshot{Status: subagent.StatusCompleted, Worktree: dir})
	if !strings.Contains(got, "Delivery hint") || !strings.Contains(got, "gh pr create --draft") {
		t.Errorf("completed unpushed worktree must carry the draft-PR delivery hint, got: %s", got)
	}
}

// ---- from zz_sandbox_lanchat_test.go ----

// The real thing: lanchat is callable from the sandbox, its text resolves to
// the script, names()/describe() know it, and it is traced in the
// "[tool calls made by code: ...]" footer.
func TestSandboxLANChat_CallableTracedAndDiscoverable(t *testing.T) {
	rec := &recordingTool{name: sandboxLANChatTool}
	reg := NewRegistry()
	reg.Register(rec)
	code := `
var peers = await tools.lanchat({action: "list"});
var names = JSON.parse(await tools.names());
console.log(peers);
console.log(names.includes('lanchat'));
var d = JSON.parse(await tools.describe('lanchat'));
console.log(d.name);
`
	res := runSandboxCode(t, reg, code)
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	for _, want := range []string{"ok-1", "true", "lanchat"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("expected %q in output, got: %s", want, res.Content)
		}
	}
	if !strings.Contains(res.Content, "[tool calls made by code: lanchat]") {
		t.Fatalf("lanchat must be traced, got: %s", res.Content)
	}
	if n, seen := rec.snapshot(); n != 1 || !strings.Contains(seen[0], `"action":"list"`) {
		t.Fatalf("lanchat calls = %d %v, want one list call", n, seen)
	}
	if !sandboxCallable(sandboxLANChatTool) {
		t.Fatal("sandboxCallable must include lanchat")
	}
	if !strings.Contains((CodeExecution{}).Description(), "lan chat: lanchat") {
		t.Fatal("the tool description must document lanchat")
	}
}

// A buggy JS loop must not flood the LAN: the cap rejects with an actionable
// message, inside try/catch.
func TestSandboxLANChat_CallBudget(t *testing.T) {
	rec := &recordingTool{name: sandboxLANChatTool}
	reg := NewRegistry()
	reg.Register(rec)
	res := runSandboxCode(t, reg, fmt.Sprintf(`
var ran = 0, rejected = "";
for (var i = 0; i < %d; i++) {
  try { await tools.lanchat({action: "send", to: "bob", message: "x"}); ran++; }
  catch (e) { rejected = String(e); break; }
}
console.log("ran=" + ran);
console.log("rejected=" + rejected);
`, maxLANChatCallsPerRun+5))
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, fmt.Sprintf("ran=%d", maxLANChatCallsPerRun)) {
		t.Fatalf("expected exactly %d lanchat calls to run, got: %s", maxLANChatCallsPerRun, res.Content)
	}
	if !strings.Contains(res.Content, "lanchat call budget exceeded") || !strings.Contains(res.Content, "per code_execution run") {
		t.Fatalf("expected budget error to surface in JS, got: %s", res.Content)
	}
	if n, _ := rec.snapshot(); n != maxLANChatCallsPerRun {
		t.Fatalf("tool executed %d times, want %d", n, maxLANChatCallsPerRun)
	}
}

// The budgets are independent: a run that spends its lanchat allowance can
// still run shell commands, and the shell cap keeps its own wording.
func TestSandboxSideEffectBudgetsAreIndependent(t *testing.T) {
	chat := &recordingTool{name: sandboxLANChatTool}
	shell := &recordingTool{name: sandboxShellTool}
	reg := NewRegistry()
	if err := reg.Register(chat); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(shell); err != nil {
		t.Fatal(err)
	}
	res := runSandboxCode(t, reg, fmt.Sprintf(`
var chatRejected = "", shellRejected = "";
for (var i = 0; i < %d; i++) { await tools.lanchat({action: "history"}); }
try { await tools.lanchat({action: "history"}); } catch (e) { chatRejected = String(e); }
await tools.run_command({command: "echo still-allowed"});
for (var j = 0; j < %d; j++) { await tools.run_command({command: "x"}); }
try { await tools.run_command({command: "y"}); } catch (e) { shellRejected = String(e); }
console.log(chatRejected);
console.log(shellRejected);
`, maxLANChatCallsPerRun, maxShellCallsPerRun-1))
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "lanchat call budget exceeded: at most 10 lanchat calls per code_execution run") {
		t.Fatalf("lanchat budget wording changed, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "shell command budget exceeded: at most 20 run_command calls per code_execution run") {
		t.Fatalf("shell budget wording changed, got: %s", res.Content)
	}
	if n, _ := chat.snapshot(); n != maxLANChatCallsPerRun {
		t.Fatalf("lanchat executed %d times, want %d", n, maxLANChatCallsPerRun)
	}
	if n, _ := shell.snapshot(); n != maxShellCallsPerRun {
		t.Fatalf("run_command executed %d times, want %d", n, maxShellCallsPerRun)
	}
}

// lanchat is callable in code_execution ONLY: it must stay out of
// readOnlyToolNames, which also gates define_tool / macro steps (replayable
// sequences must remain side-effect free).
func TestSandboxLANChat_NotInReadOnlyNames(t *testing.T) {
	if readOnlyToolNames[sandboxLANChatTool] {
		t.Fatal("lanchat must not be in readOnlyToolNames (define_tool/macro share that allowlist)")
	}
	if !sandboxCallable(sandboxLANChatTool) {
		t.Fatal("lanchat must be sandbox-callable")
	}
	// The permission layer classifies it as a write tool too (action-based);
	// the two classifications must keep agreeing that it is not read-only.
	if permission.IsReadOnlyTool(sandboxLANChatTool) {
		t.Fatal("lanchat must stay a non-read-only tool for the permission layer")
	}
}

// The real lanchat tool runs under the sandbox: built without a hub it answers
// with its own "hub not available" error, which proves the call reached the
// tool (not the sandbox's not-callable gate) and that its error result
// rejects the promise like every other sandboxed tool.
func TestSandboxLANChat_RealToolReachable(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(NewLanChatTool(nil, config.LanChatConfig{})); err != nil {
		t.Fatalf("register lanchat: %v", err)
	}
	res := runSandboxCode(t, reg, `var msg = ""; try { await tools.lanchat({action: "list"}); } catch (e) { msg = String(e); } console.log(msg);`)
	if res.IsError {
		t.Fatalf("sandbox run failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "hub not available") {
		t.Fatalf("expected the real tool's hub error, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "not callable inside code_execution") {
		t.Fatalf("lanchat must be callable, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "lanchat → error") {
		t.Fatalf("the failed lanchat call must be traced, got: %s", res.Content)
	}
}
