// branch regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// ---- from zz_issue1185_test.go ----

func TestNilDerefLandShortCircuitGuardSuppressed(t *testing.T) {
	src := `package p

import "fmt"

func f() {
	v, err := g()
	_ = err
	if v != nil && v.Field != "" {
		fmt.Println(v.Field)
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got != "" {
		t.Fatalf("&& short-circuit guard flagged as nil-deref risk (want no report):\n%s", got)
	}
}

func TestNilDerefLandDerefBeforeGuardStillReports(t *testing.T) {
	src := `package p

func f() {
	v, err := g()
	_ = err
	if v.Field != "" && v != nil {
		_ = v
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got == "" {
		t.Fatal("deref in left conjunct before the guard must still be reported")
	}
}

func TestNilDerefLandErrNilConjunctSuppresses(t *testing.T) {
	src := `package p

func f() {
	v, err := g()
	_ = err
	if err == nil && v.Field != "" {
		_ = v.Field
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got != "" {
		t.Fatalf("err == nil conjunct must suppress later conjuncts and the body:\n%s", got)
	}
}

func TestNilDerefLandErrNotNilKeepsRisk(t *testing.T) {
	src := `package p

func f() {
	v, err := g()
	_ = err
	if err != nil && v.Field != "" {
		_ = v
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got == "" {
		t.Fatal("err != nil conjunct must NOT suppress the risk")
	}
}

func TestNilDerefLorNotAGuard(t *testing.T) {
	src := `package p

func f() {
	v, err := g()
	_ = err
	if v.Field != "" || v != nil {
		_ = v
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got == "" {
		t.Fatal("|| condition must not suppress the left-side deref")
	}
}

func TestNilDerefLandElseBranchStaysRisky(t *testing.T) {
	src := `package p

func f() {
	v, err := g()
	_ = err
	if v != nil && v.Field != "" {
		_ = v
	} else {
		_ = v.Field
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got == "" {
		t.Fatal("else branch of && guard must keep the nil risk")
	}
}

func TestNilDerefLandParenGroupFlattened(t *testing.T) {
	src := `package p

func f() {
	v, err := g()
	_ = err
	if (v != nil && err == nil) && v.Field != "" {
		_ = v.Field
	}
}
`
	if got := checkNilDerefAfterError("x.go", "", src); got != "" {
		t.Fatalf("parenthesized && guard chain must suppress:\n%s", got)
	}
}

// ---- from zz_issue4065_test.go ----

func TestDetectResearchModeHyphenatedBranchTokens(t *testing.T) {
	research := []string{
		"analyze branch fix-4012 divergence",
		"review the patch-4013 PR changes and assess impact",
		"investigate the resolve-4016 regression",
		"research the fix-4012 and fix-4013 branches",
		"survey the fix_4012 underscore variant",
		"analyze the fix-intent detection logic",
		"review patch-set generation approaches",
	}
	for _, task := range research {
		if !detectResearchMode(task) {
			t.Errorf("detectResearchMode(%q) = false, want true (identifier mention, not fix intent)", task)
		}
	}
}

func TestDetectResearchModeFixIntentRegression(t *testing.T) {
	fix := []string{
		"investigate why tests fail and fix it",
		"Please fix the handler",
		"now first go repair the parser",
		"find the bug, then patch the config",
		"implement the stub",
	}
	for _, task := range fix {
		if detectResearchMode(task) {
			t.Errorf("detectResearchMode(%q) = true, want false (genuine fix intent)", task)
		}
	}

	notFix := []string{
		"survey of automated patch generation",
		"explore how databases resolve deadlocks",
		"assess the impact of the refactoring",
	}
	for _, task := range notFix {
		if fixIntentRe.MatchString(stripFixIntentTokens(task)) {
			t.Errorf("fixIntentRe matched subordinate-clause verb in %q", task)
		}
	}
}

// ---- from zz_issue4908_test.go ----

func zz4908Repo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	steps := [][]string{
		{"init", "-q"},
		{"checkout", "-q", "-b", "main"},
		{"commit", "-q", "--allow-empty", "-m", "x"},
	}
	if branch != "main" {
		steps = append(steps, []string{"checkout", "-q", "-b", branch})
	}
	for _, args := range steps {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, out)
		}
	}
	return dir
}

func zz4908Run(t *testing.T, dir, cmd string) string {
	t.Helper()
	a := &Agent{workingDir: dir}
	args, _ := json.Marshal(map[string]string{"command": cmd})
	return a.checkSharedTreeBranchGuard("run_command", args, "done")
}

func TestIssue4908_MainFirstDoesNotConsumeLatch(t *testing.T) {
	resetSharedTreeBranchGuard()
	t.Cleanup(resetSharedTreeBranchGuard)

	dirMain := zz4908Repo(t, "main")
	if w := zz4908Run(t, dirMain, "go build ./..."); w != "" {
		t.Fatalf("on main the guard must stay silent, got %q", w)
	}
	sharedTreeBranchMu.Lock()
	latch := sharedTreeWarnedBranch
	sharedTreeBranchMu.Unlock()
	if latch != "" {
		t.Fatalf("silent main validation must not consume the latch, got %q", latch)
	}

	dirFix := zz4908Repo(t, "fix/issue-4908")
	w := zz4908Run(t, dirFix, "go build ./...")
	if w == "" {
		t.Fatal("after a main-tree validation, a fix-branch validation must still warn (#4908)")
	}
	if !strings.Contains(w, "fix/issue-4908") {
		t.Fatalf("warning must name the branch: %q", w)
	}
}

func TestIssue4908_PerBranchLatchMidRunSwitch(t *testing.T) {
	resetSharedTreeBranchGuard()
	t.Cleanup(resetSharedTreeBranchGuard)

	dir := zz4908Repo(t, "fix/first")
	if w1 := zz4908Run(t, dir, "go build ./..."); w1 == "" {
		t.Fatal("first validation on fix branch must warn")
	}
	if w2 := zz4908Run(t, dir, "go build ./..."); w2 != "" {
		t.Fatalf("same-branch re-validation must stay quiet, got %q", w2)
	}

	if out, err := exec.Command("git", "-C", dir, "checkout", "-q", "-b", "fix/second").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	if w3 := zz4908Run(t, dir, "go test ./..."); w3 == "" || !strings.Contains(w3, "fix/second") {
		t.Fatalf("mid-run switch to a NEW branch must warn naming the branch, got %q", w3)
	}
}
