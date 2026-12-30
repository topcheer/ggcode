// detected regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue1171_test.go ----

const issue1171Src = `package sample

type S struct{}

func (s *S) Reg(f func() error) error { return f() }

// var declaration form
var f1171 = func(a, b, c, d, e, g int) {}

// call-argument form
func Reg1171(s *S) {
	s.Reg(func() error { return nil })
	_ = s
}

func Args1171(s *S) {
	s.Reg(func() error { return nil })
}

// go statement form
func Go1171() {
	go func(a, b, c, d, e, g int) {}()
}

// defer statement form
func Defer1171() {
	defer func(a, b, c, d, e, g int) {}()
}

// := assignment form must still be detected (pre-existing coverage)
func Assign1171() {
	h := func(a, b, c, d, e, g int) {}
	_ = h
}
`

func TestIssue1171_FuncLiteralFormsDetected(t *testing.T) {
	insts := findExcessiveParams(issue1171Src, false)
	var forms []string
	for _, inst := range insts {
		forms = append(forms, strings.Join(inst.params, ","))
	}
	want := 4
	if len(insts) != want {
		t.Fatalf("got %d instances, want %d:\n%s", len(insts), want, strings.Join(forms, "\n"))
	}
	for _, inst := range insts {
		if inst.funcName != "<anonymous>" || inst.count != 6 {
			t.Fatalf("unexpected instance: %+v", inst)
		}
	}
}

// ---- from zz_issue2433_test.go ----

func TestIssue2433EarlyReturnHeldLockDetected(t *testing.T) {

	src := `package main

import "sync"

func f(mu *sync.Mutex, err error) {
	mu.Lock()
	if err != nil {
		return // early exit holds the lock - the headline case
	}
	mu.Unlock()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning for early-return-held lock, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "held across return") {
		t.Fatalf("warning should name the early-return hold: %q", warnings[0])
	}
}

func TestIssue2433IndirectReleaseHelperSilent(t *testing.T) {

	src := `package main

func (s *server) work() {
	s.mu.Lock()
	defer s.release()
	doWork()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("defer s.release() is a legal indirect release, got %d warnings: %v", len(warnings), warnings)
	}
}

func TestIssue2433MethodValueDeferSilent(t *testing.T) {

	src := `package main

import "sync"

func f(mu *sync.Mutex) {
	mu.Lock()
	unlock := mu.Unlock
	defer unlock()
	doWork()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("method-value defer is a legal release, got %d warnings: %v", len(warnings), warnings)
	}
}

func TestIssue2433DeferIdiomSilent(t *testing.T) {

	src := `package main

import "sync"

func f(mu *sync.Mutex) {
	mu.Lock()
	defer mu.Unlock()
	doWork()
}
`
	if w := checkLockWithoutUnlock("test.go", "", src); len(w) != 0 {
		t.Fatalf("defer mu.Unlock() must stay silent, got %v", w)
	}
}

func TestIssue2433PlainMissingUnlockStillDetected(t *testing.T) {

	src := `package main

import "sync"

func f(mu *sync.Mutex) {
	mu.Lock()
	doWork()
	return
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning for the trivial missing-unlock shape, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2433BranchEndLeakDetected(t *testing.T) {

	src := `package main

import "sync"

func f(mu *sync.Mutex) {
	if mu.TryLock() {
		doWork()
		// forgot to Unlock inside the branch
	}
	after()
}
`
	warnings := checkLockWithoutUnlock("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning for branch-end leak, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "held at branch end") {
		t.Fatalf("warning should name the branch-end hold: %q", warnings[0])
	}
}

func TestIssue2433PairedBranchLockSilent(t *testing.T) {

	src := `package main

import "sync"

func f(mu *sync.Mutex) {
	if mu.TryLock() {
		doWork()
		mu.Unlock()
	}
	after()
}
`
	if w := checkLockWithoutUnlock("test.go", "", src); len(w) != 0 {
		t.Fatalf("paired branch lock/unlock must stay silent, got %v", w)
	}
}

// ---- from zz_issue2655_cmdcache_test.go ----

func TestIssue2655_MissedMutatorsDetected(t *testing.T) {
	missed := []string{

		"git checkout feature-x",
		"git checkout main",
		"git switch feature-x",

		"git pull",
		"git pull --ff-only",
		"git merge feature-x",

		"curl -o main.go https://example.com/payload",
		"curl -fsSL https://example.com/x -o gen.go",
		"wget https://example.com/blob.go",
		"wget -O gen2.go https://example.com/x",

		"rsync -a src/ dst/",
		"scp host:gen.go gen.go",
		"tar -xzf bundle.tgz",
		"tar xzf bundle.tgz",
		"unzip bundle.zip",
	}
	for _, cmd := range missed {
		if !shellMutatesSources(cmd) {
			t.Errorf("shellMutatesSources(%q) = false, want true (#2655 missed mutator)", cmd)
		}
	}
}

func TestIssue2655_StaleHitAfterBranchSwitch(t *testing.T) {
	cc := newCommandCache()
	res := tool.Result{Content: "PASS old branch"}
	cmd := "# verify\ngo test ./..."
	cc.put(cmd, "/repo", res)

	if shellMutatesSources("git checkout feature-x") {
		cc.invalidate()
	}
	if _, hit := cc.get(cmd, "/repo"); hit {
		t.Fatal("cache still serves pre-branch-switch `go test` result: stale replay (#2655); invalidation predicate missed the branch switch")
	}
}

func TestIssue2655_GoFmtNotCacheable(t *testing.T) {
	if isCacheableCommand("go fmt ./...") {
		t.Fatal("isCacheableCommand(\"go fmt ./...\") = true: go fmt rewrites files in place (#1028), caching its result is contract-inconsistent and the entry can never hit (#2655)")
	}
}

// ---- from zz_issue2664_test.go ----

func TestIssue2664_RedirectFormsDetected(t *testing.T) {
	mutating := []string{

		"go build ./... 2> build.err",
		"go build ./... 2>> build.err",
		"go build ./... 1> out.txt",
		"go build ./... &> log.txt",
		"go build ./... >& log.txt",
		"go build ./... > /dev/null 2> err.txt",

		"go build ./... 2>build.err",
		"go build ./... 1>out.txt",
		"go build ./... &>log.txt",
		"go test ./... &> session.log",
	}
	for _, cmd := range mutating {
		if !shellMutatesSources(cmd) {
			t.Errorf("shellMutatesSources(%q) = false, want true (#2664 missed redirect form)", cmd)
		}
	}
}

func TestIssue2664_RedirectFPGuards(t *testing.T) {
	nonMutating := []string{
		"go build ./... 2> /dev/null",
		"go build ./... &> /dev/null",
		"go build ./... >& /dev/null",
		"go build ./... 2>> /dev/null",
		"go build ./... 2>&1",
		"go build ./... > /dev/null 2>&1",
		"go build ./... 2> log",
		"grep '2> note' readme",
	}
	for _, cmd := range nonMutating {
		if shellMutatesSources(cmd) {
			t.Errorf("shellMutatesSources(%q) = true, want false (FP on non-mutating form)", cmd)
		}
	}
}

// ---- from zz_issue2776_test.go ----

func TestIssue2776ProducerCloseReturnNoFalsePositive(t *testing.T) {
	src := `package p

func produce(items []int) {
	ch := make(chan int)
	go func() {
		for _, v := range items {
			if v < 0 {
				close(ch)
				return
			}
			ch <- v
		}
		close(ch)
	}()
	_ = ch
}
`
	warnings := checkChannelSafety("p.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for safe producer close+return, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2776MutexBranchCloseNoFalsePositive(t *testing.T) {
	src := `package p

func send(ch chan int, err error) error {
	if err != nil {
		close(ch)
		return err
	}
	ch <- 1
	close(ch)
	return nil
}
`
	warnings := checkChannelSafety("p.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for mutex-branch close idiom, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2776CloseBreakLoopNoFalsePositive(t *testing.T) {
	src := `package p

func drain(list []int) {
	ch := make(chan int, 1)
	for _, v := range list {
		if v < 0 {
			close(ch)
			break
		}
		ch <- v
	}
}
`
	warnings := checkChannelSafety("p.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for close+break loop exit, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2776MutexSiblingClosesNoFalsePositive(t *testing.T) {
	src := `package p

func pick(ch chan int, failed bool) {
	if failed {
		close(ch)
		return
	} else {
		close(ch)
		return
	}
}
`
	warnings := checkChannelSafety("p.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for mutex sibling closes, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue2776TruePositivesStillDetected(t *testing.T) {
	t.Run("send after loop with close+break still flagged", func(t *testing.T) {

		src := `package p
func f(list []int) {
	ch := make(chan int, 1)
	for _, v := range list {
		if v < 0 {
			close(ch)
			break
		}
		ch <- v
	}
	ch <- 99
}
`
		w := checkChannelSafety("p.go", "", src)
		if len(w) != 1 || !strings.Contains(w[0], "Send after close") {
			t.Fatalf("expected send-after-close outside loop, got %v", w)
		}
	})
	t.Run("close+continue next-iteration send still flagged", func(t *testing.T) {

		src := `package p
func f(list []int) {
	ch := make(chan int, 1)
	for _, v := range list {
		if v < 0 {
			close(ch)
			continue
		}
		ch <- v
	}
}
`
		w := checkChannelSafety("p.go", "", src)
		found := false
		for _, msg := range w {
			if strings.Contains(msg, "Send after close") {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected send-after-close detection after close+continue, got %v", w)
		}
	})
	t.Run("double close sequential", func(t *testing.T) {
		src := `package p
func f() {
	ch := make(chan int)
	close(ch)
	close(ch)
}
`
		w := checkChannelSafety("p.go", "", src)
		if len(w) != 1 || !strings.Contains(w[0], "Double channel close") {
			t.Fatalf("expected double-close detection, got %v", w)
		}
	})
	t.Run("send after close", func(t *testing.T) {
		src := `package p
func f() {
	ch := make(chan int)
	close(ch)
	ch <- 1
}
`
		w := checkChannelSafety("p.go", "", src)
		if len(w) != 1 || !strings.Contains(w[0], "Send after close") {
			t.Fatalf("expected send-after-close detection, got %v", w)
		}
	})
	t.Run("close in loop without terminator", func(t *testing.T) {
		src := `package p
func f(items []int) {
	ch := make(chan int)
	for _, v := range items {
		ch <- v
		close(ch)
	}
}
`
		w := checkChannelSafety("p.go", "", src)
		if len(w) != 1 || !strings.Contains(w[0], "close inside loop") {
			t.Fatalf("expected close-in-loop detection, got %v", w)
		}
	})
}

// ---- from zz_issue3757_test.go ----

func TestIssue3757_SameScopeRegressionStillDetected(t *testing.T) {
	v := newVerifyRegressionState()
	v.classifyErrorsWithTransition([]string{"pkg/a: boom"}, "go test ./pkg/a/")

	tr, _ := v.classifyErrorsWithTransition([]string{
		"pkg/a: boom",
		"pkg/a: NEW failure introduced by the fix",
	}, "go test ./pkg/a/")
	if len(tr.newErrors) != 1 {
		t.Fatalf("same-scope new error must still be detected, got %+v", tr.newErrors)
	}
}
