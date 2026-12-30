// edit regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue1192_test.go ----

func TestResourceLeakRenameNotReported(t *testing.T) {
	old := `package p
import "os"
func loadFoo() {
	f, _ := os.Open("x")
	_ = f
}
`

	renamed := `package p
import "os"
func loadBar() {
	f, _ := os.Open("x")
	_ = f
}
`
	if w := checkResourceLeaks("test.go", old, renamed); len(w) != 0 {
		t.Errorf("pure function rename must not re-report existing leak, got: %v", w)
	}
}

func TestResourceLeakRenamePlusUnrelatedEditNotReported(t *testing.T) {
	old := `package p
import "net/http"
func fetchFoo(url string) {
	resp, err := http.Get(url)
	if err != nil {
		return
	}
	_ = resp
}
`
	renamed := `package p
import "net/http"

// doc comment added in the same edit
func fetchBar(url string) {
	resp, err := http.Get(url)
	if err != nil {
		return
	}
	_ = resp
}
`
	if w := checkResourceLeaks("test.go", old, renamed); len(w) != 0 {
		t.Errorf("rename + cosmetic edit must not re-report existing leak, got: %v", w)
	}
}

func TestResourceLeakNewSameShapeInstanceStillReported(t *testing.T) {
	old := `package p
import "os"
func loadFoo() {
	f, _ := os.Open("x")
	_ = f
}
`

	edited := old + `
func loadOther() {
	f, _ := os.Open("x")
	_ = f
}
`
	w := checkResourceLeaks("test.go", old, edited)
	if len(w) != 1 {
		t.Fatalf("new same-shape leak in another function must be reported exactly once, got %d: %v", len(w), w)
	}
	if !strings.Contains(w[0], "Possible resource leak") || !strings.Contains(w[0], "variable f") {
		t.Errorf("warning should describe the new leak, got: %s", w[0])
	}
}

func TestResourceLeakRenameMultisetNoCrossAbsorption(t *testing.T) {

	old := `package p
import "os"
func loadFoo() {
	f, _ := os.Open("x")
	_ = f
}
`
	renamedPlusNew := `package p
import "os"
func loadBar() {
	f, _ := os.Open("x")
	_ = f
}

func loadExtra() {
	f, _ := os.Open("x")
	_ = f
}
`
	w := checkResourceLeaks("test.go", old, renamedPlusNew)
	if len(w) != 1 {
		t.Fatalf("rename token must suppress exactly one instance; the added leak must still be reported, got %d: %v", len(w), w)
	}
	if !strings.Contains(w[0], "Possible resource leak") || !strings.Contains(w[0], "variable f") {
		t.Errorf("warning should describe the newly added leak, got: %s", w[0])
	}
}

func TestResourceLeakTwoRenamedTwoTokens(t *testing.T) {

	old := `package p
import "os"
func loadFoo() {
	f, _ := os.Open("x")
	_ = f
}
func loadBaz() {
	g, _ := os.Open("y")
	_ = g
}
`
	renamed := `package p
import "os"
func loadBar() {
	f, _ := os.Open("x")
	_ = f
}
func loadQux() {
	g, _ := os.Open("y")
	_ = g
}
`
	if w := checkResourceLeaks("test.go", old, renamed); len(w) != 0 {
		t.Errorf("both renamed leaks must be suppressed, got: %v", w)
	}
}

func TestResourceLeakRenameFallbackRequiresOldNameGone(t *testing.T) {

	old := `package p
import "os"
func loadFoo() {
	f, _ := os.Open("x")
	_ = f
}
`
	edited := `package p
import "os"
func loadFoo() {
	f, _ := os.Open("x")
	_ = f
}
func loadBar() {
	f, _ := os.Open("x")
	_ = f
}
`
	w := checkResourceLeaks("test.go", old, edited)
	if len(w) != 1 {
		t.Fatalf("expected 1 warning for new same-shape leak while old name persists, got %d: %v", len(w), w)
	}
}

// ---- from zz_issue3150_test.go ----

func TestIssue3150_TieBreakPrefersMostRecentEdit(t *testing.T) {
	s := newCausalAttributionState()
	s.recordEdit("edit_file", "olddir/style.css", 1)
	s.recordEdit("edit_file", "newdir/logo.png", 2)

	output := "build failed\n" +
		"olddir/e1.go:1: undefined: A\nolddir/e2.go:2: undefined: B\n" +
		"olddir/e3.go:3: undefined: C\nolddir/e4.go:4: undefined: D\n" +
		"newdir/n1.go:1: undefined: E\nnewdir/n2.go:2: undefined: F"
	g := s.attributeFailure(output)
	if g == nil {
		t.Fatal("tied top suspects at CRS=30 must clear the threshold and attribute")
	}
	if !strings.Contains(g.step.filePath, "newdir/logo.png") {
		t.Fatalf("tie must break to the MORE RECENT edit (newdir/logo.png), got %+v", g.step)
	}
	if strings.Contains(g.step.filePath, "olddir/style.css") {
		t.Fatalf("older tied edit must not be the named suspect, got %+v", g.step)
	}
	if g.step.iteration != 2 {
		t.Fatalf("suspect should be the newer edit's step, got %+v", g.step)
	}
}

// ---- from zz_issue3639_hint_test.go ----

func TestIssue3639_EditHintReachable(t *testing.T) {
	for _, name := range []string{"edit_file", "multi_edit_file", "multi_file_edit"} {
		w := formatLatencyWarning(name, 5*time.Second, 100*time.Millisecond)
		if !strings.Contains(w, "unusually large") {
			t.Fatalf("%s must get the edit hint, got: %s", name, w)
		}
		if strings.Contains(w, "offset/limit") {
			t.Fatalf("%s still routed to the meaningless read hint: %s", name, w)
		}
	}

	for _, name := range []string{"read_file", "multi_file_read"} {
		w := formatLatencyWarning(name, 5*time.Second, 100*time.Millisecond)
		if !strings.Contains(w, "offset/limit") {
			t.Fatalf("%s must keep the read hint, got: %s", name, w)
		}
	}
}

func TestIssue3639_OutlierDoesNotPolluteBaseline(t *testing.T) {
	lt := NewLatencyTracker()

	for i := 0; i < latencyMinSamples; i++ {
		lt.RecordAndCheck("edit_file", 100*time.Millisecond)
	}
	before := lt.sampleCount("edit_file")

	if w := lt.RecordAndCheck("edit_file", 60*time.Second); w == "" {
		t.Fatal("first 60s outlier must warn")
	}

	if after := lt.sampleCount("edit_file"); after != before {
		t.Fatalf("outlier entered the rolling window: samples %d -> %d", before, after)
	}
	if m := lt.meanLatency("edit_file"); m > time.Second {
		t.Fatalf("baseline polluted by outlier: mean=%v (want ~100ms)", m)
	}
}

// ---- from zz_issue3749_3750_test.go ----

func jsonCmd(t *testing.T, cmd string) string {
	t.Helper()
	return jsonStr(t, map[string]string{"command": cmd})
}

func TestIssue3749_SubtreeWildcardIsSubtreeNotAll(t *testing.T) {
	scopes := coverageExtractVerifyScopes("go test ./internal/agent/...")
	if len(scopes) != 1 || scopes[0] != "internal/agent" {
		t.Fatalf("subtree wildcard scopes = %v, want [internal/agent]", scopes)
	}

	if scopes := coverageExtractVerifyScopes("go test ./..."); len(scopes) != 1 || scopes[0] != "ALL" {
		t.Fatalf("root ./... scopes = %v, want [ALL]", scopes)
	}
}

func TestIssue3749_CrossPackageGapStillWarned(t *testing.T) {
	s := newEditCoverageState()
	s.recordToolCall("edit_file", jsonStr(t, map[string]string{"file_path": "/workspace/internal/agent/foo.go"}))
	s.recordToolCall("edit_file", jsonStr(t, map[string]string{"file_path": "/workspace/cmd/ggcode/bar.go"}))

	warn := s.recordToolCall("run_command", jsonCmd(t, "go test ./internal/agent/..."))
	if warn == "" {
		t.Fatal("cross-package gap after subtree-only verify must warn")
	}

	s2 := newEditCoverageState()
	s2.recordToolCall("edit_file", jsonStr(t, map[string]string{"file_path": "/workspace/internal/agent/foo.go"}))
	if warn := s2.recordToolCall("run_command", jsonCmd(t, "go test ./internal/agent/...")); warn != "" {
		t.Fatalf("subtree verify covering all edits must stay quiet, got: %s", warn)
	}
}

func TestIssue3750_NonSourceFilesMakeNoPackages(t *testing.T) {
	for _, f := range []string{
		"docs/design/bar.md",
		"desktop/foo.yaml",
		"scripts/eval/baz.py",
		"internal/agent/noext",
	} {
		if got := coverageFileToPackage(f); got != "" {
			t.Fatalf("coverageFileToPackage(%q) = %q, want empty", f, got)
		}
	}
	if got := coverageFileToPackage("internal/agent/real.go"); got != "internal/agent" {
		t.Fatalf("coverageFileToPackage(.go) = %q, want internal/agent", got)
	}
}

func TestIssue3750_DocsEditDoesNotWarnOrBurnBudget(t *testing.T) {
	s := newEditCoverageState()
	s.recordToolCall("edit_file", jsonStr(t, map[string]string{"file_path": "/workspace/internal/agent/foo.go"}))
	s.recordToolCall("edit_file", jsonStr(t, map[string]string{"file_path": "/workspace/docs/design/bar.md"}))

	if warn := s.recordToolCall("run_command", jsonCmd(t, "go test ./internal/agent/")); warn != "" {
		t.Fatalf("doc edit must not warn, got: %s", warn)
	}
}

// ---- from zz_issue4192_test.go ----

func TestReverifySameIterationEditThenGrepNotStale(t *testing.T) {
	s := newReverifyState()

	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 5)
	s.recordToolResult("grep", `{"pattern":"old"}`, "No matches found", false, 5)
	if msg := s.checkStaleTrap("Removed all deprecated calls, done, everything passes.", 11); msg != "" {
		t.Fatalf("edit-then-grep same-iter must not be stale, got: %s", msg)
	}
}

func TestReverifySameIterationGrepThenEditStillStale(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"old"}`, "No matches found", false, 5)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 5)
	msg := s.checkStaleTrap("Removed all deprecated calls, done, everything passes.", 11)
	if msg == "" {
		t.Fatal("grep-then-edit same-iter observation is invalidated by the edit, must fire")
	}
	for _, want := range []string{"[stale-observation-reverify]", "grep"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message missing %q: %s", want, msg)
		}
	}
}

func TestReverifyCrossIterationMutationStillStale(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "No matches found", false, 1)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 3)
	if msg := s.checkStaleTrap("The fix is complete, everything works now.", 8); msg == "" {
		t.Fatal("later-iteration mutation must still stale the observation")
	}
}
