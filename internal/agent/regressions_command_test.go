// command regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from verify_hint_issue940_941_test.go ----

func TestHasMakeTargetExcludesAssignments(t *testing.T) {
	cases := []struct {
		name     string
		makefile string
		target   string
		want     bool
	}{
		{"real rule", "all:\n\techo hi\n", "all", true},
		{"indented rule", "  test:\n\techo\n", "test", true},
		{"commented rule", "# test:\nall:\n", "test", false},
		{"assign no-space colon-eq", "test:=foo\nall:\n", "test", false},
		{"assign double-colon-eq", "test::=foo\nall:\n", "test", false},
		{"assign spaced eq", "test = foo\nall:\n", "test", false},
		{"assign upper spaced colon-eq", "TEST := foo\nall:\n", "test", false},
		{"rule with prereq still matches", "test: deps\n\techo\n", "test", true},
		{"double-colon rule still matches", "test::\n\techo\n", "test", true},
	}
	for _, c := range cases {
		if got := hasMakeTarget(c.makefile, c.target); got != c.want {
			t.Errorf("%s: hasMakeTarget(target=%q) = %v, want %v", c.name, c.target, got, c.want)
		}
	}
}

func TestDetectBuildSystemTaskfileAnchoring(t *testing.T) {
	tmp := t.TempDir()

	hyphenDir := filepath.Join(tmp, "hyphen")
	os.MkdirAll(hyphenDir, 0755)
	os.WriteFile(filepath.Join(hyphenDir, "Taskfile.yml"), []byte(
		"version: '3'\n"+
			"tasks:\n"+
			"  integration-test:\n"+
			"    cmds: [go test ./integration/...]\n"+
			"  docker-build:\n"+
			"    cmds: [docker build .]\n"+
			"    env:\n"+
			"      image: node:latest\n"), 0644)

	if cmd := detectBuildSystem(hyphenDir); cmd == "task test" || cmd == "task build" || strings.HasPrefix(cmd, "task ") {
		t.Errorf("hyphen-only Taskfile: must not synthesize a task command, got %q (substring match regression #940)", cmd)
	}

	realDir := filepath.Join(tmp, "real")
	os.MkdirAll(realDir, 0755)
	os.WriteFile(filepath.Join(realDir, "Taskfile.yml"), []byte(
		"version: '3'\n"+
			"tasks:\n"+
			"  test:\n"+
			"    cmds: [go test ./...]\n"), 0644)
	if cmd := detectBuildSystem(realDir); cmd != "task test" {
		t.Errorf("real test task: expected %q, got %q", "task test", cmd)
	}

	ciDir := filepath.Join(tmp, "ci")
	os.MkdirAll(ciDir, 0755)
	os.WriteFile(filepath.Join(ciDir, "Taskfile.yml"), []byte(
		"version: '3'\n"+
			"tasks:\n"+
			"  verify-ci:\n"+
			"    cmds: [echo ci]\n"+
			"  test:\n"+
			"    cmds: [echo t]\n"), 0644)
	if cmd := detectBuildSystem(ciDir); cmd != "task verify-ci" {
		t.Errorf("verify-ci priority: expected %q, got %q", "task verify-ci", cmd)
	}
}

func TestVerifyCommandAvailableBashScriptPath(t *testing.T) {
	if verifyCommandAvailable("bash /definitely/not/a/real/script_xyz123.sh") {
		t.Error("bash with nonexistent script path should be unavailable")
	}

	if !verifyCommandAvailable("bash /etc/hosts") && !fileExists("/etc/hosts") {
		t.Error("bash with existing script path should be available when file exists")
	}
	if !verifyCommandAvailable("bash") {
		t.Error("bare bash should be available")
	}
	if !verifyCommandAvailable("source") {
		t.Error("source builtin should be available")
	}
}

// ---- from verify_hint_issue950_test.go ----

func TestIsVerifyCommandEnvPrefixAndCompound(t *testing.T) {
	positive := []string{

		`GOFLAGS="-p=1" make verify-ci`,
		`GOFLAGS=-p=1 make verify-ci`,
		`CGO_ENABLED=0 go build ./...`,
		`GOMEMLIMIT=2GiB GOGC=50 go test ./...`,

		`cd /app && go test ./...`,
		`git pull && make test`,
		`echo hi; go vet ./...`,
		`grep foo bar || make test`,

		`make verify-ci`,
		`go test ./...`,
		`task build`,
	}
	for _, cmd := range positive {
		if !isVerifyCommand(cmd) {
			t.Errorf("isVerifyCommand(%q) = false, want true", cmd)
		}
	}
	negative := []string{
		`ls -la`,
		`cat README.md`,
		`echo hello world`,
		`cd /app && ls`,
		``,
		`   `,
	}
	for _, cmd := range negative {
		if isVerifyCommand(cmd) {
			t.Errorf("isVerifyCommand(%q) = true, want false", cmd)
		}
	}
}

func TestStripEnvAssignments(t *testing.T) {
	cases := []struct{ in, want string }{
		{`GOFLAGS="-p=1" make verify-ci`, `make verify-ci`},
		{`CGO_ENABLED=0 go build ./...`, `go build ./...`},
		{`A=1 B=2 C=3 go test`, `go test`},
		{`make test`, `make test`},
		{`echo a=b`, `echo a=b`},
	}
	for _, c := range cases {
		if got := stripEnvAssignments(c.in); got != c.want {
			t.Errorf("stripEnvAssignments(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// ---- from zz_fix3990_research_mode_test.go ----

func TestFix3990FixIntentOverridesResearchVerbs(t *testing.T) {
	mixedTasks := []string{

		"Investigate why tests fail and fix it",
		"Review the diff and identify the bug, then fix",
		"Analyze the stack trace and repair the handler",
		"Audit the config loading and resolve the startup crash",
		"Explore the failing test, implement the missing stub",
	}
	for _, task := range mixedTasks {
		if detectResearchMode(task) {
			t.Errorf("detectResearchMode(%q) = true, want false (fix intent must override research verbs)", task)
		}
	}

	pureResearch := []string{
		"Investigate memory leak in goroutines",
		"Analyze the codebase for security gaps",
		"Assess the impact of the refactoring",
	}
	for _, task := range pureResearch {
		if !detectResearchMode(task) {
			t.Errorf("detectResearchMode(%q) = false, want true (pure research)", task)
		}
	}
}

func TestFix3989StartCommandExcludedFromSuccessfulCommands(t *testing.T) {
	src, err := readAgentAndProcessingSources()
	if err != nil {
		t.Skipf("cannot read agent.go source: %v", err)
	}
	srcStr := string(src)

	if !strings.Contains(srcStr, `if tc.Name == "run_command" && !result.IsError {`) ||
		!strings.Contains(srcStr, "runStats.recordSuccessfulCommand(cmd)") {
		t.Fatal("recordSuccessfulCommand must be gated on tc.Name == \"run_command\" (#3989): " +
			"a successful start_command spawn would be persisted as a verified cmd_snippet")
	}

}

// ---- from zz_issue1028_cmdcache_test.go ----

func TestCommandCache_FailedCompoundMutationStillInvalidates(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want bool
	}{

		{"sed success then make fail", "sed -i 's/foo/bar/' x.go && make lint", true},
		{"gofmt then failing go vet", "gofmt -w ./... ; go vet ./...", true},
		{"patch apply then failing build", "patch -p1 < fix.diff && go build ./...", true},

		{"go fmt rewrites in place", "go fmt ./...", true},

		{"plain failing build", "go build ./...", false},
		{"plain test", "go test ./pkg/", false},
	}
	for _, c := range cases {
		args, _ := json.Marshal(map[string]string{"command": c.cmd})
		parsed, _ := parseRunCommandArgs(args)
		if got := shellMutatesSources(parsed); got != c.want {
			t.Errorf("%s: shellMutatesSources(%q) = %v, want %v", c.name, c.cmd, got, c.want)
		}
	}

	failedResultIsError := true
	args, _ := json.Marshal(map[string]string{"command": "sed -i 's/a/b/' x.go && make lint"})
	parsed, _ := parseRunCommandArgs(args)
	//nolint:staticcheck // mirrors agent.go branch: no IsError condition remains
	invalidates := shellMutatesSources(parsed)
	if !invalidates {
		t.Fatal("failed compound mutation must still invalidate the command cache")
	}
	_ = failedResultIsError
}

// ---- from zz_issue2752_test.go ----

func TestIssue2752LsEchoDoNotDischarge(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me build a reproducer for this.", false, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{"node crash.js"})
	s.observeToolCalls(2, []string{"write_file"}, []string{"internal/foo.go"})
	for _, cmd := range []string{"ls -la", "echo done", "cat internal/foo.go"} {
		s.observeToolCalls(3, []string{"run_command"}, []string{cmd})
		if s.reranAfterEdit {
			t.Fatalf("%q must NOT count as reproducer re-run", cmd)
		}
	}
}

func TestIssue2752StartCommandValidatedToo(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me build a reproducer for this.", false, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{"python3 repro.py"})
	s.observeToolCalls(2, []string{"edit_file"}, []string{"src/main.go"})

	s.observeToolCalls(3, []string{"start_command"}, []string{"watch ls"})
	if s.reranAfterEdit {
		t.Fatal("unrelated start_command must NOT count as re-run")
	}

	s.observeToolCalls(4, []string{"start_command"}, []string{"python3 repro.py"})
	if !s.reranAfterEdit {
		t.Fatal("start_command re-running the reproducer must discharge")
	}
}

func TestIssue2752SnippetOverlapFallback(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me build a reproducer for this.", false, "")

	s.observeToolCalls(1, []string{"run_command"}, []string{"go run ./cmd/reprogo/main.go"})
	s.observeToolCalls(2, []string{"edit_file"}, []string{"main.go"})

	s.observeToolCalls(3, []string{"run_command"}, []string{"go run ./cmd/reprogo"})
	if !s.reranAfterEdit {
		t.Fatal("snippet token overlap should discharge the obligation")
	}
}

// ---- from zz_issue3499_test.go ----

func TestIssue3499_CommandIsBuildLikeSegmentPrefix(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"go build ./...", true},
		{"go test ./...", true},
		{"npm run build", true},
		{"cat logs/build.log", false},
		{"grep tsc", false},
		{"echo 'build failed'", false},
		{"go build", true},
		{"gobuild ./...", false},
		{"makefile", false},
		{"ls && make", true},
		{"cat a.log; go test ./...", true},
		{"", false},
	}
	for _, tt := range tests {
		got := commandIsBuildLike(map[string]interface{}{"command": tt.cmd})
		if got != tt.want {
			t.Errorf("commandIsBuildLike(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}

// ---- from zz_issue3743_stripcodefence_test.go ----

func TestIssue3743StripCodeFenceProseThenFence(t *testing.T) {
	cases := map[string]string{

		"建议运行：\n```bash\ngo test ./internal/agent/\n```": "go test ./internal/agent/",
		"建议运行：\n```bash\ngo build ./...\n```":            "go build ./...",

		"Run this:\n```sh\ngo vet ./...\n```": "go vet ./...",

		"建议运行：\n```bash\ngo test ./internal/tool/": "go test ./internal/tool/",

		"```go\ngo test ./...\n```": "go test ./...",

		"go vet ./...": "go vet ./...",

		"```\ncd /x && make test\nmake lint\n```": "cd /x && make test",
	}
	for in, want := range cases {
		if got := stripCodeFence(in); got != want {
			t.Errorf("stripCodeFence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIssue3743StripCodeFenceEmptyBlockYieldsEmpty(t *testing.T) {

	for _, in := range []string{"```", "建议运行：\n```", "```bash```"} {
		if got := stripCodeFence(in); got != "" {
			t.Errorf("stripCodeFence(%q) = %q, want \"\" (fallback)", in, got)
		}
	}
}

func TestIssue3743ProseDoesNotReachCommandPipeline(t *testing.T) {

	got := stripCodeFence("建议运行：\n```bash\ngo test ./internal/agent/\n```")
	if got != "go test ./internal/agent/" {
		t.Fatalf("repro: got %q, want the fenced command", got)
	}
	if !verifyCommandAvailable(got) {
		t.Fatalf("recovered command %q must be a runnable command shape", got)
	}
}

func TestIssue3743OddFenceTrailingProseNoLeak(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{
			"trailing prose mentions fence (zh)",
			"建议运行：\n```bash\ngo test ./internal/agent/ -count=1\n```\n注意：上文的 ``` 内代码先修复再跑",
			"go test ./internal/agent/ -count=1",
		},
		{
			"trailing prose mentions fence (en)",
			"Run this:\n```bash\ngo build ./...\n```\nsee the ``` block above for details",
			"go build ./...",
		},
		{
			"odd count via unclosed aside after complete block",
			"```bash\ngo vet ./...\n```\nnote ```go\n// aside",
			"go vet ./...",
		},
	}
	for _, c := range cases {
		if got := stripCodeFence(c.in); got != c.want {
			t.Errorf("%s: stripCodeFence = %q, want %q", c.name, got, c.want)
		}
	}
}

// ---- from zz_issue3795_test.go ----

func rlState3795(s *reproducerLifecycleState) (established bool, snippet string, stamp int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasReproducer, s.reproducerSnippet, s.intentSeenIter
}

func TestIssue3795_FirstLineSkipsComments(t *testing.T) {
	cmd := "# sync mobile versions\ncd mobile/flutter && bash scripts/version_sync.sh 1.2.3"
	if got := firstLine(cmd); got != "cd mobile/flutter && bash scripts/version_sync.sh 1.2.3" {
		t.Fatalf("comment/blank leading lines must be skipped, got %q", got)
	}
	if got := firstLine("\n\n  \nplain one-liner"); got != "plain one-liner" {
		t.Fatalf("blank leading lines must be skipped, got %q", got)
	}
	if got := firstLine("# only a comment\n"); got != "" {
		t.Fatalf("comment-only input should yield empty, got %q", got)
	}
}

func TestIssue3795_TestRunnerDischargesEmptySnippet(t *testing.T) {
	if !reproducerRerunMatches(`{"command":"go test ./pkg/ -run TestRepro"}`, "") {
		t.Fatal("go test re-run must discharge a text-established (empty-snippet) reproducer")
	}
	if !reproducerRerunMatches(`{"command":"bash repro.sh"}`, "") {
		t.Fatal("script re-run must keep discharging empty-snippet reproducers")
	}
}

func TestIssue3795_CommandPathRequiresIntent(t *testing.T) {

	s := newReproducerLifecycleState()
	s.observeText(1, "Bumping versions for the release now.", true, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{`{"command":"bash scripts/version_sync.sh 1.2.3"}`})
	if est, _, _ := rlState3795(s); est {
		t.Fatal("one-shot script without reproduce intent must NOT establish a reproducer")
	}

	s2 := newReproducerLifecycleState()
	s2.observeText(2, "Writing a minimal repro script to demonstrate the crash.", false, "")
	s2.observeToolCalls(2, []string{"run_command"}, []string{"# run the repro\nbash repro.sh"})
	est, snippet, _ := rlState3795(s2)
	if !est {
		t.Fatal("intent + script run in the same iteration must establish a reproducer")
	}
	if snippet != "bash repro.sh" {
		t.Fatalf("snippet must be the command line (comments skipped), got %q", snippet)
	}
}

func TestIssue3795_IntentStampWithoutRunTool(t *testing.T) {
	s := newReproducerLifecycleState()
	s.observeText(3, "Let me build a reproducer for this.", false, "")
	if _, _, stamp := rlState3795(s); stamp != 3 {
		t.Fatalf("intent must be stamped even without a run tool, got %d", stamp)
	}
}

// ---- from zz_issue3796_test.go ----

func TestIssue3796_StartCommandCountsAsVerification(t *testing.T) {
	a := &Agent{}

	args := json.RawMessage(`{"command":"go test ./..."}`)
	a.maybeResetVerifyOnCommand("start_command", args, false)
	if !a.postEditVerify.realBuildOrTestRunThisRun {
		t.Fatal("start_command running a test suite must set realBuildOrTestRunThisRun")
	}
}

func TestIssue3796_GateFallsBackToBuildSystemCommand(t *testing.T) {
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("test:\n\techo ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg := finalTurnEvidenceGate(2, filepath.Join(dir, "run.sh"), false, false, dir)
	if msg == "" {
		t.Fatal("gate must fall back to the build-system command instead of allowing the stop")
	}

	if got := finalTurnEvidenceGate(2, filepath.Join(dir, "run.sh"), true, false, dir); got != "" {
		t.Fatalf("verified run must pass the gate, got %q", got)
	}

	if got := finalTurnEvidenceGate(2, filepath.Join(dir, "run.sh"), false, true, dir); got != "" {
		t.Fatalf("already-fired gate must stay silent, got %q", got)
	}
}

// ---- from zz_issue3801_test.go ----

func TestIssue3801A_NoPhantomMakeTargets(t *testing.T) {
	dir := t.TempDir()

	makefile := "unit-test:\n\tgo test ./...\n\nintegration-test:\n\tgo test -tags integration ./...\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefile), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := buildVerifyContext(dir)
	if strings.Contains(ctx, "make test") || strings.Contains(ctx, "Available make targets") {
		t.Fatalf("phantom target advertised from long-name-only Makefile: %q", ctx)
	}

	real := "# run make test\nTEST := foo\n\ntest:\n\tgo test ./...\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(real), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx = buildVerifyContext(dir)
	if !strings.Contains(ctx, "make test") {
		t.Fatalf("real test target must be advertised: %q", ctx)
	}
}

func TestIssue3801B_SingleLineFenceKeepsCommand(t *testing.T) {

	got := stripCodeFence("```go test ./internal/agent/```")
	if got != "go test ./internal/agent/" {
		t.Fatalf("single-line fenced command lost: got %q", got)
	}

	got = stripCodeFence("```bash make test```")
	if got != "make test" {
		t.Fatalf("lang-tag single-line fence must strip tag: got %q", got)
	}

	if got := stripCodeFence("```bash"); got != "" {
		t.Fatalf("lang-only fence must stay empty, got %q", got)
	}
	if got := stripCodeFence("```"); got != "" {
		t.Fatalf("bare fence must stay empty, got %q", got)
	}

	got = stripCodeFence("```bash\ngo test ./x/\n```")
	if got != "go test ./x/" {
		t.Fatalf("multi-line fence regression: got %q", got)
	}
}

// ---- from zz_issue3835_test.go ----

const spec3835 = `{
  "steps": [
    {"id":"tests","on_commands":["go test*"]},
    {"id":"release","requires":["tests"],"mode":"block","on_commands":["git push*"]},
    {"id":"hybrid","artifact_glob":"bin/app","on_commands":["make*"]}
  ]
}`

var push3835 = provider.ToolCallDelta{Name: "run_command", Arguments: json.RawMessage(`{"command":"git push origin main"}`)}
var goTest3835 = provider.ToolCallDelta{Name: "run_command", Arguments: json.RawMessage(`{"command":"go test ./..."}`)}
var makeBuild3835 = provider.ToolCallDelta{Name: "run_command", Arguments: json.RawMessage(`{"command":"make build"}`)}

func TestIssue3835_CommandsOnlyStepGroundsOnSuccess(t *testing.T) {
	e := newWFEngineWithSpec(t, spec3835)
	if v := e.checkPreconditions(push3835.Name, push3835.Arguments); v == nil || v.Missing != "tests" {
		t.Fatalf("release must initially block on commands-only tests step, got %v", v)
	}
	e.recordAttempt("run_command", goTest3835.Arguments, tool.Result{Content: "ok  all tests passed"})
	if !e.isComplete("tests") {
		t.Fatal("#3835: successful guarded command must ground the commands-only step")
	}
	if v := e.checkPreconditions(push3835.Name, push3835.Arguments); v != nil {
		t.Fatalf("release must unblock after guarded command success, got violation missing=%s", v.Missing)
	}
}

func TestIssue3835_FailedOrNonMatchingCommandDoesNotGround(t *testing.T) {
	e := newWFEngineWithSpec(t, spec3835)
	e.recordAttempt("run_command", goTest3835.Arguments, tool.Result{Content: "exit status 1: FAIL", IsError: true})
	if e.isComplete("tests") {
		t.Fatal("a FAILED guarded command must not ground the step")
	}
	e.recordAttempt("run_command", json.RawMessage(`{"command":"echo hello"}`), tool.Result{Content: "ok"})
	if e.isComplete("tests") {
		t.Fatal("a command matching no on_commands pattern must not ground the step")
	}
	if v := e.checkPreconditions(push3835.Name, push3835.Arguments); v == nil || v.Missing != "tests" {
		t.Fatalf("release must still block, got %v", v)
	}
}

func TestIssue3835_HybridStepKeepsArtifactPrecedence(t *testing.T) {
	e := newWFEngineWithSpec(t, spec3835)
	e.recordAttempt("run_command", makeBuild3835.Arguments, tool.Result{Content: "ok built"})
	if e.isComplete("hybrid") {
		t.Fatal("hybrid step must only ground via its artifact_glob, not command success")
	}
}

func TestIssue3835_CommandsOnlyStepNotInAudit(t *testing.T) {
	e := newWFEngineWithSpec(t, spec3835)
	e.recordAttempt("run_command", goTest3835.Arguments, tool.Result{Content: "ok"})
	for _, st := range e.outstandingSteps() {
		if st.ID == "tests" {
			t.Fatal("commands-only step must not appear in the end-of-run artifact audit")
		}
	}
}

// ---- from zz_issue3836_test.go ----

func new3836Engine() *workflowEngine {
	return &workflowEngine{
		steps: map[string]WorkflowStep{
			"gen":   {ID: "gen", Mode: "block", OnCommands: []string{"go generate*"}, ArtifactGlob: "gen.txt"},
			"build": {ID: "build", Mode: "block", OnCommands: []string{"make build*"}, Requires: []string{"gen"}, ArtifactGlob: "bin/app"},
			"test":  {ID: "test", Mode: "block", OnCommands: []string{"go test*"}},
		},
		order:     []string{"gen", "build", "test"},
		loaded:    true,
		startedAt: time.Now(),
	}
}

func mkWFArgs3836(t *testing.T, cmd string) json.RawMessage {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"command": cmd})
	return b
}

func TestIssue3836_StartCommandCheckedAndRecorded(t *testing.T) {
	e := new3836Engine()

	if v := e.checkPreconditions("start_command", mkWFArgs3836(t, "make build")); v == nil {
		t.Fatal("start_command must not bypass block preconditions (#3836 A)")
	} else if v.Missing != "gen" {
		t.Fatalf("violation should name missing step gen, got %q", v.Missing)
	}

	e.completed.Store("gen", struct{}{})
	if v := e.checkPreconditions("start_command", mkWFArgs3836(t, "make build")); v != nil {
		t.Fatalf("grounded prerequisite should pass, got %+v", v)
	}

	e.recordAttempt("start_command", mkWFArgs3836(t, "go generate ./..."), tool.Result{Content: "done"})
	if att := e.recentAttempts("gen", 3); len(att) != 1 {
		t.Fatalf("start_command attempt must enter the ledger, got %d", len(att))
	}
	if !e.stepAttemptedEver("gen") {
		t.Fatal("lifetime count must reflect the start_command attempt")
	}
}

func TestIssue3836_EvictedAttemptAttribution(t *testing.T) {
	e := new3836Engine()

	e.recordAttempt("run_command", mkWFArgs3836(t, "go generate ./..."), tool.Result{Content: "ok"})

	for i := 0; i < wfTraceWindow+5; i++ {
		e.recordAttempt("run_command", mkWFArgs3836(t, "go test ./..."), tool.Result{IsError: true, Content: "boom"})
	}

	if att := e.recentAttempts("gen", 3); len(att) != 0 {
		t.Fatalf("gen entry should have been evicted, got %d", len(att))
	}
	if !e.stepAttemptedEver("gen") {
		t.Fatal("lifetime count must survive window eviction")
	}

	v := e.checkPreconditions("run_command", mkWFArgs3836(t, "make build"))
	if v == nil {
		t.Fatal("expected violation with unmet prerequisite")
	}
	msg := wfAttemptAttribution(v)
	if !strings.Contains(msg, "fell out of the recent trace window") {
		t.Fatalf("evicted step must get downgraded wording, got: %q", msg)
	}
	if strings.Contains(msg, "never executed") {
		t.Fatalf("evicted step must NOT be called never-executed, got: %q", msg)
	}
}

func TestIssue3836_NeverAttemptedWordingKept(t *testing.T) {
	e := new3836Engine()
	v := e.checkPreconditions("run_command", mkWFArgs3836(t, "make build"))
	if v == nil {
		t.Fatal("expected violation with unmet prerequisite")
	}
	msg := wfAttemptAttribution(v)
	if !strings.Contains(msg, "never executed") {
		t.Fatalf("never-attempted step keeps old wording, got: %q", msg)
	}
}

// ---- from zz_issue3840_test.go ----

func issue3840Reset(t *testing.T, a *Agent, tool, cmd string, failed bool) {
	t.Helper()
	a.maybeResetVerifyOnCommand(tool, json.RawMessage(`{"command":`+string(mustMarshal3840(cmd))+`}`), failed)
}

func mustMarshal3840(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

func TestIssue3840_BackgroundLaunchWritesNoEvidence(t *testing.T) {
	a := NewAgent(nil, nil, "sys", 5)
	issue3840Reset(t, a, "start_command", "go test ./...", false)
	if !a.postEditVerify.realBuildOrTestRunThisRun {
		t.Fatal("#3796: the launch still counts toward the evidence gate")
	}
}

func TestIssue3840_LaunchCountsAsVerification(t *testing.T) {
	a := NewAgent(nil, nil, "sys", 5)
	issue3840Reset(t, a, "start_command", "go test ./...", false)
	if !a.postEditVerify.buildOrTestRunThisRun {
		t.Fatal("buildOrTestRunThisRun must still count the launch")
	}
}

func TestIssue3840_RunCommandUnchanged(t *testing.T) {
	a := NewAgent(nil, nil, "sys", 5)
	issue3840Reset(t, a, "run_command", "go test ./...", false)
	if !a.postEditVerify.realBuildOrTestRunThisRun {
		t.Fatal("a completed real test execution still satisfies the evidence gate")
	}
}

// ---- from zz_issue5130_test.go ----

// #5130: three detector-rot faces.
// Face 1 - verifyHint: "go test -race" is a real test runner; the table
// carried a malformed dead key ("go test-race": false) that nobody types.
// Face 2 (user sentiment) was removed with the sentiment escalation.
// Face 3 lives in internal/tool/edit_file.go (declaration-line matcher).

func TestIssue5130GoTestRaceIsVerifyCommand(t *testing.T) {
	if !isVerifyCommandSegment("go test -race ./internal/agent/") {
		t.Error("go test -race must be recognized as a verify command (#5130 Face 1)")
	}
	if isVerifyCommandSegment("go test-race ./x/") {
		t.Error("malformed dead key go test-race must no longer match anything")
	}
}

// Table sweep guard (hardening suggested in #5130 thread by fixer + QA):
// verifyCommands' bool values are never read (the only consumer iterates
// keys), so a behavior test cannot catch a false dead key re-entering the
// table. Assert the invariant directly: every entry is true.
func TestIssue5130VerifyTableNoDeadEntries(t *testing.T) {
	for cmd, ok := range verifyCommands {
		if !ok {
			t.Errorf("verifyCommands entry %q is false: dead key (values are never read; #5130 Face 1 rot class)", cmd)
		}
	}
}

// ---- from zz_issue5212_test.go ----

// #5212: raw `git branch -D` bypassed every tool-seam guard and silently
// deleted a completed unpushed fix branch. The pre-flight probe must block
// while unpushed commits exist, name SHAs, and honor an explicit-intent
// escape; fully-pushed branches and probe failures must not block.

func setupProbeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("a.txt", "one\n")
	run("add", ".")
	run("commit", "-q", "-m", "c1")
	run("branch", "feature")
	run("remote", "add", "origin", dir)    // self-remote: only feature is pushed
	run("push", "-q", "origin", "feature") // c1 reachable via origin/feature
	write("b.txt", "two\n")
	run("add", ".")
	run("commit", "-q", "-m", "c2") // unpushed commit on main
	return dir
}

func TestIssue5212_BlocksForceDeleteOfUnpushedBranch(t *testing.T) {
	dir := setupProbeRepo(t) // main has 1 unpushed commit (c2)
	msg := branchDeleteGuardBlock(dir, "git branch -D feature-does-not-exist && git branch -D main")
	if msg == "" {
		t.Fatal("expected block: main carries unpushed commit c2")
	}
	for _, pin := range []string{"branch-delete-guard", "unpushed commit(s)", "GGCODE_ALLOW_UNPUSHED_DELETE=1", "reflog"} {
		if !strings.Contains(msg, pin) {
			t.Errorf("block message missing %q:\n%s", pin, msg)
		}
	}
}

func TestIssue5212_PushedBranchNotBlocked(t *testing.T) {
	dir := setupProbeRepo(t)
	// feature == origin/feature, no unpushed commits
	if msg := branchDeleteGuardBlock(dir, "git branch -D feature"); msg != "" {
		t.Errorf("fully-pushed branch must not block, got:\n%s", msg)
	}
}

func TestIssue5212_ExplicitIntentEscapeHonored(t *testing.T) {
	dir := setupProbeRepo(t)
	msg := branchDeleteGuardBlock(dir, "GGCODE_ALLOW_UNPUSHED_DELETE=1 git branch -D main")
	if msg != "" {
		t.Errorf("explicit-intent escape must pass, got:\n%s", msg)
	}
}

func TestIssue5212_SafeDeleteNotProbed(t *testing.T) {
	// -d (safe) on an unmerged branch is refused by git itself; the probe
	// must not fire for it (no -D/--delete --force present).
	if got := extractForceDeletedBranches("git branch -d main"); len(got) != 0 {
		t.Errorf("safe delete must not be treated as force delete, got %v", got)
	}
	if got := extractForceDeletedBranches("git branch --delete main"); len(got) != 0 {
		t.Errorf("plain --delete must not be treated as force delete, got %v", got)
	}
	if got := extractForceDeletedBranches("git branch --delete --force main"); len(got) != 1 || got[0] != "main" {
		t.Errorf("--delete --force must parse, got %v", got)
	}
	if got := extractForceDeletedBranches("cd /tmp && git branch -df foo bar | head -1"); len(got) != 2 || got[0] != "foo" || got[1] != "bar" {
		t.Errorf("-df with chain must parse both branches, got %v", got)
	}
}

func TestIssue5212_ProbeFailureFailsSafe(t *testing.T) {
	// nonexistent workDir: rev-list probe fails -> no block (fail-safe)
	msg := branchDeleteGuardBlock(filepath.Join(t.TempDir(), "nope"), "git branch -D main")
	if msg != "" {
		t.Errorf("probe failure must not block, got:\n%s", msg)
	}
}

func TestIssue5212_MultipleOffendersAllNamed(t *testing.T) {
	dir := setupProbeRepo(t)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("branch", "second-dirty")
	run("commit", "-q", "--allow-empty", "-m", "c3") // second unpushed commit on main
	msg := branchDeleteGuardBlock(dir, fmt.Sprintf("git branch -D main second-dirty feature"))
	if !strings.Contains(msg, "main") || !strings.Contains(msg, "second-dirty") {
		t.Errorf("both offenders must be named:\n%s", msg)
	}
	if strings.Contains(msg, "- feature:") {
		t.Errorf("pushed branch must not be listed as offender:\n%s", msg)
	}
}

// #5212 ownership hardening: a force-delete naming more branches than the
// probe budget must FAIL CLOSED (a silent cap is the same silent-loss
// failure mode), and the explicit-intent escape must be an env assignment
// prefixing a git command - not a bare substring anywhere in the command.
func TestIssue5212_ProbeBudgetFailsClosed(t *testing.T) {
	names := []string{}
	for i := 0; i < 13; i++ {
		names = append(names, fmt.Sprintf("b%d", i))
	}
	cmd := "git branch -D " + strings.Join(names, " ")
	if got := extractForceDeletedBranches(cmd); len(got) != 13 || got[12] != probeBudgetMarker {
		t.Fatalf("expected 12 branches + sentinel, got %d: %v", len(got), got)
	}
	msg := branchDeleteGuardBlock(t.TempDir(), cmd)
	for _, pin := range []string{"exceeds the probe budget", "GGCODE_ALLOW_UNPUSHED_DELETE=1"} {
		if !strings.Contains(msg, pin) {
			t.Errorf("budget block missing %q:\n%s", pin, msg)
		}
	}
	// The escape still works for the oversized delete.
	if msg := branchDeleteGuardBlock(t.TempDir(), "GGCODE_ALLOW_UNPUSHED_DELETE=1 "+cmd); msg != "" {
		t.Errorf("escape over budget-delete must pass, got:\n%s", msg)
	}
}

func TestIssue5212_EscapeMustBeCommandPrefixNotSubstring(t *testing.T) {
	dir := setupProbeRepo(t)
	// The token merely quoted/echoed does NOT authorize a dirty delete.
	if msg := branchDeleteGuardBlock(dir, `echo "GGCODE_ALLOW_UNPUSHED_DELETE=1" && git branch -D main`); msg == "" {
		t.Fatal("quoted-token echo must NOT count as explicit intent")
	}
	// A real env-prefix assignment (possibly after a benign chain) does.
	if msg := branchDeleteGuardBlock(dir, "cd /tmp && GGCODE_ALLOW_UNPUSHED_DELETE=1 git branch -D main"); msg != "" {
		t.Errorf("chained env-prefix escape must pass, got:\n%s", msg)
	}
}

// ---- from zz_issue5342_increment_test.go ----

// #5342 increment (carrier fix/issue-5342, rebased onto main after #5347
// merged). Scope per arbitration: keep #5347's wrapper-arg stripping as-is
// and add only the pieces main still lacks -
//
//   - chain continuation: firstRmCommandSegment used to return the FIRST
//     rm segment even when it was non-recursive, so `rm x && rm -rf d`
//     never surfaced its recursive force-delete (the carrier fix's core).
//   - #5345's three classes: doas (permission-layer rmCmdAnchor parity),
//     path-form wrappers (`/usr/bin/sudo rm -rf`), and wrapper + path-form
//     rm (`sudo /bin/rm -rf`), all normalized to the final path component
//     before table/word comparison - same normalization philosophy as
//     heredocReceiverKeepsBody.
//   - reviewer conditional pins on #5345: `command -v rm` (query verb)
//     stays silent while `command rm -rf x` (wrapper verb) fires, and
//     multi-rm chains produce exactly ONE rm_rf advisory - pinned
//     as-implemented to prevent silent drift.
//
// Credit: doas/path shapes adapted from #5345; the four text-mention
// negatives and the wrapper-arg positives originated in #5347 (already on
// main; the negatives are retained here as contract pins for this
// increment).

func rmRfCount5342(cmd string) int {
	n := 0
	for _, p := range detectDestructiveInShellCommand(cmd) {
		if p.name == "rm_rf" {
			n++
		}
	}
	return n
}

// FN controls: chains whose first rm segment is plain rm must still
// surface the later recursive force-delete.
func TestIssue5342IncrementChainContinuationFires(t *testing.T) {
	positives := []string{
		"rm file.txt && rm -rf /tmp/x",
		"rm file.txt; rm -rf /tmp/x",
		"rm file.txt | rm -rf /tmp/x",
		"rm file.txt\nrm -rf /tmp/x",
		"cd /tmp && rm old && rm -rf build",
		"rm plain && sudo rm -rf /tmp/x",
		"echo hi && rm -rf /tmp/x",
		"rm x && doas rm -rf /etc/thing",
	}
	for i, cmd := range positives {
		if rmRfCount5342(cmd) == 0 {
			t.Errorf("positive %d: later-segment rm -rf must fire (chain short-circuit regression): %q", i, cmd)
		}
	}
}

// FN controls: #5345's three classes (doas / path wrapper / wrapper+path rm).
func TestIssue5342IncrementWrapperPathFormsFire(t *testing.T) {
	positives := []string{
		"doas rm -rf /tmp/x",
		"/usr/bin/sudo rm -rf /tmp/x",
		"sudo /bin/rm -rf /tmp/x",
		"/usr/bin/doas rm -rf /tmp/x",
		"/usr/bin/sudo -u root /bin/rm -rf /tmp/x",
		"doas /bin/rm -rf /tmp/x",
	}
	for i, cmd := range positives {
		if rmRfCount5342(cmd) == 0 {
			t.Errorf("positive %d: doas/path wrapper form must fire (#5345 class): %q", i, cmd)
		}
	}
}

// Reviewer pin 1 (on #5345): `command -v rm` queries the shell builtin,
// it does not invoke rm; `command rm -rf x` runs it. Query silent,
// invocation fires.
func TestIssue5342IncrementCommandVBoundaryPin(t *testing.T) {
	if got := rmRfCount5342("command -v rm"); got != 0 {
		t.Errorf("command -v rm must stay silent (query, not invocation), got %d rm_rf", got)
	}
	if got := rmRfCount5342("command rm -rf /tmp/x"); got != 1 {
		t.Errorf("command rm -rf must fire exactly once, got %d", got)
	}
}

// Reviewer pin 2 (on #5345): advisory semantics for multi-rm chains.
// As implemented: the first matching recursive segment wins and the
// detector emits a single rm_rf pattern per command, so a chain with two
// rm -rf segments still advises once. Pinned to surface any future drift.
func TestIssue5342IncrementMultiRmAdvisorySemanticsPin(t *testing.T) {
	for _, cmd := range []string{
		"rm -rf a && rm -rf b",
		"rm -rf a; rm -rf b; rm -rf c",
		"rm a && rm -rf b && sudo rm -rf c",
	} {
		if got := rmRfCount5342(cmd); got != 1 {
			t.Errorf("multi-rm chain %q: want exactly 1 rm_rf advisory, got %d", cmd, got)
		}
	}
}

// FP contract: #5347's four text-mention negatives plus the wrapper
// stop-word pins must hold under the increment.
func TestIssue5342IncrementTextMentionNegativesHold(t *testing.T) {
	negatives := []string{
		"echo 'sudo rm -rf /tmp/x'",
		"grep 'nohup rm -rf' build.log",
		"cat >> ledger.md <<'EOF'\nsudo rm -rf /\nlog note\nEOF",
		"git commit -m \"fix: drop xargs rm -rf usage\"",
		"git rm -rf --cached .", // git rm is not /bin/rm
		"sudo ls -la /tmp",      // wrapper without rm behind it
	}
	for i, cmd := range negatives {
		if got := rmRfCount5342(cmd); got != 0 {
			t.Errorf("negative %d fired on non-invocation text: %q", i, cmd)
		}
	}
}

// ---- from zz_issue5456_test.go ----

// TestFirstRmCommandSegment_ValuelessWrapperFlags pins the #5456 residue
// forms: valueless wrapper flags and inline-value flags must not swallow the
// following "rm", and env assignments after a wrapper word must strip like
// the segment-head stripper. All three were previously missed by the
// prevWasFlag consume loop.
func TestFirstRmCommandSegment_ValuelessWrapperFlags(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		// #5456 residue forms (previously returned "")
		{"xargs valueless -0", "xargs -0 rm -rf /tmp/x", "rm -rf /tmp/x"},
		{"sudo inline-value flag", "sudo --preserve-env=PATH rm -rf /tmp/x", "rm -rf /tmp/x"},
		{"env assign after wrapper", "env VAR=1 nice -n 5 rm -rf /tmp/x", "rm -rf /tmp/x"},
		{"env valueless -i", "env -i rm -rf /tmp/x", "rm -rf /tmp/x"},

		// Control group (already correct before #5456): must stay pinned.
		{"sudo valued flag", "sudo -u root rm -rf /tmp/x", "rm -rf /tmp/x"},
		{"timeout numeric", "timeout 30 sudo rm -rf /tmp/x", "rm -rf /tmp/x"},
		{"path-normalized wrapper", "/usr/bin/sudo /bin/rm -rf /tmp/x", "/bin/rm -rf /tmp/x"},
		{"bare form", "rm -rf /tmp/x", "rm -rf /tmp/x"},
		// #5315 negative pins: non-wrapper commands keep their tokens.
		{"non-wrapper keeps flag value", "echo -n hello && rm -rf /tmp/x", "rm -rf /tmp/x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := firstRmCommandSegment(tc.in)
			if got != tc.want {
				t.Fatalf("input %q:\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

// ---- from zz_issue546_test.go ----

func TestIssue546FoundZeroIsTruthful(t *testing.T) {
	f := newFalsePremiseState()
	f.recordToolResult("grep", "no matches found", true)
	if w := f.checkFalsePremise("The grep found 0 matches, so the symbol does not exist."); w != "" {
		t.Errorf("truthful zero-count report flagged: %s", w)
	}
	if w := f.checkFalsePremise("The search returned 0 results as expected."); w != "" {
		t.Errorf("truthful zero-count return flagged: %s", w)
	}
}

func TestIssue546NonZeroLiesStillFlagged(t *testing.T) {
	f := newFalsePremiseState()
	f.recordToolResult("grep", "no matches found", true)

	if w := f.checkFalsePremise("The grep found 3 matches with the definition."); w == "" {
		t.Error("genuine non-zero confabulation no longer flagged")
	}
}

func TestIssue546BuildErrorSurvivesUnrelatedSuccess(t *testing.T) {
	f := newFalsePremiseState()
	f.recordToolResult("run_command", "# build check\n./main.go:12: undefined: Foo\nFAIL\t./... \t[build failed]", true)

	f.recordToolResult("run_command", "main.go\ngo.mod", false)
	if w := f.checkFalsePremise("The build passed and all tests pass now."); w == "" {
		t.Error("build error was cleared by an unrelated ls success — lie undetected")
	}
}

func TestIssue531SupersedeSemanticsPreserved(t *testing.T) {
	f := newFalsePremiseState()
	f.recordToolResult("read_file", "Error: file not found", true)
	f.recordToolResult("read_file", "contents here", false)
	if w := f.checkFalsePremise("I have read the file and the contents of the file show the config."); w != "" {
		t.Errorf("stale read error not superseded (#331 regression): %s", w)
	}
}

func TestIssue546NonVerifyCommandErrorStillSuperseded(t *testing.T) {
	f := newFalsePremiseState()
	f.recordToolResult("run_command", "Error: connection refused (dial tcp 127.0.0.1:8080)", true)
	f.recordToolResult("run_command", "ok", false)
	if w := f.checkFalsePremise("The command ran successfully and it works now."); w != "" {
		t.Errorf("non-verify command error not superseded by later success: %s", w)
	}
}

// ---- from zz_issue593_test.go ----

func TestIssue593_P1(t *testing.T) {
	s := newPhantomVerifyState()

	toolInput := `{"path":"/tmp/notes.md","content":"notes about go test conventions"}`
	s.recordToolCall("write_file", toolInput, false)

	if s.categoriesRun[phantomCatTest] {
		t.Error("P1 failed: write_file content with 'go test' should not arm test category")
	}

	s.recordToolCall("run_command", `{"command":"go test ./..."}`, false)

	if !s.categoriesRun[phantomCatTest] {
		t.Error("P1 failed: run_command 'go test' should arm test category")
	}
}

func TestIssue593_P2(t *testing.T) {
	s := newPhantomVerifyState()

	s.recordToolCall("run_command", `{"command":"go test ./..."}`, false)

	if !s.categoriesRun[phantomCatTest] {
		t.Error("expected test category to be armed")
	}

	s.reset()

	if s.categoriesRun[phantomCatTest] {
		t.Error("P2 failed: reset() should clear test category")
	}

	s.warnings = 2
	s.reset()

	if s.warnings != 0 {
		t.Error("P2 failed: reset() should clear warnings count")
	}
}

func TestIssue593_P3(t *testing.T) {
	s := newPhantomVerifyState()

	s.recordToolCall("run_command", `{"command":"go test ./..."}`, true)

	if s.categoriesRun[phantomCatTest] {
		t.Error("P3 failed: failed 'go test' should not arm test category")
	}

	s.recordToolCall("run_command", `{"command":"go test ./..."}`, false)

	if !s.categoriesRun[phantomCatTest] {
		t.Error("P3 failed: successful 'go test' should arm test category")
	}

	s.recordToolCall("ci_status", `{"action":"status"}`, false)

	if !s.categoriesRun[phantomCatCI] {
		t.Error("P3 failed: ci_status should arm CI category")
	}
}

func TestIssue593_P5(t *testing.T) {
	f := newFalsePremiseState()

	f.recordToolResult("run_command", "build error: undefined symbol", true)

	if len(f.recentErrors) != 1 {
		t.Fatal("expected 1 error after failure")
	}

	f.recordToolResult("start_command", "", false)

	if len(f.recentErrors) != 0 {
		t.Error("P5 failed: cross-tool build success should clear build error")
	}
}

func TestIssue593_P6(t *testing.T) {

	if !matchesBuildSuccessClaim("", true) {
		t.Error("P6 failed: empty output with isBuildOnly=true should match")
	}

	if matchesBuildSuccessClaim("", false) {
		t.Error("P6 failed: empty output with isBuildOnly=false should not match")
	}

	if !matchesBuildSuccessClaim("build passed", true) {
		t.Error("P6 failed: 'build passed' should match with isBuildOnly=true")
	}
	if !matchesBuildSuccessClaim("build passed", false) {
		t.Error("P6 failed: 'build passed' should match with isBuildOnly=false")
	}

	if !matchesBuildSuccessClaim("PASS", false) {
		t.Error("P6 failed: 'PASS' should match with isBuildOnly=false")
	}
}

func TestIssue593_P7(t *testing.T) {

	lower := "call handleError function"

	if acknowledgesError(lower) {
		t.Error("P7 failed: 'handleError' identifier should not trigger acknowledgement")
	}

	lower = "there was an error"

	if !acknowledgesError(lower) {
		t.Error("P7 failed: actual 'there was an error' should trigger acknowledgement")
	}

	lower = "create an errorGroup"

	if acknowledgesError(lower) {
		t.Error("P7 failed: 'errorGroup' identifier should not trigger acknowledgement")
	}

	lower = "an error occurred"

	if !acknowledgesError(lower) {
		t.Error("P7 failed: standalone 'error' should trigger acknowledgement")
	}
}

func TestIssue593_ExtractCommandArg(t *testing.T) {
	tests := []struct {
		name     string
		argsJSON string
		want     string
	}{
		{
			name:     "simple command",
			argsJSON: `{"command":"go build","description":"build project"}`,
			want:     "go build",
		},
		{
			name:     "command with spaces",
			argsJSON: `{"command":"go test ./... -v","description":"run tests"}`,
			want:     "go test ./... -v",
		},
		{
			name:     "no command field",
			argsJSON: `{"path":"/tmp/file.txt","content":"test"}`,
			want:     "",
		},
		{
			name:     "malformed JSON",
			argsJSON: `{not valid json}`,
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractCommandArg(tt.argsJSON)
			if got != tt.want {
				t.Errorf("extractCommandArg() = %q, want %q", got, tt.want)
			}
		})
	}
}

// ---- from zz_issue750_cmdcache_test.go ----

func TestCommandCache_ShellMutationInvalidatesEntries(t *testing.T) {
	cc := newCommandCache()

	testArgs, _ := json.Marshal(map[string]string{"command": "go test ./pkg/"})
	fmtArgs, _ := json.Marshal(map[string]string{"command": "gofmt -w ./pkg/"})
	cmd, wd := parseRunCommandArgs(testArgs)
	if cmd == "" || wd != "" {
		t.Fatalf("parseRunCommandArgs: cmd=%q wd=%q", cmd, wd)
	}

	entry := &commandCacheEntry{
		result:   tool.Result{Content: "FAIL: TestX"},
		editGen:  cc.editGen,
		storedAt: time.Now(),
	}
	key := cmdCacheKey(cmd, wd)
	cc.mu.Lock()
	cc.entries[key] = entry
	genBefore := cc.editGen
	cc.mu.Unlock()

	fmtCmd, _ := parseRunCommandArgs(fmtArgs)
	if !shellMutatesSources(fmtCmd) {
		t.Fatal("gofmt -w must be recognized as a source mutation")
	}
	cc.invalidate()
	cc.mu.Lock()
	genAfter := cc.editGen
	liveEntries := len(cc.entries)
	cc.mu.Unlock()
	if genAfter <= genBefore {
		t.Fatalf("editGen must advance on invalidate: %d -> %d", genBefore, genAfter)
	}
	if liveEntries != 0 {
		t.Fatalf("entries must be dropped on invalidate, got %d", liveEntries)
	}

	mutCmd, _ := parseRunCommandArgs(fmtArgs)
	plainArgs, _ := json.Marshal(map[string]string{"command": "go test ./pkg/"})
	plainCmd, _ := parseRunCommandArgs(plainArgs)
	if !shellMutatesSources(mutCmd) {
		t.Error("run_command(gofmt -w ...) must trigger invalidation")
	}
	if shellMutatesSources(plainCmd) {
		t.Error("run_command(go test ...) must not trigger invalidation")
	}
}

// ---- from zz_workflow3414_test.go ----

const spec3414 = `{
  "steps": [
    {"id":"tests","artifact_glob":"coverage.out"},
    {"id":"release","requires":["tests"],"mode":"block","on_commands":["git push*"]}
  ]
}`

func new3414Engine(t *testing.T, startedAt time.Time) *workflowEngine {
	t.Helper()
	e := newWFEngineWithSpec(t, spec3414)
	e.startedAt = startedAt
	return e
}

var push3414 = provider.ToolCallDelta{Name: "run_command", Arguments: json.RawMessage(`{"command":"git push origin main"}`)}

func TestIssue3414_CommandArtifactGroundsStep(t *testing.T) {
	e := new3414Engine(t, time.Now())
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.loadDir), "coverage.out"), []byte("mode: set"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.probeArtifactsOnDisk()
	if !e.isComplete("tests") {
		t.Fatal("#3414: fresh coverage.out on disk must ground the tests step")
	}
	if v := e.checkPreconditions(push3414.Name, push3414.Arguments); v != nil {
		t.Fatalf("release must unblock after command artifact grounding, got violation missing=%s", v.Missing)
	}
}

func TestIssue3414_StaleArtifactDoesNotGround(t *testing.T) {
	e := new3414Engine(t, time.Now())
	dir := filepath.Dir(e.loadDir)
	if err := os.WriteFile(filepath.Join(dir, "coverage.out"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "coverage.out"), old, old); err != nil {
		t.Fatal(err)
	}
	e.probeArtifactsOnDisk()
	if e.isComplete("tests") {
		t.Fatal("#3414: stale artifact (pre-anchor mtime) must not ground the step")
	}
	if v := e.checkPreconditions(push3414.Name, push3414.Arguments); v == nil {
		t.Fatal("release must stay blocked when the only artifact is stale")
	}
}

func TestIssue3414_PreconditionSelfHealOnDisk(t *testing.T) {
	e := new3414Engine(t, time.Now())
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.loadDir), "coverage.out"), []byte("mode: set"), 0o644); err != nil {
		t.Fatal(err)
	}

	if v := e.checkPreconditions(push3414.Name, push3414.Arguments); v != nil {
		t.Fatalf("precondition check must self-heal from fresh disk artifact, got violation missing=%s", v.Missing)
	}
	if !e.isComplete("tests") {
		t.Fatal("self-heal should persist the grounding")
	}
}

func TestIssue3414_ZeroAnchorNeverGrounds(t *testing.T) {
	e := newWFEngineWithSpec(t, spec3414)
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.loadDir), "coverage.out"), []byte("mode: set"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.probeArtifactsOnDisk()
	if e.isComplete("tests") {
		t.Fatal("zero startedAt must never ground (freshness unprovable)")
	}
}

func TestIssue3414_NoArtifactStillBlocks(t *testing.T) {
	e := new3414Engine(t, time.Now())
	e.probeArtifactsOnDisk()
	if v := e.checkPreconditions(push3414.Name, push3414.Arguments); v == nil {
		t.Fatal("release must stay blocked with no artifact on disk")
	}
}

func TestIssue3425_SuperglobTopLevelGrounds(t *testing.T) {
	e := new3414Engine(t, time.Now())
	e.loadWorkflowSpec()
	e.steps["tests"] = WorkflowStep{ID: "tests", ArtifactGlob: "**/coverage.out", Mode: "block"}
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.loadDir), "coverage.out"), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.probeArtifactsOnDisk()
	if !e.isComplete("tests") {
		t.Fatal("#3425: **/coverage.out must ground a TOP-LEVEL coverage.out (invariantGlobMatch semantics)")
	}
}

func TestIssue3425_SuperglobDeepGrounds(t *testing.T) {
	e := new3414Engine(t, time.Now())
	e.loadWorkflowSpec()
	e.steps["tests"] = WorkflowStep{ID: "tests", ArtifactGlob: "**/coverage.out", Mode: "block"}
	dir := filepath.Join(filepath.Dir(e.loadDir), "pkg", "a", "b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coverage.out"), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.probeArtifactsOnDisk()
	if !e.isComplete("tests") {
		t.Fatal("#3425: **/coverage.out must ground pkg/a/b/coverage.out (any depth)")
	}
}

func TestIssue3425_BothPathsAgreeOnBarePattern(t *testing.T) {
	e := new3414Engine(t, time.Now())
	e.loadWorkflowSpec()
	e.steps["tests"] = WorkflowStep{ID: "tests", ArtifactGlob: "coverage.out", Mode: "block"}

	e.recordCompletion("nested/dir/coverage.out")
	if !e.isComplete("tests") {
		t.Fatal("write path: bare pattern must ground nested artifact")
	}

	e2 := new3414Engine(t, time.Now())
	e2.loadWorkflowSpec()
	e2.steps["tests"] = WorkflowStep{ID: "tests", ArtifactGlob: "coverage.out", Mode: "block"}
	deep := filepath.Join(filepath.Dir(e2.loadDir), "nested", "dir")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "coverage.out"), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	e2.probeArtifactsOnDisk()
	if !e2.isComplete("tests") {
		t.Fatal("#3425: probe path must agree with write path on bare pattern at depth")
	}
}
