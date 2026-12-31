// warns regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue2678_test.go ----

func runChannelSafetyOnCode(t *testing.T, src string) []channelSafetyInstance {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "test.go", src, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var got []channelSafetyInstance
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		got = append(got, analyzeChannelOpsInFunc(fset, fn.Body)...)
	}
	return got
}

func hasSendAfterClose(instances []channelSafetyInstance) bool {
	for _, inst := range instances {
		if inst.kind == "send-after-close" {
			return true
		}
	}
	return false
}

func TestIssue2678_IfElseExclusiveNoWarning(t *testing.T) {
	src := `package p
func f(ch chan int, done bool) {
	if done {
		close(ch)
	} else {
		ch <- 1
	}
}
`
	if hasSendAfterClose(runChannelSafetyOnCode(t, src)) {
		t.Fatal("if/else sibling branches are mutually exclusive; must not warn send-after-close")
	}
}

func TestIssue2678_CloseThenReturnNoWarning(t *testing.T) {
	src := `package p
func f(ch chan int, err error) {
	if err != nil {
		close(ch)
		return
	}
	ch <- 1
}
`
	if hasSendAfterClose(runChannelSafetyOnCode(t, src)) {
		t.Fatal("close followed by return terminates the path; later send is exclusive; must not warn")
	}
}

func TestIssue2678_ElseIfChainExclusiveNoWarning(t *testing.T) {
	src := `package p
func f(ch chan int, a, b bool) {
	if a {
		close(ch)
	} else if b {
		ch <- 1
	}
}
`
	if hasSendAfterClose(runChannelSafetyOnCode(t, src)) {
		t.Fatal("else-if branches are mutually exclusive; must not warn")
	}
}

func TestIssue2678_TruePositiveStillWarns(t *testing.T) {
	src := `package p
func f(ch chan int, done bool) {
	close(ch)
	ch <- 1
}
`
	insts := runChannelSafetyOnCode(t, src)
	if !hasSendAfterClose(insts) {
		t.Fatal("close then send on the same path must still warn")
	}
	for _, inst := range insts {
		if inst.kind == "send-after-close" && !strings.Contains(inst.posStr, ":") {
			t.Fatalf("instance should carry a source position, got %q", inst.posStr)
		}
	}
}

// ---- from zz_issue2699_test.go ----

func TestIssue2699_CloseThenReturnInSelect(t *testing.T) {
	src := `package main

func fanIn(in <-chan int, out chan<- int, done <-chan struct{}) {
	for v := range in {
		select {
		case out <- v:
		case <-done:
			close(out)
			return
		}
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			t.Fatalf("false positive close-in-loop on close+return idiom: %s", w)
		}
	}
}

func TestIssue2699_CloseThenBreakDirectInLoop(t *testing.T) {
	src := `package main

func worker(in <-chan int, out chan int, done <-chan struct{}) {
	for v := range in {
		if v < 0 {
			close(out)
			break
		}
		out <- v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			t.Fatalf("false positive close-in-loop on close+break idiom: %s", w)
		}
	}
}

func TestIssue2699_PlainStmtsThenReturn(t *testing.T) {
	src := `package main

import "log"

func worker(in <-chan int, out chan int) {
	for v := range in {
		if v < 0 {
			close(out)
			log.Println("closed")
			return
		}
		out <- v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			t.Fatalf("false positive close-in-loop with cleanup between close and return: %s", w)
		}
	}
}

func TestIssue2699_BreakInsideSelectStillWarns(t *testing.T) {

	src := `package main

func worker(in <-chan int, out chan int) {
	for v := range in {
		select {
		case out <- v:
		default:
			close(out)
			break
		}
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected close-in-loop warning: break inside select does not exit the loop")
	}
}

func TestIssue2699_ContinueStillWarns(t *testing.T) {
	src := `package main

func worker(in <-chan int, out chan int) {
	for v := range in {
		if v < 0 {
			close(out)
			continue
		}
		out <- v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected close-in-loop warning: continue keeps the loop alive")
	}
}

func TestIssue2699_ConditionalTerminatorStillWarns(t *testing.T) {

	src := `package main

func worker(in <-chan int, out chan int) {
	for v := range in {
		close(out)
		if v < 0 {
			return
		}
		out <- v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected close-in-loop warning: conditional terminator does not exempt")
	}
}

func TestIssue2699_ReturnInFuncLitStillWarns(t *testing.T) {

	src := `package main

func worker(in <-chan int, out chan int) {
	for v := range in {
		fn := func() {
			close(out)
			return
		}
		fn()
		_ = v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected close-in-loop warning: return in func literal does not exit the loop")
	}
}

func TestIssue2699_TruePositiveStillWarns(t *testing.T) {

	src := `package main

func worker(in <-chan int, out chan int) {
	for v := range in {
		if v < 0 {
			close(out)
		}
		out <- v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected close-in-loop warning: unprotected close must still be flagged")
	}
}

func TestIssue2699_GoCloseThenReturn(t *testing.T) {

	src := `package main

func worker(in <-chan int, out chan int) {
	for v := range in {
		if v < 0 {
			go close(out)
			return
		}
		out <- v
	}
}
`
	warnings := checkChannelSafety("proc.go", "", src)
	for _, w := range warnings {
		if strings.Contains(w, "close") && strings.Contains(w, "loop") {
			t.Fatalf("false positive close-in-loop on go close + return: %s", w)
		}
	}
}

// ---- from zz_issue2740_test.go ----

func TestIssue2740BalancedDoubleLockWarns(t *testing.T) {
	src := `package x
import "sync"
func f(mu *sync.Mutex) {
	mu.Lock()
	doSomething()
	mu.Lock()
	doMore()
	mu.Unlock()
	mu.Unlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("expected exactly 1 warning for balanced double-lock, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "double lock") {
		t.Errorf("warning should mention double lock, got: %s", warnings[0])
	}
	if !strings.Contains(warnings[0], "mu.Lock") {
		t.Errorf("warning should name mu.Lock, got: %s", warnings[0])
	}
}

func TestIssue2740RLockReentrySilent(t *testing.T) {
	src := `package x
import "sync"
func f(rw *sync.RWMutex) {
	rw.RLock()
	rw.RLock()
	rw.RUnlock()
	rw.RUnlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("RLock re-entry is legal, expected 0 warnings, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2740LockOverRLockWarns(t *testing.T) {
	src := `package x
import "sync"
func f(rw *sync.RWMutex) {
	rw.RLock()
	rw.Lock()
	rw.Unlock()
	rw.RUnlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("expected exactly 1 warning for Lock over held RLock, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "double lock") {
		t.Errorf("warning should mention double lock, got: %s", warnings[0])
	}
}

func TestIssue2740DoubleLockInBranchWarns(t *testing.T) {
	src := `package x
import "sync"
func f(mu *sync.Mutex, cond bool) {
	mu.Lock()
	if cond {
		mu.Lock()
		mu.Unlock()
	}
	mu.Unlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("expected exactly 1 warning for branch double-lock, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "double lock") {
		t.Errorf("warning should mention double lock, got: %s", warnings[0])
	}
}

func TestIssue2740DeltaSuppressesPreexisting(t *testing.T) {
	src := `package x
import "sync"
func f(mu *sync.Mutex) {
	mu.Lock()
	mu.Lock()
	mu.Unlock()
	mu.Unlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", src, src)
	if len(warnings) != 0 {
		t.Fatalf("delta check should suppress pre-existing double-lock, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2740BalancedSingleLockSilent(t *testing.T) {
	src := `package x
import "sync"
func f(mu *sync.Mutex) {
	mu.Lock()
	doSomething()
	mu.Unlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("balanced single Lock/Unlock should be silent, got %d: %v", len(warnings), warnings)
	}
}

// ---- from zz_issue2910_test.go ----

func TestIssue2910_RangeChanParamNoWarning(t *testing.T) {
	code := `package main
type Item struct{ K string }
func drain(ch chan Item) map[string]bool {
	m := make(map[string]bool)
	for v := range ch {
		m[v.K] = true
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	if len(warnings) != 0 {
		t.Fatalf("channel range has no knowable size; warning must be suppressed, got: %v", warnings)
	}
}

func TestIssue2910_RangeLocalChanMakeNoWarning(t *testing.T) {
	code := `package main
type Item struct{ K string }
func producer() map[string]bool {
	ch := make(chan Item)
	m := make(map[string]bool)
	go func() { ch <- Item{K: "x"}; close(ch) }()
	for v := range ch {
		m[v.K] = true
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	for _, w := range warnings {
		if strContains(w, "len(ch)") {
			t.Errorf("channel range must not suggest len(ch), got: %s", w)
		}
	}
}

func TestIssue2910_RangeOverIntNoWarning(t *testing.T) {
	code := `package main
func spread(n int) map[int]bool {
	m := make(map[int]bool)
	for i := range n {
		m[i] = true
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	if len(warnings) != 0 {
		t.Fatalf("range-over-int has no len() size; warning must be suppressed, got: %v", warnings)
	}
}

func TestIssue2910_RangeOverLocalIntLiteralNoWarning(t *testing.T) {
	code := `package main
func spread() map[int]bool {
	n := 10
	m := make(map[int]bool)
	for i := range n {
		m[i] = true
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	if len(warnings) != 0 {
		t.Fatalf("range over locally-declared int literal must be suppressed, got: %v", warnings)
	}
}

func TestIssue2910_RangeOverFuncIteratorNoWarning(t *testing.T) {
	code := `package main
func collect() map[int]bool {
	m := make(map[int]bool)
	seq := func(yield func(int) bool) {
		for i := 0; i < 8; i++ {
			if !yield(i) {
				return
			}
		}
	}
	for v := range seq {
		m[v] = true
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	if len(warnings) != 0 {
		t.Fatalf("range-over-func has no knowable size; warning must be suppressed, got: %v", warnings)
	}
}

func TestIssue2910_SliceSourceStillWarnsWithLenHint(t *testing.T) {
	code := `package main
type Item struct{ K string }
func build() map[string]bool {
	items := make([]Item, 0, 8)
	m := make(map[string]bool)
	for _, v := range items {
		m[v.K] = true
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	if len(warnings) == 0 {
		t.Fatal("slice range must still produce the prealloc warning")
	}
	if !strContains(warnings[0], "len(items)") {
		t.Errorf("slice range should keep len(items) hint, got: %s", warnings[0])
	}
}

func TestIssue2910_MapSourceStillWarnsWithLenHint(t *testing.T) {
	code := `package main
func merge(src map[string]int) map[string]int {
	m := make(map[string]int)
	for k, v := range src {
		m[k] = v
	}
	return m
}`
	warnings := checkMapPrealloc("test.go", "", code)
	if len(warnings) == 0 {
		t.Fatal("map range (len(src) is exact) must still warn")
	}
	if !strContains(warnings[0], "len(src)") {
		t.Errorf("map range should keep len(src) hint, got: %s", warnings[0])
	}
}

// ---- from zz_issue3355_test.go ----

func TestIssue3355_VarDeclAssignMakeWithCapNoWarning(t *testing.T) {
	src := `package main
func collect(lines []string) []string {
	var files []string
	files = make([]string, 0, len(lines))
	for _, l := range lines {
		files = append(files, l)
	}
	return files
}`
	warnings := checkMissingPrealloc("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("expected no warning for var + assign make-with-cap, got: %v", warnings)
	}
}

func TestIssue3355_BranchSelectedCapacityNoWarning(t *testing.T) {
	src := `package main
func collect(lines []string, big bool) []string {
	var files []string
	if big {
		files = make([]string, 0, len(lines)*2)
	} else {
		files = make([]string, 0, len(lines))
	}
	for _, l := range lines {
		files = append(files, l)
	}
	return files
}`
	warnings := checkMissingPrealloc("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("expected no warning for branch-selected capacity, got: %v", warnings)
	}
}

func TestIssue3355_AssignZeroCapMakeStillWarns(t *testing.T) {

	src := `package main
func collect(lines []string) []string {
	var files []string
	files = make([]string, 0)
	for _, l := range lines {
		files = append(files, l)
	}
	return files
}`
	warnings := checkMissingPrealloc("test.go", "", src)
	if len(warnings) == 0 {
		t.Fatal("expected warning to survive for assign make([]T, 0) (no capacity granted)")
	}
}

func TestIssue3355_VarOnlyTruePositiveIntact(t *testing.T) {
	src := `package main
func collect(lines []string) []string {
	var files []string
	for _, l := range lines {
		files = append(files, l)
	}
	return files
}`
	warnings := checkMissingPrealloc("test.go", "", src)
	if len(warnings) == 0 {
		t.Fatal("expected warning for plain var-only zero-cap append loop")
	}
}

func TestIssue3355_UpgradeDoesNotLeakAcrossUnits(t *testing.T) {

	src := `package main

var sink []string

func sized(lines []string) {
	sink = make([]string, 0, len(lines))
	for _, l := range lines {
		sink = append(sink, l)
	}
}

func unsized(lines []string) {
	for _, l := range lines {
		sink = append(sink, l)
	}
}`
	warnings := checkMissingPrealloc("test.go", "", src)
	if len(warnings) == 0 {
		t.Fatal("expected warning from unsized() after sibling unit granted capacity")
	}
}

// ---- from zz_issue4779_test.go ----

func zz4779FakeGh(t *testing.T, prListOut, viewOut string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1 $2\" in\n" +
		"\"pr list\") printf '%s\\n' '" + prListOut + "' ;;\n" +
		"\"pr view\") printf '%s\\n' '" + viewOut + "' ;;\n" +
		"*) exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func zz4779Agent(t *testing.T, wd string) *Agent {
	t.Helper()
	a := &Agent{}
	a.staleReview = newStaleReviewState()

	a.workingDir = wd
	return a
}

const zz4779PushReceipt = "Enumerating objects: 5, done.\n" +
	"   1a2b3c4..5d6e7f8  fix/issue-4779 -> origin/fix/issue-4779\n" +
	"To github.com:topcheer/ggcode.git\n"

func TestIssue4779_StaleApprovalWarns(t *testing.T) {
	wd := zz4779FakeGh(t, "4899", "REVIEW_REQUIRED|APPROVED")
	a := zz4779Agent(t, wd)
	args := []byte(`{"command":"git push -u origin fix/issue-4779"}`)
	got := a.checkPushReviewStaleness("run_command", args, zz4779PushReceipt)
	if got == "" {
		t.Fatal("stale approval must warn inline")
	}
	for _, want := range []string{"#4779", "PR #4899", "stale/dismissed", "re-approves"} {
		if !strings.Contains(got, want) {
			t.Errorf("warning missing %q: %s", want, got)
		}
	}

	if again := a.checkPushReviewStaleness("run_command", args, zz4779PushReceipt); again != "" {
		t.Errorf("second push on same branch must stay silent, got: %s", again)
	}
}

func TestIssue4779_FreshApprovalSilent(t *testing.T) {
	wd := zz4779FakeGh(t, "4899", "APPROVED|APPROVED")
	a := zz4779Agent(t, wd)
	args := []byte(`{"command":"git push -u origin fix/issue-4779"}`)
	if got := a.checkPushReviewStaleness("run_command", args, zz4779PushReceipt); got != "" {
		t.Errorf("fresh approval must stay silent, got: %s", got)
	}
}

func TestIssue4779_NoPRAndNonPushSilent(t *testing.T) {
	wd := zz4779FakeGh(t, "", "")
	a := zz4779Agent(t, wd)
	if got := a.checkPushReviewStaleness("run_command", []byte(`{"command":"git push -u origin fix/issue-4779"}`), zz4779PushReceipt); got != "" {
		t.Errorf("no-PR push must stay silent, got: %s", got)
	}

	if got := a.checkPushReviewStaleness("run_command", []byte(`{"command":"git status"}`), zz4779PushReceipt); got != "" {
		t.Errorf("non-push command must stay silent, got: %s", got)
	}

	if got := a.checkPushReviewStaleness("run_command", []byte(`{"command":"git push -u origin fix/issue-4779"}`), "error: fetch failed"); got != "" {
		t.Errorf("failed push must stay silent, got: %s", got)
	}
}

// ---- from zz_issue4788_test.go ----

func TestIssue4788_FailedBuildRetryNotRedundant(t *testing.T) {
	s := newBuildIdempotencyState()
	buildArgs, _ := json.Marshal(map[string]string{"command": "go build ./..."})

	if w := s.recordToolCall("run_command", buildArgs, 1); w != "" {
		t.Fatalf("first build should not warn, got %q", w)
	}

	s.markBuildFailed("go build ./...")

	if w := s.recordToolCall("run_command", buildArgs, 2); w != "" {
		t.Fatalf("retry after a failed run must not be flagged redundant, got %q", w)
	}
}

func TestIssue4788_SuccessfulBuildRetryStillWarns(t *testing.T) {
	s := newBuildIdempotencyState()
	buildArgs, _ := json.Marshal(map[string]string{"command": "go build ./..."})

	s.recordToolCall("run_command", buildArgs, 1)
	if w := s.recordToolCall("run_command", buildArgs, 2); w == "" {
		t.Fatal("zero-edit re-run after a successful build must still warn (idempotency contract)")
	}
}

func TestIssue4788_MarkFailedIsKeyScoped(t *testing.T) {
	s := newBuildIdempotencyState()
	aArgs, _ := json.Marshal(map[string]string{"command": "go build ./internal/agent/"})
	s.recordToolCall("run_command", aArgs, 1)

	s.markBuildFailed("go build ./internal/tool/")

	bArgs, _ := json.Marshal(map[string]string{"command": "go build ./internal/agent/"})
	if w := s.recordToolCall("run_command", bArgs, 2); w == "" {
		t.Fatal("failure of a different command must not clear this anchor")
	}
}

// ---- from zz_issue4803_test.go ----

func zz4803Agent(dir string) *Agent {
	a := &Agent{workingDir: dir}
	return a
}

func zz4803Run(t *testing.T, a *Agent, cmd string) string {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"command": cmd})
	return a.checkSharedTreeBranchGuard("run_command", args, "done")
}

func TestIssue4803_WarnsOnFixBranchInSharedTree(t *testing.T) {

	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	msg := zz4803Run(t, zz4803Agent(dir), "echo seeded")
	_ = msg
	resetSharedTreeBranchGuard()
	shared := t.TempDir()
	zz4803Git(t, shared, "init", "-b", "fix-branch-x")

	a := zz4803Agent(shared)
	msg = zz4803Run(t, a, "go test ./...")
	if msg == "" {
		t.Fatal("validation on non-main shared-tree branch must warn")
	}
	if !strings.Contains(msg, "fix-branch-x") || !strings.Contains(msg, "SHARED") {
		t.Fatalf("warning must name branch and shared-tree risk, got: %s", msg)
	}

	if again := zz4803Run(t, a, "make test"); again != "" {
		t.Fatalf("warn-once violated: %s", again)
	}
}

func TestIssue4803_SilentOnMainAndWorktreeAndNonValidation(t *testing.T) {
	resetSharedTreeBranchGuard()
	onMain := t.TempDir()
	zz4803Git(t, onMain, "init", "-b", "main")
	if msg := zz4803Run(t, zz4803Agent(onMain), "go test ./..."); msg != "" {
		t.Fatalf("main branch must stay silent, got: %s", msg)
	}
	resetSharedTreeBranchGuard()
	wt := filepath.Join(t.TempDir(), "proj", ".ggcode", "worktrees", "fix-x")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	zz4803Git(t, wt, "init", "-b", "fix-anything")
	if msg := zz4803Run(t, zz4803Agent(wt), "go test ./..."); msg != "" {
		t.Fatalf("worktree trees are SUPPOSED to be on fix branches - must stay silent, got: %s", msg)
	}
	resetSharedTreeBranchGuard()
	if msg := zz4803Run(t, zz4803Agent(onMain), "ls -la"); msg != "" {
		t.Fatalf("non-validation command must stay silent, got: %s", msg)
	}
}

func zz4803Git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
}

// ---- from zz_issue749_idem_test.go ----

func TestBuildIdempotency_ShellMutationSuppressesWarning(t *testing.T) {
	s := newBuildIdempotencyState()
	buildArgs, _ := json.Marshal(map[string]string{"command": "go build ./..."})
	fmtArgs, _ := json.Marshal(map[string]string{"command": "gofmt -w ."})

	s.recordToolCall("run_command", buildArgs, 1)
	s.recordToolCall("run_command", fmtArgs, 2)
	if warn := s.recordToolCall("run_command", buildArgs, 3); warn != "" {
		t.Fatalf("rebuild after shell source mutation must not warn, got: %q", warn)
	}
}

func TestBuildIdempotency_PlainRebuildStillWarns(t *testing.T) {
	s := newBuildIdempotencyState()
	buildArgs, _ := json.Marshal(map[string]string{"command": "go build ./..."})

	s.recordToolCall("run_command", buildArgs, 1)
	if warn := s.recordToolCall("run_command", buildArgs, 2); warn == "" {
		t.Fatal("plain redundant rebuild must still warn")
	}
}

func TestShellMutatesSources(t *testing.T) {
	yes := []string{
		"gofmt -w .", "goimports -w ./cmd", "sed -i 's/a/b/' f.go",
		"git apply p.diff", "go mod tidy", "GOFLAGS=x go mod tidy",
		"# format\ngofmt -w .", "cd pkg && gofmt -w .",
		"go fmt ./...",
		"go fmt",
	}
	no := []string{"go build ./...", "gofmt -l .", "cat go.mod", "sed -n 1p f.go", "", "gofmt "}
	for _, c := range yes {
		if !shellMutatesSources(c) {
			t.Errorf("shellMutatesSources(%q) = false, want true", c)
		}
	}
	for _, c := range no {
		if shellMutatesSources(c) {
			t.Errorf("shellMutatesSources(%q) = true, want false", c)
		}
	}
}
