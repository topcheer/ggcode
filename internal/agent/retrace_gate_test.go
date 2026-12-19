package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

func TestRetraceShouldCheck(t *testing.T) {
	base := postEditVerifyState{sourceEditsThisRun: 2, realBuildOrTestRunThisRun: true}
	cases := []struct {
		name     string
		pv       postEditVerifyState
		research bool
		fired    bool
		want     bool
	}{
		{"happy path", base, false, false, true},
		{"no edits", postEditVerifyState{sourceEditsThisRun: 0, realBuildOrTestRunThisRun: true}, false, false, false},
		{"no receipt", postEditVerifyState{sourceEditsThisRun: 3, realBuildOrTestRunThisRun: false}, false, false, false},
		{"research mode", base, true, false, false},
		{"already fired", base, false, true, false},
	}
	for _, c := range cases {
		if got := retraceShouldCheck(c.pv, c.research, c.fired); got != c.want {
			t.Errorf("%s: retraceShouldCheck = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestBackwardIsolation(t *testing.T) {
	task := "Fix the login timeout bug in session.go and add a regression test"
	diff := "diff --git a/internal/session.go b/internal/session.go\n+timeout = 30"
	msgs := buildBackwardMessages(diff)
	for i, m := range msgs {
		blob := ""
		for _, c := range m.Content {
			if c.Text != "" {
				blob += c.Text
			}
		}
		if strings.Contains(blob, task) {
			t.Fatalf("backward message %d leaks the task text (anchoring broken)", i)
		}
		if !strings.Contains(blob, diff) {
			t.Fatalf("backward message %d missing the diff", i)
		}
	}

	rec := buildReconcileMessages(task, "reconstruction", diff)
	found := false
	for _, m := range rec {
		for _, c := range m.Content {
			if strings.Contains(c.Text, task) {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("reconcile message must include the task text")
	}
}

func TestParseRetraceVerdict(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"aligned", "analysis...\nRETRACE: aligned", "aligned"},
		{"misaligned", "RETRACE: misaligned", "misaligned"},
		{"partial with annotation", "RETRACE: partial (test half done)", "partial"},
		{"no marker", "looks fine to me", ""},
		{"garbage after marker", "RETRACE: maybe", ""},
		{"marker scrolled out", "RETRACE: aligned\nl1\nl2\nl3\nl4\nl5\nl6\nl7", ""},
	}
	for _, c := range cases {
		v, guidance := parseRetraceVerdict(c.out)
		if v != c.want {
			t.Errorf("%s: verdict = %q, want %q", c.name, v, c.want)
		}
		if v != "" && guidance == "" {
			t.Errorf("%s: guidance empty despite verdict", c.name)
		}
	}
}

func TestRetraceInjectMessage(t *testing.T) {
	for _, v := range []string{"partial", "misaligned"} {
		msg := retraceInjectMessage(v, "PROBLEM: X\nSCOPE: half\nRevision: add the missing test")
		if !strings.Contains(msg, "[retrace-gate]") {
			t.Errorf("%s: injection missing gate tag", v)
		}
		if !strings.Contains(msg, "add the missing test") {
			t.Errorf("%s: injection missing reviewer guidance", v)
		}
	}

	long := strings.Repeat("x", 5000)
	msg := retraceInjectMessage("misaligned", long)
	if len(msg) > retraceMsgCap+100 {
		t.Fatalf("injection not capped: %d bytes", len(msg))
	}
}

func TestRetraceGateStateZeroValue(t *testing.T) {
	var s retraceGateState
	if s.firedThisRun {
		t.Fatal("zero-value retraceGateState must not be fired")
	}
	_ = context.Background()
}

func TestRetraceVerificationSurvivesProviderPanic(t *testing.T) {
	a := &Agent{provider: &panicStreamProvider{}}
	done := make(chan string, 1)
	go func() {
		done <- a.runRetraceVerification(context.Background(), "fix the bug", "diff --git a/x.go b/x.go")
	}()
	select {
	case msg := <-done:
		if msg != "" {
			t.Fatalf("panic must pass through with empty injection, got %.60q", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gate did not recover the panic fast enough — likely took the stall-timeout path, not the recover path")
	}
}

type panicStreamProvider struct{ provider.Provider }

func (p *panicStreamProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	var nilMap map[string]int
	nilMap["boom"] = 1
	return nil, nil
}

func newGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "tracked.txt")
	run("commit", "-q", "-m", "base")
	return dir
}

func TestUncommittedDiffUntrackedOnly(t *testing.T) {
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "newmod.go"), []byte("package newmod\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := uncommittedDiff(dir)
	if !strings.Contains(got, "newmod.go") || !strings.Contains(got, "package newmod") {
		t.Fatalf("scenario A: untracked-only delivery invisible to retrace gate, diff =\n%s", got)
	}
	if strings.TrimSpace(got) == "" {
		t.Fatal("scenario A: empty diff for untracked-only delivery")
	}
}

func TestUncommittedDiffMixed(t *testing.T) {
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("base\nedited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "helper.go"), []byte("package helper\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := uncommittedDiff(dir)
	if !strings.Contains(got, "edited") {
		t.Fatalf("scenario B: tracked modification missing from diff:\n%s", got)
	}
	if !strings.Contains(got, "helper.go") || !strings.Contains(got, "package helper") {
		t.Fatalf("scenario B: untracked half missing from diff (biased reconstruction):\n%s", got)
	}
}

func TestUncommittedDiffIgnoresIgnored(t *testing.T) {
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "noise.log"), []byte("build noise\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := uncommittedDiff(dir); strings.Contains(got, "noise.log") {
		t.Fatalf("ignored file leaked into retrace diff:\n%s", got)
	}
}

// The harness directory is ggcode's own runtime state, never the change under
// review. A tracked .ggcode/ file that differs from HEAD, and the files a run
// leaves in .ggcode/ when the directory is not ignored (a name that is not
// ASCII, a name with a space), must not reach the verifier's reconstruction.
func TestUncommittedDiffExcludesHarnessState(t *testing.T) {
	dir := newGitRepo(t)
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	for _, rel := range []string{".ggcode/state.json", ".ggcode/memory/经验/记录.md"} {
		write(rel, "v1\n")
	}
	run("add", "-f", ".")
	run("commit", "-q", "-m", "harness tracked")
	write(".ggcode/state.json", "v2\n")
	write(".ggcode/memory/经验/记录.md", "v2\n")
	write(".ggcode/tool-usage-hints.json", "harness churn\n")
	write(".ggcode/untracked dir/u file.md", "harness churn\n")
	write("tracked.txt", "base\nedited\n")
	write("helper.go", "package helper\n")
	// An untracked task file whose name is not ASCII is still the task's.
	write("docs/说明.md", "task note\n")

	got := uncommittedDiff(dir)
	for _, want := range []string{"edited", "helper.go", "package helper", "说明.md", "task note"} {
		if !strings.Contains(got, want) {
			t.Errorf("task change %q missing from the retrace diff:\n%s", want, got)
		}
	}
	for _, noise := range []string{"ggcode", "state.json", "记录", "harness churn", "untracked dir"} {
		if strings.Contains(got, noise) {
			t.Errorf("harness state %q reached the retrace diff:\n%s", noise, got)
		}
	}
}

// Every untracked file used to cost one `git diff --no-index` subprocess with
// no cap and no timeout: a scratch tree with 500 of them ran 500 processes
// before the gate could speak. The walk is now bounded in count and in time.
func TestUncommittedDiffBoundsUntrackedSubprocesses(t *testing.T) {
	dir := newGitRepo(t)
	const n = 500
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("new%03d.txt", i)), []byte(fmt.Sprintf("content %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var calls, perFile, withDeadline int
	prev := retraceGit
	retraceGit = func(ctx context.Context, workingDir string, args ...string) ([]byte, error) {
		calls++
		if slices.Contains(args, "--no-index") {
			perFile++
		}
		if _, ok := ctx.Deadline(); ok {
			withDeadline++
		}
		return exec.CommandContext(ctx, "git", append([]string{"-C", workingDir}, args...)...).Output()
	}
	t.Cleanup(func() { retraceGit = prev })

	got := uncommittedDiff(dir)
	if perFile > untrackedDiffCap {
		t.Fatalf("untracked walk spawned %d per-file subprocesses for %d untracked files, cap is %d", perFile, n, untrackedDiffCap)
	}
	if perFile == 0 {
		t.Fatal("untracked files were not diffed at all")
	}
	// 1 diff HEAD + 1 ls-files + the per-file diffs: nothing else may spawn.
	if calls != 2+perFile {
		t.Fatalf("unexpected subprocess count: %d total, %d per-file", calls, perFile)
	}
	if withDeadline != calls {
		t.Fatalf("%d of %d git calls ran without a deadline", calls-withDeadline, calls)
	}
	if !strings.Contains(got, "new000.txt") {
		t.Fatalf("first untracked files missing from the diff:\n%s", got)
	}
	if strings.Contains(got, "new499.txt") {
		t.Fatalf("files past the cap must not be diffed:\n%s", got)
	}
}
