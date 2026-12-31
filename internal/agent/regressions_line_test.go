// line regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"bufio"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue1119_1120_1124_test.go ----

const issue1119Base = `package auth

import "log"

func handler(req string) {
	token := getToken()
	log.Printf("req=%s token=%s", req, token)
}
`

func issue1119WithCommentsAbove(n int, aboveImport bool) string {
	s := issue1119Base
	insertion := strings.Repeat("\t// audit note\n", n)
	if aboveImport {
		return strings.Replace(s, "import \"log\"", insertion+"import \"log\"", 1)
	}
	return strings.Replace(s, "\ttoken := getToken()", insertion+"\ttoken := getToken()", 1)
}

func findGoSensitiveInst(t *testing.T, src string) loggingIntelInstance {
	t.Helper()
	insts := findGoSensitiveLogArgs(src)
	if len(insts) == 0 {
		t.Fatalf("expected sensitive-log instance in:\n%s", src)
	}
	return insts[0]
}

func TestIssue1119InsertCommentAboveNoRefire(t *testing.T) {
	oldWarnings := checkLoggingIntel("internal/auth/handler.go", "", issue1119Base)
	if len(oldWarnings) != 1 {
		t.Fatalf("baseline: want exactly 1 warning, got %d: %v", len(oldWarnings), oldWarnings)
	}
	for _, tc := range []struct {
		name        string
		newContent  string
		aboveImport bool
	}{
		{"one comment above call", issue1119WithCommentsAbove(1, false), false},
		{"five comments above call", issue1119WithCommentsAbove(5, false), false},
		{"comment above import shifts everything", issue1119WithCommentsAbove(3, true), true},
	} {
		warnings := checkLoggingIntel("internal/auth/handler.go", issue1119Base, tc.newContent)
		if len(warnings) != 0 {
			t.Errorf("%s: insert-only edit must not refire; got %v", tc.name, warnings)
		}
	}
}

func TestIssue1119ChangedArgStillFlags(t *testing.T) {

	newContent := strings.Replace(issue1119Base,
		"log.Printf(\"req=%s token=%s\", req, token)",
		"log.Printf(\"req=%s password=%s\", req, password)", 1)
	warnings := checkLoggingIntel("internal/auth/handler.go", issue1119Base, newContent)
	if len(warnings) != 1 {
		t.Fatalf("changed sensitive arg must re-flag; got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "sensitive") {
		t.Fatalf("expected sensitive_log_arg warning, got: %s", warnings[0])
	}
}

func TestIssue1119KeyIgnoresLineAndFormatting(t *testing.T) {
	base := "package lib\n\nimport \"log\"\n\nfunc f(secret string) {\n" +
		"\tlog.Printf(\"s=%s\", secret)\n}\n"
	a := findGoSensitiveInst(t, base)
	b := findGoSensitiveInst(t, strings.Replace(base, "func f(", "// note\nfunc f(", 1))
	if normalizeLogCallKey(a) != normalizeLogCallKey(b) {
		t.Fatalf("keys must be line-independent:\n%q\nvs\n%q",
			normalizeLogCallKey(a), normalizeLogCallKey(b))
	}

	c := findGoSensitiveInst(t, strings.Replace(base,
		"log.Printf(\"s=%s\", secret)", "log.Printf( \"s = %s\" , secret )", 1))
	if normalizeLogCallKey(c) != normalizeLogCallKey(a) {
		t.Fatalf("whitespace-only churn must not split identity:\n%q\nvs\n%q",
			normalizeLogCallKey(c), normalizeLogCallKey(a))
	}

	d := findGoSensitiveInst(t, strings.Replace(base, "\"s=%s\", secret", "\"s=%s\", password", 1))
	if normalizeLogCallKey(d) == normalizeLogCallKey(a) {
		t.Fatal("different sensitive identifier must produce a different key")
	}

	e := findGoSensitiveInst(t, strings.Replace(base, "\"s=%s\"", "\"user login failed\"", 1))
	if normalizeLogCallKey(e) == normalizeLogCallKey(a) {
		t.Fatal("different log message text must produce a different key")
	}

	fSrcA := "package lib\n\nimport \"log\"\n\nfunc a() {\n\tlog.Fatal(\"x\")\n}\n"
	f1 := findFatalInLibForTest(t, fSrcA, "internal/lib/a.go")
	f2 := findFatalInLibForTest(t, "package lib\n\nimport \"log\"\n\n\n\nfunc a() {\n\tlog.Fatal(\"x\")\n}\n\n\n\nfunc b() {}\n", "internal/lib/b.go")
	if normalizeLogCallKey(f1) != normalizeLogCallKey(f2) {
		t.Fatal("fatal instances with identical text at different lines must share one key")
	}
	f3 := findFatalInLibForTest(t, strings.Replace(fSrcA, "\"x\"", "\"y\"", 1), "internal/lib/c.go")
	if normalizeLogCallKey(f3) == normalizeLogCallKey(f1) {
		t.Fatal("fatal instances with different messages must differ in key")
	}
}

func findFatalInLibForTest(t *testing.T, src, filePath string) loggingIntelInstance {
	t.Helper()
	insts := findFatalInLib(src, ".go", filePath)
	if len(insts) == 0 {
		t.Fatalf("expected fatal_in_library instance in:\n%s", src)
	}
	return insts[0]
}

const issue1120Scaffold = "package lib\n\nimport \"log\"\n\nvar doWork = func() {}\n\n" +
	"func hit(secret string) {\n"

func runIssue1120Case(t *testing.T, name, body string) {
	t.Helper()
	content := issue1120Scaffold + body + "\n}\n"
	warnings := checkLoggingIntel("internal/lib/hit.go", "", content)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "sensitive") {
			found = true
		}
	}
	if !found {
		t.Errorf("%s: expected a sensitive_log_arg warning among %v", name, warnings)
	}
}

func TestIssue1120NonStatementLeadingFormsDetected(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"deferred call", "\tdefer log.Printf(\"done secret=%s\", secret)"},
		{"single-line if body", "\tif secret != \"\" { log.Printf(\"leaked=%s\", secret) }"},
		{"semicolon chain", "\tdoWork(); log.Printf(\"after secret=%s\", secret)"},
	} {
		runIssue1120Case(t, tc.name, tc.body)
	}
}

func TestIssue1120RegexUnit(t *testing.T) {
	mustMatch := []string{
		"log.Printf(\"a=%s\", tok)",
		"\t\tlogger.Info(\"hello\")",
		"defer log.Println(x)",
		"if err != nil { slog.Warn(err.Error()) }",
		"w(); logr.Log()",
	}
	for _, s := range mustMatch {
		if !goLogCallRe.MatchString(s) {
			t.Errorf("goLogCallRe must match: %q", s)
		}
	}
	mustNotMatch := []string{
		"catalogAPI.Print(\"x\")",
		"xlog.Info(\"y\")",
		"zapSugar.Infow()",
		"fmt.Sprintf(\"%s\", tok)",
	}
	for _, s := range mustNotMatch {
		if goLogCallRe.MatchString(s) {
			t.Errorf("goLogCallRe must not match receiver-tail/other-package idents: %q", s)
		}
	}
}

func TestIssue1120CatalogIdentifierNoFalsePositive(t *testing.T) {
	content := "package lib\n\nimport \"log\"\n\nvar catalogData = map[string]int{}\n\n" +
		"func look(secret string) {\n\t_ = catalogData\n\t_ = wordsCatalogTokenizer(secret)\n}\n"
	warnings := checkLoggingIntel("internal/lib/look.go", "", content)
	if len(warnings) != 0 {
		t.Fatalf("receiver-tail identifiers must stay silent; got %v", warnings)
	}
}

func TestIssue1124BraceInsideMessageNoEarlyExit(t *testing.T) {

	raw := "func init() { m := \"}\"; if bad { log.Fatal(\"init config broken\") }\n}\nfunc reg() {}\n"
	got := stripInitFuncs(raw)
	want := "\nfunc reg() {}\n"
	if got != want {
		t.Fatalf("FP-A strip mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if warnings := checkLoggingIntel("internal/lib/cfg.go", "", raw); len(warnings) != 0 {
		t.Fatalf("FP-A: init-body fatal must be stripped (no warnings); got %v", warnings)
	}
}

func TestIssue1124OpenBraceInsideMessageNoWedge(t *testing.T) {

	raw := "func init() { t := \"template{root={x}}\"; setup(t)\n}\n" +
		"func reg() { log.Fatal(\"should flag\") }\n"
	got := stripInitFuncs(raw)
	want := "\nfunc reg() { log.Fatal(\"should flag\") }\n"
	if got != want {
		t.Fatalf("FP-B strip mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	warnings := checkLoggingIntel("internal/lib/tmpl.go", "", raw)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Fatal") {
		t.Fatalf("FN guard: genuine fatal after wedged init must surface; got %v", warnings)
	}
}

func TestIssue1124EscapedQuoteThenBraceStripsCleanly(t *testing.T) {
	raw := "func init() { s := \"a\\\"}\"; work(s) }\nfunc keeper() { log.Fatal(\"keeper fail\") }\n"
	got := stripInitFuncs(raw)
	want := "\nfunc keeper() { log.Fatal(\"keeper fail\") }\n"
	if got != want {
		t.Fatalf("escaped-quote strip mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	warnings := checkLoggingIntel("internal/lib/k.go", "", raw)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Fatal") {
		t.Fatalf("escaped-literal case: keeper fatal must be flagged once; got %v", warnings)
	}
}

func TestIssue1124UnterminatedStringLeavesSourceUntouched(t *testing.T) {

	raw := "func init() { r := `raw { open \n\tkeepGoing() }\nfunc tail() { log.Fatal(\"tail\") }"
	got := stripInitFuncs(raw)
	if got != raw {
		t.Fatalf("unterminated literal must leave source untouched;\ngot:  %q\nwant: %q", got, raw)
	}
}

func TestIssue1124MultiInitStillAllStripped(t *testing.T) {

	raw := "func init() { a := \"}\"; x() }\nfunc init() { b := \"{\"; y() }\n" +
		"func reg() { log.Fatal(\"flagged\") }\n"
	got := stripInitFuncs(raw)
	if strings.Contains(got, "init()") || strings.Contains(got, "x()") || strings.Contains(got, "y()") {
		t.Fatalf("both init bodies must be stripped; got %q", got)
	}
	if !strings.Contains(got, "log.Fatal(\"flagged\")") {
		t.Fatalf("regular function must survive stripping; got %q", got)
	}
}

// ---- from zz_issue1142_test.go ----

func TestParamCountDelta_CommentInsertionAboveShiftsLines(t *testing.T) {

	oldContent := `package main

// existing header
func complex(a, b, c int, d, e string, f bool) {}
`
	newContent := `package main

// NEW comment inserted above - shifts the function down by one line

// existing header
func complex(a, b, c int, d, e string, f bool) {}
`
	warnings := checkExcessiveParams("test.go", oldContent, newContent)
	if len(warnings) != 0 {
		t.Errorf("line-shifted pre-existing function must not re-warn, got %d: %v", len(warnings), warnings)
	}
}

func TestParamCountDelta_LineDeletionAboveShiftsLines(t *testing.T) {

	oldContent := `package main

func helper() {}

// stale comment to delete below

func complex(a, b, c int, d, e string, f bool) {}
`
	newContent := `package main

func helper() {}

func complex(a, b, c int, d, e string, f bool) {}
`
	warnings := checkExcessiveParams("test.go", oldContent, newContent)
	if len(warnings) != 0 {
		t.Errorf("upward-shifted pre-existing function must not re-warn, got %d: %v", len(warnings), warnings)
	}
}

func TestParamCountDelta_ParamChangeStillWarns(t *testing.T) {

	oldContent := `package main
func complex(a, b, c int, d, e string) {}
`
	newContent := `package main
func complex(a, b, c int, d, e string, f bool) {}
`
	warnings := checkExcessiveParams("test.go", oldContent, newContent)
	if len(warnings) == 0 {
		t.Error("param count change on the same function should warn even without line movement")
	}
}

func TestPcFingerprint_PositionIndependent(t *testing.T) {
	a := paramCountInstance{funcName: "f", pos: token.Position{Line: 3}, count: 6,
		params: []string{"a", "b", "c", "d", "e", "f"}}
	b := paramCountInstance{funcName: "f", pos: token.Position{Line: 9}, count: 6,
		params: []string{"a", "b", "c", "d", "e", "f"}}
	if a.pcFingerprint() != b.pcFingerprint() {
		t.Errorf("same content at different positions must share fingerprint: %q vs %q",
			a.pcFingerprint(), b.pcFingerprint())
	}
	c := a
	c.count = 7
	if a.pcFingerprint() == c.pcFingerprint() {
		t.Error("different param counts must produce different fingerprints")
	}

	d := paramCountInstance{funcName: "f", pos: a.pos, count: 6,
		params: []string{"x", "b", "c", "d", "e", "f"}}
	if a.pcFingerprint() != d.pcFingerprint() {
		t.Errorf("pure param rename must not change fingerprint (#1184): %q vs %q",
			a.pcFingerprint(), d.pcFingerprint())
	}
	e := paramCountInstance{funcName: "f", pos: a.pos, count: 6,
		paramTs: []string{"int", "int", "int", "int", "int", "int"}}
	f2 := paramCountInstance{funcName: "f", pos: a.pos, count: 6,
		paramTs: []string{"int", "int", "int", "int", "int", "string"}}
	if e.pcFingerprint() == f2.pcFingerprint() {
		t.Error("different param types must produce different fingerprints (#1184)")
	}
}

func TestParamCountRegisteredInWriteIntegrityRegistry(t *testing.T) {
	registerAllChecks()
	found := false
	for _, chk := range allChecks {
		if chk.Name == "param-count" {
			found = true
			goLang := false
			for _, l := range chk.Langs {
				if l == LangGo {
					goLang = true
				}
			}
			if !goLang {
				t.Error("param-count entry must be restricted to LangGo")
			}
			break
		}
	}
	if !found {
		t.Fatal("param-count detector is not registered in the write integrity registry (#1142 dead-code defect)")
	}
}

// ---- from zz_issue1149_test.go ----

func TestIssue1149_SecondIdenticalClosureReported(t *testing.T) {
	old := `package p
func use() {
	handler := func(a, b, c, d, e, f int) int { return a + f }
	_ = handler
}`
	new := `package p
func use() {
	handler := func(a, b, c, d, e, f int) int { return a + f }
	_ = handler
	processor := func(a, b, c, d, e, f int) int { return b + c }
	_ = processor
}`
	warns := checkExcessiveParams("a.go", old, new)
	if len(warns) != 1 {
		t.Fatalf("new identical-signature closure must be reported once (old count consumed), got %d: %v", len(warns), warns)
	}
}

func TestIssue1149_SameNameMethodDifferentReceiverTypeReported(t *testing.T) {
	old := `package p
type Server struct{}
func (s *Server) handle(a, b, c, d, e int) {}
`
	new := `package p
type Server struct{}
type Client struct{}
func (s *Server) handle(a, b, c, d, e int) {}
func (s *Client) handle(a, b, c, d, e int) {}
`
	warns := checkExcessiveParams("a.go", old, new)
	if len(warns) != 1 {
		t.Fatalf("(s *Server) handle and (s *Client) handle must not collide on the receiver variable name; expected 1 new-instance warning, got %d: %v", len(warns), warns)
	}
}

func TestIssue1149_MultisetOldCountFullyConsumed(t *testing.T) {
	old := `package p
func use() {
	f1 := func(a, b, c, d, e, f int) int { return a }
	f2 := func(a, b, c, d, e, f int) int { return b }
	_, _ = f1, f2
}`
	new := old
	warns := checkExcessiveParams("a.go", old, new)
	if len(warns) != 0 {
		t.Fatalf("unchanged identical instances must stay silent, got %d: %v", len(warns), warns)
	}
}

func TestIssue1149_LineShiftStillSilent(t *testing.T) {
	old := `package p

func big(a, b, c, d, e int) {}
`
	new := `package p

// a comment inserted above shifts every position (#1142)
func big(a, b, c, d, e int) {}
`
	warns := checkExcessiveParams("a.go", old, new)
	if len(warns) != 0 {
		t.Fatalf("pure line shift must not re-report, got %d: %v", len(warns), warns)
	}
}

// ---- from zz_issue2132_test.go ----

func TestNormalizeCollapsesPluralLineRefs(t *testing.T) {
	a := "lines 3, 7: mixed tabs and spaces (2 occurrences)"
	b := "lines 4, 8: mixed tabs and spaces (2 occurrences)"
	if normalizeIntegrityMsg(a) != normalizeIntegrityMsg(b) {
		t.Fatal("plural line-ref shifts must normalize identically (P1: they surfaced as fake new problems)")
	}

	c := "lines 3, 7: mixed tabs and spaces"
	d := "lines 4, 8, 12: mixed tabs and spaces"
	if normalizeIntegrityMsg(c) != normalizeIntegrityMsg(d) {
		t.Fatal("list-length drift under line shift must collapse (position info)")
	}

	e := "(2 occurrences)"
	f := "(3 occurrences)"
	if normalizeIntegrityMsg(e) == normalizeIntegrityMsg(f) {
		t.Fatal("occurrence counts must survive normalization (#605 G4)")
	}
}

func TestMirrorWriteTimeGoFormat(t *testing.T) {
	raw := "package main\nfunc  main(){println(1)}\n"
	mirrored := mirrorWriteTimeGoFormat("x.go", raw)
	if mirrored == raw {
		t.Fatal("unformatted Go content must be mirrored to its gofmt form")
	}
	if mirrorWriteTimeGoFormat("x.py", raw) != raw {
		t.Fatal("non-Go paths pass through unchanged")
	}
	if mirrorWriteTimeGoFormat("x.go", "not valid go {") != "not valid go {" {
		t.Fatal("unparseable content passes through (same fallback as the tools)")
	}
}

func TestMismatchStillRunsChecks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.py")

	disk := "def f():\n\treturn 1\n \tx = 2\n"
	if err := os.WriteFile(p, []byte(disk), 0o644); err != nil {
		t.Fatal(err)
	}
	got := checkWriteIntegrity(p, "", "different planned content")
	if got == "" {
		t.Fatal("mismatch path must still report (was: silent skip)")
	}
	if !strings.Contains(got, "post-write mismatch") {
		t.Fatalf("mismatch notice missing: %q", got)
	}
}

// ---- from zz_issue2916_test.go ----

func TestIssue2916ZeroErrorsLineEndNotFailure(t *testing.T) {
	cases := []string{

		"ruff check .\nAll checks passed!\nFound 0 errors\n",

		"Found 0 errors  \n",

		"Lint finished: zero errors\n",

		"test result: ok. 5 passed; 0 failed; 0 ignored",
	}
	for _, c := range cases {
		if got, typ := containsFailureIndicator(c); got {
			t.Fatalf("#2916: passing summary classified as failure (%q): %.60s", typ, c)
		}
	}
}

func TestIssue2916NonzeroCountsStillFailures(t *testing.T) {
	cases := []struct {
		content string
		wantTyp string
	}{

		{"test result: FAILED. 3 passed; 10 failed; 0 ignored", "test/build failure"},
		{"Found 100 errors\n", "error in output"},
		{"golangci-lint: 20 errors\n5 warnings", "error in output"},

		{"internal/agent/foo.go:12: undefined: Bar", "error in output"},
	}
	for _, c := range cases {
		got, typ := containsFailureIndicator(c.content)
		if !got {
			t.Fatalf("#2916: real failure not detected: %s", c.content)
		}
		if c.wantTyp != "" && typ != c.wantTyp {
			t.Fatalf("failure type = %q, want %q (content: %s)", typ, c.wantTyp, c.content)
		}
	}
}

// ---- from zz_issue5018_test.go ----

// Issue #5018: the adversarial review gate is per-agent but
// collectAdversarialDiff ran a bare `git diff HEAD` over the whole shared
// working tree, so other agents' in-flight changes were attributed to this
// run. The diff must be scoped to RunStats.FilesEdited.

func gitCmd5018(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestIssue5018DiffScopedToEditedPaths(t *testing.T) {
	dir := t.TempDir()
	gitCmd5018(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "mine.go"), []byte("package p\n\nconst A = 1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "theirs.go"), []byte("package p\n\nconst B = 2\n"), 0o644)
	gitCmd5018(t, dir, "add", ".")
	gitCmd5018(t, dir, "commit", "-q", "-m", "base")

	// Simulate a shared tree: this agent edits mine.go, another agent edits
	// theirs.go and leaves an untracked leftover.
	os.WriteFile(filepath.Join(dir, "mine.go"), []byte("package p\n\nconst A = 2\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "theirs.go"), []byte("package p\n\nconst B = 99\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "mynew.go"), []byte("package p\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "theirleftover.txt"), []byte("junk\n"), 0o644)

	a := &Agent{}
	a.SetWorkingDir(dir)

	diff := a.collectAdversarialDiff([]string{"mine.go", "mynew.go"})
	if !strings.Contains(diff, "const A = 2") {
		t.Fatalf("scoped diff must contain this run's edit to mine.go:\n%s", diff)
	}
	if strings.Contains(diff, "const B = 99") {
		t.Fatalf("scoped diff must NOT attribute another agent's theirs.go edit (#5018):\n%s", diff)
	}
	if !strings.Contains(diff, "mynew.go") {
		t.Fatalf("scoped diff must list this run's untracked mynew.go:\n%s", diff)
	}
	if strings.Contains(diff, "theirleftover.txt") {
		t.Fatalf("scoped diff must NOT list another agent's untracked leftover (#5018):\n%s", diff)
	}
}

func TestIssue5018WholeTreeFallbackWhenNoPaths(t *testing.T) {
	dir := t.TempDir()
	gitCmd5018(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "x.go"), []byte("package p\n\nconst X = 1\n"), 0o644)
	gitCmd5018(t, dir, "add", ".")
	gitCmd5018(t, dir, "commit", "-q", "-m", "base")
	os.WriteFile(filepath.Join(dir, "x.go"), []byte("package p\n\nconst X = 2\n"), 0o644)

	a := &Agent{}
	a.SetWorkingDir(dir)

	// Empty path list keeps the historical whole-tree behavior.
	diff := a.collectAdversarialDiff(nil)
	if !strings.Contains(diff, "const X = 2") {
		t.Fatalf("unscoped diff must still include the edit:\n%s", diff)
	}
}

func TestUntrackedLineInPaths(t *testing.T) {
	wd := t.TempDir()
	paths := []string{"a.go", "pkg"}
	cases := []struct {
		line string
		want bool
	}{
		{"?? a.go", true},
		{"?? pkg/file.go", true},
		{"?? pkgx/file.go", false}, // prefix must not match past a path separator
		{"?? other.go", false},
		{"?? ", false},
		{"M  a.go", false}, // not an untracked line
	}
	for _, tc := range cases {
		if got := untrackedLineInPaths(wd, tc.line, paths); got != tc.want {
			t.Errorf("untrackedLineInPaths(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// ---- from zz_issue533_test.go ----

func TestIssue533_PrintfLineDriftNoReReport(t *testing.T) {
	oldSrc := `package main

import "fmt"

func use(n int) {
	fmt.Printf("%d %d\n", n) // pre-existing verb-count issue at line 7
}
`

	newSrc := `package main

import "fmt"

func use(n int) {
	_ = "unrelated"
	fmt.Printf("%d %d\n", n) // same issue, now drifted to line 8
}
`
	warnings := checkPrintfFormat("test.go", oldSrc, newSrc)
	if len(warnings) != 0 {
		t.Fatalf("line drift must not re-report pre-existing printf issue, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue533_PrintfReplacementStillDetected(t *testing.T) {
	oldSrc := `package main

import "log"

func f(u string) { log.Printf(u) }
`
	newSrc := `package main

import "log"

func f(u string) { log.Print(u) }
func g(v string) { log.Printf(v) }
`
	warnings := checkPrintfFormat("test.go", oldSrc, newSrc)
	if len(warnings) == 0 {
		t.Fatal("replacing one printf bug with a different one must still be reported (#172)")
	}
	if len(warnings) != 1 {
		t.Fatalf("expected exactly 1 fresh warning, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "non-constant") {
		t.Fatalf("expected nonconstant-format warning, got: %s", warnings[0])
	}
}

func TestIssue533_PrintfStarWidthOK(t *testing.T) {
	src := `package main

import "fmt"

func use(w int, v int) {
	fmt.Printf("%*d\n", w, v) // star consumes the width argument: valid
}
`
	warnings := checkPrintfFormat("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("star-width format must not warn, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue533_PrintfStarWidthPrecisionOK(t *testing.T) {
	src := `package main

import "fmt"

func use(w int, p int, f float64) {
	fmt.Printf("%*.*f\n", w, p, f) // width star + precision star: 3 args
}
`
	warnings := checkPrintfFormat("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("star width+precision format must not warn, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue533_PrintfStarWidthMissingArgStillWarns(t *testing.T) {
	src := `package main

import "fmt"

func use(v int) {
	fmt.Printf("%*d\n", v) // star needs an argument: genuinely wrong
}
`
	warnings := checkPrintfFormat("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("star-width with missing argument must warn once, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "format string has") {
		t.Fatalf("expected verb-count warning, got: %s", warnings[0])
	}
}

func TestIssue533_PrintfLiteralConcatOK(t *testing.T) {
	src := `package main

import "fmt"

func use(n int) {
	fmt.Printf("count: "+"%d\n", n) // compile-time constant concatenation
}
`
	warnings := checkPrintfFormat("test.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("literal-concat format must not warn, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue533_PrintfLiteralConcatVerbMismatchStillWarns(t *testing.T) {
	src := `package main

import "fmt"

func use(n int) {
	fmt.Printf("count: "+"%d %d\n", n) // 2 verbs but 1 arg: genuinely wrong
}
`
	warnings := checkPrintfFormat("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("literal-concat verb mismatch must warn once, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue533_PrintfVariableConcatStillWarns(t *testing.T) {
	src := `package main

import "fmt"

func use(prefix string, n int) {
	fmt.Printf(prefix+"%d\n", n) // prefix is variable: injection risk
}
`
	warnings := checkPrintfFormat("test.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("variable-concat format must warn once, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "non-constant") {
		t.Fatalf("expected nonconstant-format warning, got: %s", warnings[0])
	}
}

func TestIssue533_NilDerefValueGuardOK(t *testing.T) {
	code := `package main

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		return 0
	}
	if v == nil { // explicit value guard: standard defensive pattern
		return 0
	}
	return v.Field
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result != "" {
		t.Fatalf("explicit v==nil terminating guard must clear risk, got: %s", result)
	}
}

func TestIssue533_NilDerefValueGuardPanicOK(t *testing.T) {
	code := `package main

import "fmt"

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		return 0
	}
	if v == nil {
		panic("nil result")
	}
	return v.Field
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result != "" {
		t.Fatalf("v==nil panic guard must clear risk, got: %s", result)
	}
}

func TestIssue533_NilDerefValueGuardNonTerminatingStillWarns(t *testing.T) {
	code := `package main

import "fmt"

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	_ = err
	if v == nil { // non-terminating: does not prove anything afterwards
		fmt.Println("nil")
	}
	return v.Field // guard fell through: v may still be nil
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result == "" {
		t.Fatal("non-terminating v==nil guard must still warn")
	}
	if !strings.Contains(result, "'v'") {
		t.Fatalf("expected warning about 'v', got: %s", result)
	}
}

func TestIssue533_NilDerefValueNotNilBodySafe(t *testing.T) {
	code := `package main

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		return 0
	}
	if v != nil {
		return v.Field // safe: v verified non-nil in this branch
	}
	return 0
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result != "" {
		t.Fatalf("deref inside v!=nil branch must not warn, got: %s", result)
	}
}

func TestIssue533_NilDerefFallbackReassignOK(t *testing.T) {
	code := `package main

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		v = &Result{Field: 7} // fallback: v cannot be nil afterwards
	}
	return v.Field
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result != "" {
		t.Fatalf("fallback reassignment must clear nil risk, got: %s", result)
	}
}

func TestIssue533_NilDerefExplicitNilAssignStillWarns(t *testing.T) {
	code := `package main

import "fmt"

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		v = nil // still nil: the risk must survive
	}
	return v.Field
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result == "" {
		t.Fatal("v = nil assignment must keep the nil-deref warning")
	}
}

func TestIssue533_NilDerefSelfRefReassignStillWarns(t *testing.T) {
	code := `package main

import "fmt"

type Node struct{ Next *Node }

func get() (*Node, error) { return nil, nil }

func use() *Node {
	v, err := get()
	if err != nil {
		v = v.Next // reads v itself: not a non-null fallback
	}
	return v.Next
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result == "" {
		t.Fatal("v = v.Next assignment must keep the nil-deref warning")
	}
}

func TestIssue533_NilDerefReassignInsideErrNilBranchStillWarns(t *testing.T) {
	code := `package main

import "fmt"

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err == nil {
		v = &Result{Field: 7} // only non-nil in THIS branch
		_ = v.Field
	}
	fmt.Println(v.Field) // outside: v may still be nil
	return 0
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result == "" {
		t.Fatal("reassignment inside err==nil branch must not clear risk outside it")
	}
	if !strings.Contains(result, "'v'") {
		t.Fatalf("expected warning about 'v', got: %s", result)
	}
}

func TestIssue533_NilDerefFallbackNewOK(t *testing.T) {
	code := `package main

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		v = new(Result) // non-null fallback
	}
	return v.Field
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result != "" {
		t.Fatalf("new(T) fallback must clear nil risk, got: %s", result)
	}
}

func TestIssue533_NilDerefCallReassignStillWarns(t *testing.T) {
	code := `package main

import "fmt"

type Result struct{ Field int }

func other() *Result { return nil }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	if err != nil {
		v = other() // may still be nil
	}
	return v.Field
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result == "" {
		t.Fatal("plain-call reassignment must keep the nil-deref warning")
	}
}

func TestIssue533_NilDerefNoGuardStillWarns(t *testing.T) {
	code := `package main

import "fmt"

type Result struct{ Field int }

func get() (*Result, error) { return nil, nil }

func use() int {
	v, err := get()
	fmt.Println(v.Field) // no guard at all
	return 0
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result == "" {
		t.Fatal("unguarded dereference must still warn")
	}
}

// ---- from zz_issue572_test.go ----

func TestIssue572_SuppressionScopedAllowsRuleNumber(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("suppression-directives")
	if c == nil {
		t.Fatal("suppression-directives not registered")
	}

	testCases := []struct {
		name       string
		filePath   string
		lang       Language
		oldContent string
		newContent string
		shouldFire bool
	}{
		{
			name:       "Go nolint with specific rule (should NOT fire)",
			filePath:   "foo.go",
			lang:       LangGo,
			oldContent: "func f() {}",
			newContent: "func f() {} //nolint:errcheck",
			shouldFire: false,
		},
		{
			name:       "Go nolint bare (should fire)",
			filePath:   "foo.go",
			lang:       LangGo,
			oldContent: "func f() {}",
			newContent: "func f() {} //nolint",
			shouldFire: true,
		},
		{
			name:       "Python noqa with code (should NOT fire)",
			filePath:   "foo.py",
			lang:       LangPython,
			oldContent: "def f(): pass",
			newContent: "def f(): pass  # noqa: E501",
			shouldFire: false,
		},
		{
			name:       "Python noqa bare (should fire)",
			filePath:   "foo.py",
			lang:       LangPython,
			oldContent: "def f(): pass",
			newContent: "def f(): pass  # noqa",
			shouldFire: true,
		},
		{
			name:       "Python type:ignore with comment (should NOT fire)",
			filePath:   "foo.py",
			lang:       LangPython,
			oldContent: "def f(): pass",
			newContent: "def f(): x: int = 'foo'  # type: ignore[assignment]",
			shouldFire: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			warnings := c.Run(CheckContext{
				FilePath:   tc.filePath,
				OldContent: tc.oldContent,
				NewContent: tc.newContent,
				Lang:       tc.lang,
			})
			if tc.shouldFire && len(warnings) == 0 {
				t.Errorf("Expected warnings but got none")
			}
			if !tc.shouldFire && len(warnings) > 0 {
				t.Errorf("Unexpected warnings: %v", warnings)
			}
		})
	}
}

func TestIssue572_SuppressionMarkdownProseIgnored(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("suppression-directives")
	if c == nil {
		t.Fatal("suppression-directives not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "README.md",
		OldContent: "",
		NewContent: "You can use //nolint to suppress warnings",
		Lang:       LangAny,
	})
	if len(warnings) > 0 {
		t.Errorf("Prose mention in Markdown should not fire, got: %v", warnings)
	}

	warnings = c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: "",
		NewContent: "func f() {} //nolint",
		Lang:       LangGo,
	})
	if len(warnings) == 0 {
		t.Error("Bare //nolint in Go file should fire")
	}
}

func TestIssue572_SuppressionLangAnyIgnored(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("suppression-directives")
	if c == nil {
		t.Fatal("suppression-directives not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "foo.unknown",
		OldContent: "",
		NewContent: "# rubocop:disable all",
		Lang:       0,
	})
	if len(warnings) > 0 {
		t.Errorf("Language-bound pattern should not fire on unknown extension, got: %v", warnings)
	}
}

func TestIssue572_PlaceholderLineDriftFixed(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("placeholder-code")
	if c == nil {
		t.Fatal("placeholder-code not registered")
	}

	oldContent := `package foo

func f() {
	// TODO: implement this
	fmt.Println("hello")
}`

	newContent := `package foo

const x = 1

func f() {
	// TODO: implement this
	fmt.Println("hello")
}`

	warnings := c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: oldContent,
		NewContent: newContent,
		Lang:       LangGo,
	})
	if len(warnings) > 0 {
		t.Errorf("Pre-existing TODO with line drift should not fire, got: %v", warnings)
	}

	newContentWithNewTodo := `package foo

func f() {
	// TODO: implement this
	// TODO: implement this logic here
	fmt.Println("hello")
}`

	warnings = c.Run(CheckContext{
		FilePath:   "foo.go",
		OldContent: oldContent,
		NewContent: newContentWithNewTodo,
		Lang:       LangGo,
	})
	if len(warnings) == 0 {
		t.Error("New vague TODO should fire")
	}
}

func TestIssue572_HardcodedDataTablesAllowed(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("hardcoded-output")
	if c == nil {
		t.Fatal("hardcoded-output not registered")
	}

	testCases := []struct {
		name       string
		newContent string
		shouldFire bool
	}{
		{
			name: "monthNames table should NOT fire",
			newContent: `package foo

var monthNames = []string{
	"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}`,
			shouldFire: false,
		},
		{
			name: "httpStatusText table should NOT fire",
			newContent: `package foo

var httpStatusText = map[int]string{
	200: "OK",
	201: "Created",
	204: "No Content",
	400: "Bad Request",
	404: "Not Found",
	500: "Internal Server Error",
}`,
			shouldFire: false,
		},
		{
			name: "currencySymbols table should NOT fire",
			newContent: `package foo

var currencySymbols = map[string]string{
	"USD": "$",
	"EUR": "€",
	"GBP": "£",
	"JPY": "¥",
	"CNY": "¥",
}`,
			shouldFire: false,
		},
		{
			name: "Lookup table with function name should still fire",
			newContent: `func process(input string) string {
	m := map[string]string{
		"a": "1",
		"b": "2",
		"c": "3",
		"d": "4",
		"e": "5",
	}
	return m[input]
}`,
			shouldFire: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			warnings := c.Run(CheckContext{
				FilePath:   "foo.go",
				OldContent: "",
				NewContent: tc.newContent,
				Lang:       LangGo,
			})
			if tc.shouldFire && len(warnings) == 0 {
				t.Error("Expected warnings but got none")
			}
			if !tc.shouldFire && len(warnings) > 0 {
				t.Errorf("Unexpected warnings: %v", warnings)
			}
		})
	}
}

func TestIssue572_HardcodedPythonSingleQuoteFixed(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("hardcoded-output")
	if c == nil {
		t.Fatal("hardcoded-output not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "foo.py",
		OldContent: "",
		NewContent: `LOOKUP = {
	'input1': 'output1',
	'input2': 'output2',
	'input3': 'output3',
	'input4': 'output4',
	'input5': 'output5',
}`,
		Lang: LangPython,
	})
	if len(warnings) == 0 {
		t.Error("Python single-quoted dict should fire")
	}
	if !strings.Contains(strings.Join(warnings, " "), "hardcoded") {
		t.Error("Warning should mention 'hardcoded'")
	}
}

func TestIssue572_AssertionSkipAllowed(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("assertion-presence")
	if c == nil {
		t.Fatal("assertion-presence not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "foo_test.go",
		OldContent: "",
		NewContent: `package foo

import "testing"

func TestRequiresDocker(t *testing.T) {
	if os.Getenv("DOCKER_HOST") == "" {
		t.Skip("requires docker")
	}
	// ... actual test logic
}`,
		Lang: LangGo,
	})
	if len(warnings) > 0 {
		t.Errorf("t.Skip should not be flagged as hollow test, got: %v", warnings)
	}

	warnings = c.Run(CheckContext{
		FilePath:   "foo_test.go",
		OldContent: "",
		NewContent: `package foo

import "testing"

func TestRequiresDockerf(t *testing.T) {
	if os.Getenv("DOCKER_HOST") == "" {
		t.Skipf("requires docker: %s", "not available")
	}
}`,
		Lang: LangGo,
	})
	if len(warnings) > 0 {
		t.Errorf("t.Skipf should not be flagged as hollow test, got: %v", warnings)
	}
}

func TestIssue572_AssertionExpectRecognized(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("assertion-presence")
	if c == nil {
		t.Fatal("assertion-presence not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "foo_test.go",
		OldContent: "",
		NewContent: `package foo

import (
	"testing"

	. "github.com/onsi/gomega"
)

func TestWithGomega(t *testing.T) {
	g := NewWithT(t)
	g.Expect(1).To(Equal(1))
}`,
		Lang: LangGo,
	})
	if len(warnings) > 0 {
		t.Errorf("gomega Expect().To() should be recognized, got: %v", warnings)
	}
}

func TestIssue572_AssertionTPStillFires(t *testing.T) {
	ensureRegistryInited()
	c := findCheck("assertion-presence")
	if c == nil {
		t.Fatal("assertion-presence not registered")
	}

	warnings := c.Run(CheckContext{
		FilePath:   "foo_test.go",
		OldContent: "",
		NewContent: `package foo

import "testing"

func TestDiscardsData(t *testing.T) {
	result := someFunction()
	// Data is constructed but never verified
}`,
		Lang: LangGo,
	})
	if len(warnings) == 0 {
		t.Error("Hollow test without assertions should fire")
	}

	warnings = c.Run(CheckContext{
		FilePath: "foo_test.go",
		OldContent: `package foo

import "testing"

func TestRegression(t *testing.T) {
	result := someFunction()
	if result != expected {
		t.Errorf("got %v, want %v", result, expected)
	}
}`,
		NewContent: `package foo

import "testing"

func TestRegression(t *testing.T) {
	result := someFunction()
	// Assertion removed - hollow test
}`,
		Lang: LangGo,
	})
	if len(warnings) == 0 {
		t.Error("Regression (assertion removal) should fire")
	}
}

// ---- from zz_issue_r402_test.go ----

func TestGuidanceTagClustersByFirstLine(t *testing.T) {
	got := guidanceTag("## Attention Fragmentation Detected\nbody details here")
	if got != "Attention Fragmentation Detected" {
		t.Fatalf("markdown header not stripped: %q", got)
	}
	long := strings.Repeat("字", 100)
	tag := guidanceTag(long + "\nsecond line")
	if want := strings.Repeat("字", guidanceTagMaxRunes); tag != want {
		t.Fatalf("rune cap: got %d runes, want %d", len([]rune(tag)), guidanceTagMaxRunes)
	}
	if guidanceTag("") != "" {
		t.Fatalf("empty text should tag empty")
	}
}

func TestGuidanceStatsRecordNoDoubleCount(t *testing.T) {
	st := guidanceRunStats{}
	st.record("a", true)
	st.record("a", true)
	st.record("a", false)
	got := st["a"]
	if got.Delivered != 2 || got.Suppressed != 1 {
		t.Fatalf("want delivered=2 suppressed=1, got %+v", got)
	}
}

func TestFlushGuidanceStatsAppendsJSONL(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{guidanceStats: guidanceRunStats{}}
	a.SetWorkingDir(dir)
	a.guidanceStats.record("Detector A", true)
	a.guidanceStats.record("Detector A", true)
	a.guidanceStats.record("Detector A", false)
	a.flushGuidanceStats()

	f, err := os.Open(filepath.Join(dir, ".ggcode/memory/guidance-stats.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			lines = append(lines, sc.Text())
		}
	}
	if len(lines) != 1 {
		t.Fatalf("want 1 JSONL line per tag, got %d", len(lines))
	}
	for _, want := range []string{`"tag":"Detector A"`, `"delivered":2`, `"suppressed":1`} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("line %q missing %s", lines[0], want)
		}
	}

	a.guidanceStats = guidanceRunStats{}
	a.guidanceStats.record("Detector B", true)
	a.flushGuidanceStats()
	data, _ := os.ReadFile(filepath.Join(dir, ".ggcode/memory/guidance-stats.jsonl"))
	if n := strings.Count(string(data), "\n"); n != 2 {
		t.Fatalf("append semantics: want 2 lines total, got %d", n)
	}
}

func TestFlushGuidanceStatsNoopWhenEmptyOrNoDir(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{guidanceStats: guidanceRunStats{}}
	a.flushGuidanceStats()
	if _, err := os.Stat(filepath.Join(dir, ".ggcode")); !os.IsNotExist(err) {
		t.Fatalf("empty stats must not create anything, err=%v", err)
	}
	a2 := &Agent{guidanceStats: guidanceRunStats{}}
	a2.guidanceStats.record("x", true)
	a2.flushGuidanceStats()
}
