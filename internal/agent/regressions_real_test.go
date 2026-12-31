// real regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- from zz_fin725_726_test.go ----

func TestYAMLDuplicateKeysBlockScalarNoFalsePositive(t *testing.T) {

	yaml := `name: CI
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - name: Deploy
        run: |
          echo "Phase 1: build"
          echo "Phase 2: test"
          echo "Phase 1: build again"
`
	if w := validateYAML("ci.yml", yaml); w != "" {
		t.Errorf("block scalar body misparsed as duplicate keys: %q", w)
	}
}

func TestYAMLDuplicateKeysFoldedAndModifiers(t *testing.T) {
	variants := map[string]string{
		"literal":        "run: |\n  echo hi\n",
		"folded":         "run: >\n  echo hi\n",
		"strip":          "run: |-\n  echo hi\n",
		"keep":           "run: |+\n  echo hi\n\n",
		"explicit-ind":   "run: |2\n    echo hi\n",
		"ind-then-chomp": "run: >2-\n    echo hi\n",
	}
	for name, y := range variants {
		if w := validateYAML("v.yml", "a: 1\n"+y); w != "" {
			t.Errorf("%s: block scalar body misparsed: %q", name, w)
		}
	}
}

func TestYAMLDuplicateKeysOneSpaceIndent(t *testing.T) {

	yaml := `top:
 a: 1
 b: 2
a: 3
`

	if w := validateYAML("x.yml", yaml); w != "" {
		t.Errorf("1-space indent misreported as duplicate keys: %q", w)
	}
}

func TestYAMLDuplicateKeysRealDuplicatesStillWarn(t *testing.T) {
	yaml := `name: first
on: push
name: second
`
	w := validateYAML("x.yml", yaml)
	if !strings.Contains(w, "already defined") {
		t.Errorf("validateYAML must warn on real duplicates, got: %q", w)
	}

	nested := `a:
  b: 1
  b: 2
`
	if w := validateYAML("n.yml", nested); !strings.Contains(w, "already defined") {
		t.Errorf("nested duplicate key not detected: %q", w)
	}

	levels := `a:
  b: 1
c:
  b: 2
`
	if w := validateYAML("l.yml", levels); w != "" {
		t.Errorf("same key at different levels misreported: %q", w)
	}
}

func TestHTTPPlaintextIPv6(t *testing.T) {

	w := checkHTTPPlaintext("main.go", "", `u := "http://[2001:db8::1]/api"`)
	if len(w) == 0 {
		t.Error("public IPv6 plaintext HTTP not flagged")
	}

	if w := checkHTTPPlaintext("main.go", "", `u := "http://[::1]:8080/x"`); len(w) != 0 {
		t.Errorf("[::1] not exempted: %v", w)
	}
}

func TestHTTPPlaintextIPv4AndDomainUnchanged(t *testing.T) {
	if w := checkHTTPPlaintext("main.go", "", `u := "http://93.184.216.34/api"`); len(w) == 0 {
		t.Error("public IPv4 plaintext HTTP not flagged")
	}
	if w := checkHTTPPlaintext("main.go", "", `u := "http://api.example.com/v1"`); len(w) == 0 {
		t.Error("domain plaintext HTTP not flagged")
	}
	if w := checkHTTPPlaintext("main.go", "", `u := "http://localhost:3000/dev"`); len(w) != 0 {
		t.Error("localhost not exempted")
	}
	if w := checkHTTPPlaintext("main.go", "", `u := "http://127.0.0.1:8080/x"`); len(w) != 0 {
		t.Error("127.0.0.1 not exempted")
	}
}

// ---- from zz_issue1126_1130_test.go ----

const issue1126NestedSkip = `package main

func run(items []string) map[string]string {
	m := make(map[string]string)
	for _, it := range items {
		if it != "" {
			for _, c := range it {
				if c == 'x' {
					m[it] = string(c)
				}
			}
		}
	}
	return m
}
`

func TestMapPreallocNestedConditionalSkipDetected_Issue1126(t *testing.T) {
	result := strings.Join(checkMapPrealloc("test.go", "", issue1126NestedSkip), "\n")
	if result != "" {
		t.Fatalf("#1126: expected no hint (map writes are guarded by nested ifs), got: %s", result)
	}
}

func TestMapPreallocUnconditionalWriteStillFlags_Issue1126(t *testing.T) {
	code := `package main

func run(items []string) map[string]string {
	m := make(map[string]string)
	for _, it := range items {
		m[it] = strings.ToUpper(it)
	}
	return m
}
`
	result := strings.Join(checkMapPrealloc("test.go", "", code), "\n")
	if result == "" {
		t.Fatal("#1126: unconditional fill should still produce a hint")
	}
}

func TestNilDerefBlockExitClearsRiskRealWalker_Issue1127(t *testing.T) {
	code := `package main

import "fmt"

type Item struct{ Name string }

func src1() (*Item, error) { return nil, fmt.Errorf("e1") }
func src2() (*Item, error) { return &Item{Name: "ok"}, nil }

func use() {
	{
		a, err := src1()
		fmt.Println(a.Name) // BUG: unguarded deref inside inner block
		_ = err
	}
	fmt.Println("between blocks")
	b, err2 := src2()
	if err2 != nil {
		return
	}
	fmt.Println(b.Name) // SAFE: b checked and unrelated to a
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	warnCount := strings.Count(result, "[nil-deref-after-error]")
	if warnCount != 1 {
		t.Fatalf("#1127: want exactly 1 warning (only 'a'), got %d: %s", warnCount, result)
	}
	if !strings.Contains(result, "a") {
		t.Fatalf("#1127: warning should reference 'a', got: %s", result)
	}
}

func TestNilDerefNestedClosureKeepsOwnScope_Issue1127(t *testing.T) {
	code := `package main

import "fmt"

type Pair struct{ Key string }

func gen() (*Pair, error) { return nil, fmt.Errorf("gen") }

func outer() {
	h := func() {
		p, err := gen()
		if err != nil {
			return
		}
		fmt.Println(p.Key)
	}
	h()

	q, err2 := gen()
	if err2 != nil {
		return
	}
	fmt.Println(q.Key) // SAFE: own guard; closure state must not interfere
}
`
	result := checkNilDerefAfterError("test.go", "", code)
	if result != "" {
		t.Fatalf("#1127: safe pattern flagged after walker rewrite: %s", result)
	}
}

const issue1128Base = `package main

import "fmt"

type Result struct {
	Field string
}

func process() (*Result, error) {
	return nil, fmt.Errorf("fail")
}
`

const issue1128WithPad = `package main

import "fmt"

// new explanatory comment block added above the logic
// spanning several lines to shift everything below
type Result struct {
	Field string
}

func process() (*Result, error) {
	return nil, fmt.Errorf("fail")
}
`

const issue1128Use = `
func use() {
	r, err := process()
	fmt.Println(r.Field)
}
`

func TestNilDerefDeltaKeyIgnoresLineShiftAbove_Issue1128(t *testing.T) {
	codeOld := issue1128WithPad + issue1128Use
	codeNew := issue1128Base + issue1128Use

	first := checkNilDerefAfterError("test.go", "", codeNew)
	if first == "" {
		t.Fatal("#1128: baseline content must produce a warning first")
	}

	repeat := checkNilDerefAfterError("test.go", codeOld, codeNew)
	if repeat != "" {
		t.Fatalf("#1128: line shift above must not resurrect suppressed warning, got: %s", repeat)
	}
}

func TestNilDerefDeltaKeyStillReportsGenuinelyNewSite_Issue1128(t *testing.T) {
	codeOld := issue1128Base + "\nfunc use(r *Result) {\n\tr.Field = \"x\"\n}\n"
	codeNew := issue1128Base + `
func extra() {
	r2, err := process()
	_ = r2.Field // genuinely new unsafe deref
	_ = err
}
`
	got := checkNilDerefAfterError("test.go", codeOld, codeNew)
	if got == "" || !strings.Contains(got, "r2") {
		t.Fatalf("#1128: a new dereference site must still be reported, got: %q", got)
	}
}

func TestNilMapWriteBeforeMakeReported_Issue1129(t *testing.T) {
	code := `package main

func broken() {
	var m map[string]int
	m["count"] = 1   // PANIC: assignment to entry in nil map happens BEFORE make
	m = make(map[string]int)
	m["other"] = 2   // safe
}
`
	result := checkNilMapWrite("test.go", "", code)
	if result == "" {
		t.Fatal("#1129: write-before-make panic site must be reported")
	}
	if !strings.Contains(result, "m") {
		t.Fatalf("#1129: report should reference map 'm', got: %s", result)
	}
	if n := strings.Count(result, "[nil-map-write]"); n != 1 {
		t.Fatalf("#1129: exactly 1 site expected (the pre-make write), got %d: %s", n, result)
	}
}

func TestNilMapWriteMakeFirstStillSilent_Issue1129(t *testing.T) {
	code := `package main

func fine() {
	var m map[string]int
	m = make(map[string]int)
	m["ok"] = 1
}
`
	result := checkNilMapWrite("test.go", "", code)
	if result != "" {
		t.Fatalf("#1129: make-before-write must stay silent, got: %s", result)
	}
}

func TestNilMapWriteAfterResetToNilReported_Issue1130(t *testing.T) {
	code := `package main

func resetThenBreak(flag bool) {
	var m map[string]int
	m["first"] = 1          // PANIC #1
	m = make(map[string]int)
	m["second"] = 2         // safe
	if flag {
		m = nil             // revoke initialization (#1130)
	}
	m["third"] = 3          // PANIC #2: back to nil map
}
`
	result := checkNilMapWrite("test.go", "", code)
	if result == "" {
		t.Fatal("#1130: writes after m = nil reset must be reported")
	}
	if n := strings.Count(result, "- test.go:"); n < 2 {
		t.Fatalf("#1130: both panic sites expected (got %d): %s", n, result)
	}
}

// ---- from zz_issue1159_test.go ----

func phantomIssue1159Run(t *testing.T, tool string, input string) map[string]bool {
	t.Helper()
	st := newPhantomVerifyState()
	st.recordToolCall(tool, input, false)
	return st.categoriesRun
}

func TestPhantomIssue1159BareBuildSystemInvocationsArmNothing(t *testing.T) {
	cases := []string{
		"make",
		"make clean",
		"rm -rf /tmp/x && make",
		"git status; make; git log --oneline | head -5",
		"npm run dev",
		"npm install",
		"yarn start",
	}
	for _, cmd := range cases {
		cats := phantomIssue1159Run(t, "run_command", "command: "+cmd)
		if len(cats) != 0 {
			t.Errorf("command %q armed categories %v, want none", cmd, cats)
		}
	}
}

func TestPhantomIssue1159MakeVerifyTargetsStillArm(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{"make test", phantomCatTest},
		{"gmake e2e", phantomCatTest},
		{"make build", phantomCatBuild},
		{"make lint", phantomCatLint},
		{"mingw32-make test", phantomCatTest},
	}
	for _, tc := range cases {
		cats := phantomIssue1159Run(t, "run_command", tc.cmd)
		if !cats[tc.want] {
			t.Errorf("%q must arm %q, got %v", tc.cmd, tc.want, cats)
		}
	}
}

func TestPhantomIssue1159NpmAndJvmTargetsFollowWhitelist(t *testing.T) {
	cases := []struct {
		cmd   string
		check func(map[string]bool) bool
	}{
		{"npm run test", func(c map[string]bool) bool { return c[phantomCatTest] }},
		{"pnpm run lint", func(c map[string]bool) bool { return c[phantomCatLint] }},
		{"npm install", func(c map[string]bool) bool { return len(c) == 0 }},
		{"cargo check --workspace", func(c map[string]bool) bool { return !c[phantomCatBuild] }},
		{"./gradlew assembleDebug", func(c map[string]bool) bool { return len(c) == 0 }},
		{"mvn clean package", func(c map[string]bool) bool { return len(c) == 0 }},
	}
	for _, tc := range cases {
		got := tc.check(phantomIssue1159Run(t, "run_command", tc.cmd))
		if !got {
			t.Errorf("classification wrong for %q", tc.cmd)
		}
	}
}

func TestPhantomIssue1159MidlineQuotedGoTestDoesNotArm(t *testing.T) {

	for _, cmd := range []string{
		`grep -rn "go test" .`,
		`echo 'remember to go test ./...' > NOTES.md`,
		`echo clang-tidy comes later`,
	} {
		cats := phantomIssue1159Run(t, "run_command", cmd)
		if len(cats) != 0 {
			t.Errorf("non-execution text %q armed %v, want none", cmd, cats)
		}
	}
}

func TestPhantomIssue1159RealVerificationsStillArm(t *testing.T) {
	type row struct {
		cmd  string
		want string
	}
	rows := []row{
		{"go build ./...", phantomCatBuild},
		{"cd /tmp && go vet ./...", phantomCatLint},
		{"go test ./internal/agent/ -count=1", phantomCatTest},
	}
	for _, r := range rows {
		cats := phantomIssue1159Run(t, "run_command", r.cmd)
		if !cats[r.want] {
			t.Errorf("command %q must arm %q, got %v", r.cmd, r.want, cats)
		}
	}
}

func TestPhantomIssue1159TestImpliesCompileAndTypecheck(t *testing.T) {

	cats := phantomIssue1159Run(t, "run_command", "go test ./...")
	for _, c := range []string{phantomCatTest, phantomCatCompile, phantomCatTypecheck} {
		if !cats[c] {
			t.Errorf("go test must also arm %q, got %v", c, cats)
		}
	}
}

func TestPhantomIssue1159FailedCommandDoesNotArm(t *testing.T) {
	st := newPhantomVerifyState()
	st.recordToolCall("run_command", "go build ./...", true)
	if len(st.categoriesRun) != 0 {
		t.Errorf("failed verification must not arm categories, got %v", st.categoriesRun)
	}
}

func TestPhantomIssue1159NonCommandToolsUnaffected(t *testing.T) {

	cats := phantomIssue1159Run(t, "write_file", "docs about how to go test things and make targets")
	if cats[phantomCatTest] || cats[phantomCatBuild] {
		t.Errorf("write_file payload leaked into classification: %v", cats)
	}

	cats = phantomIssue1159Run(t, "ci_status", "{}")
	if len(cats) != 0 && !cats[phantomCatCI] {
		t.Errorf("unexpected categories for ci_status: %v", cats)
	}
}

// ---- from zz_issue1178_test.go ----

func TestIssue1178_FixateDoesNotFabricateFixCategory(t *testing.T) {
	s := newReasonActionState()
	text := "Let me fixate on the diff. I'll run the tests shortly."

	if hint := s.checkAlignment(text, []toolCallInfo{{Name: "edit_file"}}); hint != "" {
		t.Fatalf("statement turn must not escalate: %s", hint)
	}

	hint := ""
	for i := 0; hint == "" && i < raAlignmentWindow+2; i++ {
		hint = s.checkAlignment(text, []toolCallInfo{{Name: "edit_file"}})
	}
	if hint == "" {
		t.Fatal("'let me fixate' fabricated a fix category and silenced a genuine verify misalignment")
	}
	if s.warnings != 1 {
		t.Fatalf("expected exactly 1 warning, got %d", s.warnings)
	}
}

func TestIssue1178_ExtractIntentsWordBoundary(t *testing.T) {
	cases := []struct {
		text    string
		wantCat raCategory
		name    string
	}{
		{"Let me fixate on the diff.", raCatFix, "fixate must not yield fix"},
		{"I'll ready the config now.", raCatUnderstand, "ready must not yield read"},
		{"The results were underwhelming to test boundaries.", raCatVerify, "understated 'test' must not yield verify"},
		{"booklet me fix the bug.", raCatFix, "match starting mid-word must be rejected"},
	}
	for _, tc := range cases {
		got := extractRAIntents(tc.text)
		for _, c := range got {
			if c == tc.wantCat {
				t.Fatalf("%s: %q wrongly classified into category %v", tc.name, tc.text, c)
			}
		}
	}
}

func TestIssue1178_ExtractIntentsStillDetectsRealPhrases(t *testing.T) {
	cases := []struct {
		text    string
		wantCat raCategory
		name    string
	}{
		{"Let me fix the bug.", raCatFix, "trailing punctuation"},
		{"I'll build the binary now", raCatVerify, "trailing whitespace"},
		{"I need to understand this.", raCatUnderstand, "phrase mid-text"},
		{"Let me verify", raCatVerify, "phrase at end of text"},
		{"请帮我: let me search。", raCatSearch, "CJK punctuation boundary"},
	}
	for _, tc := range cases {
		got := extractRAIntents(tc.text)
		found := false
		for _, c := range got {
			if c == tc.wantCat {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: %q lost detection of category %v, got %v", tc.name, tc.text, tc.wantCat, got)
		}
	}
}

func TestIssue1178_FindIntentPhraseConsistentWithExtract(t *testing.T) {
	text := "Let me fix the bug and verify."
	cats := extractRAIntents(text)
	if len(cats) == 0 {
		t.Fatal("expected at least one category")
	}
	for _, cat := range cats {
		if p := findRAIntentPhrase(text, cat); p == "" {
			t.Fatalf("category %v detected but findRAIntentPhrase returned empty phrase", cat)
		}
	}
	if p := findRAIntentPhrase("Let me fixate on this.", raCatFix); p != "" {
		t.Fatalf("mid-word match leaked into phrase lookup: %q", p)
	}
}

// ---- from zz_issue1191_test.go ----

func TestResourceLeakOwnershipTransferReturn(t *testing.T) {
	src := `package main

import "os"

func openConfig(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return f, nil // caller owns and closes
}
`
	if w := checkResourceLeaks("test.go", "", src); len(w) != 0 {
		t.Errorf("acquire-and-return idiom must not be flagged as leak, got: %v", w)
	}
}

func TestResourceLeakOwnershipTransferReturnHTTPBody(t *testing.T) {
	src := `package main

import "net/http"

func fetch(url string) (*http.Response, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	return resp, nil
}
`
	if w := checkResourceLeaks("test.go", "", src); len(w) != 0 {
		t.Errorf("returning resp transfers body ownership to caller, got: %v", w)
	}
}

func TestResourceLeakOwnershipTransferWrappedReturn(t *testing.T) {

	src := `package main

import "os"

type reader struct {
	f *os.File
}

func openWrapped(path string) (*reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &reader{f: f}, nil
}
`
	if w := checkResourceLeaks("test.go", "", src); len(w) != 0 {
		t.Errorf("ownership transfer via struct literal in return must be exempt, got: %v", w)
	}
}

func TestResourceLeakOwnershipTransferCallArgument(t *testing.T) {

	src := `package main

import "os"

func consume(f *os.File) error {
	defer f.Close()
	_, err := f.Read(make([]byte, 10))
	return err
}

func process(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return consume(f)
}
`
	if w := checkResourceLeaks("test.go", "", src); len(w) != 0 {
		t.Errorf("passing resource as call argument must be exempt, got: %v", w)
	}
}

func TestResourceLeakRealLeakStillReportedAndSoftenedWording(t *testing.T) {

	src := `package main

import "os"

func readFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	_ = f
	return nil
}
`
	w := checkResourceLeaks("test.go", "", src)
	if len(w) != 1 {
		t.Fatalf("expected exactly 1 leak warning, got %d: %v", len(w), w)
	}
	if !strings.Contains(w[0], "Possible resource leak") {
		t.Errorf("warning should stay recognizable, got: %s", w[0])
	}
	if !strings.Contains(w[0], "Verify ownership") {
		t.Errorf("warning should suggest verifying ownership instead of imperative defer, got: %s", w[0])
	}
}

// ---- from zz_issue1490_test.go ----

func TestIssue1490A_ErrorCountNotCapped(t *testing.T) {
	s := &RunStats{Iterations: 20, Success: false}
	s.ToolCalls = map[string]int{"edit_file": 25}
	for i := 0; i < 15; i++ {
		s.recordToolError("edit_file", "boom")
	}
	if s.ErrorCount != 15 {
		t.Fatalf("ErrorCount = %d, want 15 (counter must be uncapped)", s.ErrorCount)
	}
	if len(s.Errors) != 10 {
		t.Fatalf("Errors list = %d entries, want 10 (prompt cap stays)", len(s.Errors))
	}
	scorer := NewResponseQualityScorer(10)
	entry := scorer.computeScore(s, "test", "m")
	if entry.Signals.ErrorRate < 0.74 {
		t.Fatalf("ErrorRate = %.2f, want >= 0.74 (15 errors / 20 iterations)", entry.Signals.ErrorRate)
	}
	if entry.Signals.ToolEfficiency > 0.41 {
		t.Fatalf("ToolEfficiency = %.2f, want <= 0.41 (10 failed of 25)", entry.Signals.ToolEfficiency)
	}
}

func TestIssue1490C_InnerRangeContinueNotAbsorbed(t *testing.T) {
	src := `package x
func drain(w writer, q []item) {
	for len(q) > 0 {
		for _, it := range q {
			if err := w.write(it); err != nil {
				continue
			}
		}
		q = q[:0]
	}
}`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "drain.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	issues := findRetryLoopIssues(file, fset, map[string]bool{})
	for _, iss := range issues {
		if iss.kind == "missing-backoff" {
			t.Fatalf("outer loop must not be flagged missing-backoff: %s", iss.message)
		}
	}
}

func TestIssue1490C_RealRetryLoopStillFlagged(t *testing.T) {
	src := `package x
func poll(c client) {
	for {
		if err := c.Get(); err != nil {
			continue
		}
		return
	}
}`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "poll.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	issues := findRetryLoopIssues(file, fset, map[string]bool{})
	found := false
	for _, iss := range issues {
		if iss.kind == "missing-backoff" {
			found = true
		}
	}
	if !found {
		t.Fatal("genuine retry loop without backoff must still be flagged")
	}
}

// ---- from zz_issue2122_2123_test.go ----

func TestVerifyPreflightStripsEnvAssignments(t *testing.T) {

	if !verifyCommandAvailable(`GOFLAGS="-p=1" make verify-ci`) {
		t.Fatal("env-prefixed make must be detected as available (was: skipped -> false green)")
	}
	if !verifyCommandAvailable("CGO_ENABLED=0 go test ./...") {
		t.Fatal("env-prefixed go must be detected as available")
	}

	if verifyCommandAvailable("zz-definitely-missing-tool-2122 build") {
		t.Fatal("missing binary must remain unavailable")
	}
}

func TestVerifyPreflightCdCompound(t *testing.T) {

	if !verifyCommandAvailable("cd /tmp && true") {
		t.Fatal("cd compound must probe the real segment (cd is a shell builtin with no Linux binary)")
	}
}

func TestExecuteVerifyCommandEnvPrefixedRuns(t *testing.T) {
	if !verifyCommandAvailable(`ZZVAR="1" false`) {
		t.Fatal("env-prefixed false must pass the preflight (it is on PATH) - the old skip was the false green")
	}
}

func TestDetectBuildSystemJustNoRecipeFallsThrough(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "justfile"), []byte("hello:\n    echo hi\n\ndeploy:\n    echo deploy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := detectBuildSystem(dir)
	if strings.HasPrefix(got, "just") {
		t.Fatalf("justfile without verify/ci/test/build recipes must fall through (was: bare %q -> first recipe -> false green)", got)
	}
}

func TestIsRealTestExecutionCleanInstallDenied(t *testing.T) {
	for _, cmd := range []string{"make clean", "make install", "just clean"} {
		if isRealTestExecution(cmd) {
			t.Fatalf("%q must not count as a real test execution (it cleared the failed-build urgency flag)", cmd)
		}
	}
	if !isRealTestExecution("make test") {
		t.Fatal("make test must still count")
	}
}

// ---- from zz_issue2125_test.go ----

func TestNormalizeKeepsCountSuffixes(t *testing.T) {
	two := "line 10: unclosed '{' — missing closing delimiter (2 unclosed total)"
	three := "line 10: unclosed '{' — missing closing delimiter (3 unclosed total)"
	if normalizeIntegrityMsg(two) == normalizeIntegrityMsg(three) {
		t.Fatal("2→3 worsening must normalize DIFFERENTLY (#605 G4: worsening writes must surface)")
	}
	more2 := "unbalanced tags (and 2 more)"
	more3 := "unbalanced tags (and 3 more)"
	if normalizeIntegrityMsg(more2) == normalizeIntegrityMsg(more3) {
		t.Fatal("(and N more) count must survive normalization")
	}
}

func TestNormalizeStillCollapsesLineRefs(t *testing.T) {
	a := "line 10: unterminated string literal"
	b := "line 15: unterminated string literal"
	if normalizeIntegrityMsg(a) != normalizeIntegrityMsg(b) {
		t.Fatal("line-position shifts must not surface as new problems")
	}
	c := "'}' does not match '{' opened at line 10"
	d := "'}' does not match '{' opened at line 42"
	if normalizeIntegrityMsg(c) != normalizeIntegrityMsg(d) {
		t.Fatal("opened-at line refs must normalize")
	}

	e := "missing closing quote followed by 3 '#'"
	f := "missing closing quote followed by 5 '#'"
	if normalizeIntegrityMsg(e) == normalizeIntegrityMsg(f) {
		t.Fatal("content counts (backtick run length) must survive normalization")
	}
}

func TestBlastRadiusIgnoresTrailingBlankCleanup(t *testing.T) {

	body := strings.Repeat("func line%d() {}\n", 20)
	old := body + strings.Repeat("\n", 13)
	if got := checkEditBlastRadius("f.go", old, body); got != "" {
		t.Fatalf("pure trailing-blank cleanup must not trip blast radius, got: %s", got)
	}
}

func TestBlastRadiusStillCatchesRealRewrites(t *testing.T) {
	old := strings.Repeat("original line %d\n", 30)
	rewrite := strings.Repeat("replacement line %d\n", 30)
	if got := checkEditBlastRadius("f.go", old, rewrite); got == "" {
		t.Fatal("a full rewrite must still trip blast radius")
	}
}

// ---- from zz_issue2902_test.go ----

func TestIssue2902StringLiteralContentsNotScanned(t *testing.T) {
	src := `package test

func TestDocs(t *testing.T) {
	want := "InsecureSkipVerify: true"
	errormsg := "InsecureSkipVerify: true is forbidden in production"
	msg := "SELECT " + "columns are fine in docs"
	if want != errormsg {
		t.Fatal(msg)
	}
}
`
	warnings := checkInsecurePatterns("probe_test.go", "", src)
	out := strings.Join(warnings, "\n")
	if out != "" {
		t.Fatalf("#2902: string-literal contents fired false security warnings:\n%s", out)
	}
}

func TestIssue2902RawStringMultilineNotScanned(t *testing.T) {
	src := "package test\n\nvar doc = `InsecureSkipVerify: true is banned.\nUse explicit TLS verification.\n`\n\nvar _ = doc\n"
	warnings := checkInsecurePatterns("probe_test.go", "", src)
	out := strings.Join(warnings, "\n")
	if out != "" {
		t.Fatalf("#2902: multi-line raw string contents fired false security warnings:\n%s", out)
	}
}

func TestIssue2902RealCodeStillDetected(t *testing.T) {
	src := `package test

import "crypto/tls"

func client() {
	c := &tls.Config{InsecureSkipVerify: true}
	_ = c
}
`
	warnings := checkInsecurePatterns("probe_test.go", "", src)
	out := strings.Join(warnings, "\n")
	if !strings.Contains(out, "TLS bypass") {
		t.Fatalf("#2902 fix over-stripped: real InsecureSkipVerify assignment must still be detected, got: %q", out)
	}
}

func TestIssue2902EscapedQuoteHandling(t *testing.T) {

	src := `package test

var s = "quoted: \" InsecureSkipVerify: true still inside string"
var _ = s
`
	warnings := checkInsecurePatterns("probe_test.go", "", src)
	out := strings.Join(warnings, "\n")
	if out != "" {
		t.Fatalf("#2902: escaped-quote string leaked contents to the scanner:\n%s", out)
	}
}

func TestIssue2902SQLConcatInStringNotFlagged(t *testing.T) {

	src := `package test

func msg() string { return "we never SELECT from user input here" }
`
	warnings := checkInsecurePatterns("probe_test.go", "", src)
	out := strings.Join(warnings, "\n")
	if out != "" {
		t.Fatalf("#2902: doc-only string mention flagged as SQL injection:\n%s", out)
	}
}

// ---- from zz_issue2904_test.go ----

func TestJSTSAntiPatternRegisteredInWriteIntegrity(t *testing.T) {
	for _, c := range allChecks {
		if c.Name == "jsts-antipattern" {
			found := false
			for _, lang := range c.Langs {
				if lang == LangJSTS {
					found = true
				}
			}
			if !found {
				t.Fatalf("jsts-antipattern registered without LangJSTS: %v", c.Langs)
			}
			if c.Run == nil {
				t.Fatal("jsts-antipattern registered with nil Run")
			}
			return
		}
	}
	t.Fatal("jsts-antipattern not found in allChecks - dead code regression (#2904)")
}

func TestJSTSAntiPatternCommentAndStringMentionsNotFlagged(t *testing.T) {
	cases := []struct {
		name string
		new  string
	}{
		{
			name: "comment mentions var",
			new:  "// migrate var to let across the module\nconst x = 1;\n",
		},
		{
			name: "string mentions : any",
			new:  "expect(msg).toContain(\": any\");\n",
		},
		{
			name: "string mentions loose equality",
			new:  "const desc = \"a == b is loose equality\";\n",
		},
		{
			name: "string mentions ts-ignore",
			new:  "const hint = \"@ts-ignore is discouraged\";\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if w := checkJSTSAntiPatterns("src/app.ts", "", tc.new); w != "" {
				t.Fatalf("expected no warning for comment/string mention, got:\n%s", w)
			}
		})
	}
}

func TestJSTSAntiPatternCommentDirectiveStillFlagged(t *testing.T) {
	if w := checkJSTSAntiPatterns("src/app.ts", "", "// @ts-ignore\nconst x = 1;\n"); w == "" {
		t.Fatal("expected @ts-ignore warning for comment directive, got none")
	}
}

func TestJSTSAntiPatternRealCodeStillFlagged(t *testing.T) {
	new := "var counter = 1;\nif (a == b) {}\n"
	w := checkJSTSAntiPatterns("src/app.ts", "", new)
	if w == "" {
		t.Fatal("expected var + loose-equality warnings for real code, got none")
	}
	if !strings.Contains(w, "var declaration") {
		t.Errorf("warning missing 'var declaration':\n%s", w)
	}
	if !strings.Contains(w, "loose equality") {
		t.Errorf("warning missing 'loose equality':\n%s", w)
	}
}

func TestJSTSAntiPatternDeltaStillGated(t *testing.T) {
	old := "var counter = 1;\n"
	new := "// removed var counter\nlet counter = 1;\n"
	if w := checkJSTSAntiPatterns("src/app.ts", old, new); w != "" {
		t.Fatalf("expected no warning when var count decreases, got:\n%s", w)
	}
}

// ---- from zz_issue2913_test.go ----

func TestIssue2913PassingSummariesNotFailures(t *testing.T) {
	cases := []string{

		"running 5 tests\ntest tests::a ... ok\n\ntest result: ok. 5 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out",

		"Tests:       12 passed, 12 total\nTime:        1.234 s",
		"Tests: 12 passed, 0 failed, 0 skipped, 24 total",

		"SUITE PASSED: zero failures detected",

		"ok  	github.com/topcheer/ggcode/internal/agent	1.5s",
	}
	for _, c := range cases {
		if got, typ := containsFailureIndicator(c); got {
			t.Fatalf("#2913: passing summary classified as failure (%q -> %q): %s", typ, c[:min(len(c), 60)], "")
		}
	}
}

func TestIssue2913RealFailuresStillDetected(t *testing.T) {
	cases := []struct {
		content string
		wantTyp string
	}{

		{"test result: FAILED. 3 passed; 2 failed; 0 ignored", "test/build failure"},

		{"Tests: 10 passed, 2 failed, 12 total", "test/build failure"},

		{"build failed with exit code 1", ""},

		{"test result: ok. 5 passed; 0 failed; 0 ignored\ninternal/agent/foo.go:12: undefined: Bar", "error in output"},
	}
	for _, c := range cases {
		got, typ := containsFailureIndicator(c.content)
		if !got {
			t.Fatalf("#2913 fix over-suppressed: real failure not detected: %s", c.content)
		}
		if c.wantTyp != "" && typ != c.wantTyp {
			t.Fatalf("failure type = %q, want %q (content: %s)", typ, c.wantTyp, c.content)
		}
	}
}

func TestIssue2913PendingFailureNotSetByPassingSummary(t *testing.T) {
	s := newOutcomeMisattribState()
	s.recordResult("run_command",
		"test result: ok. 5 passed; 0 failed; 0 ignored; 0 measured", false, 3)
	if s.pendingFailureIter != -1 {
		t.Fatalf("#2913: passing cargo summary set pendingFailureIter=%d (want -1)", s.pendingFailureIter)
	}

	s.recordResult("run_command",
		"test result: FAILED. 3 passed; 2 failed; 0 ignored", false, 4)
	if s.pendingFailureIter != 4 {
		t.Fatalf("real failure must set pendingFailureIter, got %d", s.pendingFailureIter)
	}
	if s.pendingFailureType != "test/build failure" {
		t.Fatalf("pendingFailureType = %q, want test/build failure", s.pendingFailureType)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---- from zz_issue3005_3006_test.go ----

func TestIssue3005_CompoundTestCommandIsReal(t *testing.T) {
	if !isRealTestExecution("cd internal/agent && go test ./") {
		t.Fatal("#3005: `cd pkg && go test ./` must count as real test execution")
	}
	if !isRealTestExecution("go build ./... ; go test ./internal/agent/") {
		t.Fatal("#3005: `;`-compound with go test segment must count")
	}
	if isRealTestExecution("cd pkg && ls -la") {
		t.Fatal("#3005: compound without any test segment must not count")
	}
}

func TestIssue3005_MakeNoopTargetsDoNotCount(t *testing.T) {
	for _, cmd := range []string{
		"make clean", "make fmt", "make format", "make tidy",
		"make deploy", "make info",
		"make help", "make list", "make install", "make -C dir target",
	} {
		if isRealTestExecution(cmd) {
			t.Fatalf("#3005: %q must not count as real test execution (no-op target reset the verify counter)", cmd)
		}
	}
}

func TestIssue3005_MakeTestishTargetsStillCount(t *testing.T) {
	for _, cmd := range []string{
		"make test", "make ci", "make e2e", "make verify", "just test",
		"task test", "make verify-ci", "task build", "make build", "make lint", "make check",
	} {
		if !isRealTestExecution(cmd) {
			t.Fatalf("#3005: %q (verification-ish target) must still count", cmd)
		}
	}
}

func TestIssue3005_BareTestCommandsUnchanged(t *testing.T) {
	for _, cmd := range []string{
		"go test ./...", "pytest", "npm test", "cargo test", "make test",
	} {
		if !isRealTestExecution(cmd) {
			t.Fatalf("#3005 regression: bare %q must stay classified", cmd)
		}
	}
	if isRealTestExecution("go test --help") {
		t.Fatal("#3005: --help must stay excluded")
	}
}

func TestIssue3006_MutatesSourceTreeCoversNewTools(t *testing.T) {
	if !mutatesSourceTree("apply_patch") {
		t.Fatal("#3006: apply_patch persists edits and must mutate")
	}
	if !mutatesSourceTree("scaffold_project") {
		t.Fatal("#3006: scaffold_project writes 20+ files and must mutate")
	}

	if !mutatesSourceTree("edit_file") || !mutatesSourceTree("undo_edit") || !mutatesSourceTree("file_ops") {
		t.Fatal("#3006 regression: existing mutating tools must stay covered")
	}

	if mutatesSourceTree("read_file") || mutatesSourceTree("grep") || mutatesSourceTree("search_files") {
		t.Fatal("#3006 regression: read-only tools must not mutate")
	}
}

func TestIssue3006_CanonicalMapStillPinnedAtNine(t *testing.T) {

	if len(sourceMutatingTools) != 9 {
		t.Fatalf("#3006: sourceMutatingTools must stay at 9 (got %d); extensions belong in mutatesSourceTree", len(sourceMutatingTools))
	}
	if sourceMutatingTools["apply_patch"] || sourceMutatingTools["scaffold_project"] {
		t.Fatal("#3006: new tools must not enter the #737-pinned canonical map")
	}
}

func TestIssue3011_VerifyCommandSegmentExcludesNoopTargets(t *testing.T) {
	for _, cmd := range []string{
		"make clean", "make fmt", "make tidy", "make deploy",
		"make help", "just fmt", "task clean",
	} {
		if isVerifyCommand(cmd) {
			t.Fatalf("#3011: %q must not count as a verify command (counter reset)", cmd)
		}
	}
	for _, cmd := range []string{"make test", "make ci", "make verify-ci", "just test", "make", "task build", "make build", "make lint", "make check"} {
		if !isVerifyCommand(cmd) {
			t.Fatalf("#3011 regression: %q must stay a verify command", cmd)
		}
	}
}

// ---- from zz_issue3220_test.go ----

func TestCheckContinuation_SkipsSuccessStampedEntry(t *testing.T) {
	_, cleanup := journalDirForTest(t)
	defer cleanup()

	sid := "issue3220-success-race"

	MarkRunning(sid, "long task", 4242)
	MarkCompleted(sid, true, 7, 3)
	MarkInterrupted(sid, InterruptSnapshot{
		Timestamp:    time.Now(),
		LastTool:     "edit_file",
		Iterations:   7,
		FilesTouched: 3,
	})

	msg := CheckContinuation(sid)
	if msg != "" {
		t.Fatalf("success-stamped run must not offer a continuation point, got: %q", msg)
	}

	path := filepath.Join(journalDirFunc(), sid+"_"+journalFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("journal file not found: %v", err)
	}
	var entry RunJournalEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		t.Fatalf("invalid journal JSON: %v", err)
	}
	if entry.Interrupted != nil {
		t.Error("snapshot must be consumed on read even when skipped for success")
	}
}

func TestCheckContinuation_RealInterruptStillOffered(t *testing.T) {
	_, cleanup := journalDirForTest(t)
	defer cleanup()

	sid := "issue3220-real-interrupt"
	MarkRunning(sid, "long task", 4242)
	MarkCompleted(sid, false, 7, 3)
	MarkInterrupted(sid, InterruptSnapshot{
		Timestamp:    time.Now(),
		LastTool:     "edit_file",
		Iterations:   7,
		FilesTouched: 3,
	})

	msg := CheckContinuation(sid)
	if msg == "" {
		t.Fatal("genuine interruption must still offer a continuation point")
	}
	if !strings.Contains(msg, "interrupted mid-flight") {
		t.Errorf("unexpected message shape: %q", msg)
	}
	if !strings.Contains(msg, "long task") {
		t.Errorf("message should carry the original task prompt, got: %q", msg)
	}
}

// ---- from zz_issue3241_test.go ----

func pendingTurns3241(o *UserEditObserver, path string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	if p := o.pending[path]; p != nil {
		return p.turns
	}
	return 0
}

func TestUserEditRatchet_RestampBaselineHidesFormatterWrites(t *testing.T) {
	o, dir := newTestObserver(t)
	f := filepath.Join(dir, "foo.go")
	if err := os.WriteFile(f, []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o.NoteAgentWrite(f)

	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(f, future, future); err != nil {
		t.Fatal(err)
	}
	o.RestampBaseline()

	o.CheckTurnBoundary()
	if got := pendingTurns3241(o, f); got != 0 {
		t.Fatalf("formatter write leaked as user edit: turns=%d want 0", got)
	}
}

func TestUserEditRatchet_FormatterWriteObservedWithoutRestamp(t *testing.T) {
	o, dir := newTestObserver(t)
	f := filepath.Join(dir, "bar.go")
	if err := os.WriteFile(f, []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o.NoteAgentWrite(f)

	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(f, future, future); err != nil {
		t.Fatal(err)
	}

	o.CheckTurnBoundary()
	if got := pendingTurns3241(o, f); got != 1 {
		t.Fatalf("control arm: delta must be observed without restamp, turns=%d want 1", got)
	}
}

func TestUserEditRatchet_RealEditAfterRestampStillObserved(t *testing.T) {
	o, dir := newTestObserver(t)
	f := filepath.Join(dir, "baz.go")
	if err := os.WriteFile(f, []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o.NoteAgentWrite(f)

	formatter := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(f, formatter, formatter); err != nil {
		t.Fatal(err)
	}
	o.RestampBaseline()

	user := formatter.Add(2 * time.Second)
	if err := os.Chtimes(f, user, user); err != nil {
		t.Fatal(err)
	}

	o.CheckTurnBoundary()
	if got := pendingTurns3241(o, f); got != 1 {
		t.Fatalf("real user edit after restamp not observed: turns=%d want 1", got)
	}
}

func TestUserEditRatchet_RestampBaselineSkipsDeletedFiles(t *testing.T) {
	o, dir := newTestObserver(t)
	gone := filepath.Join(dir, "gone.go")
	stays := filepath.Join(dir, "stays.go")
	for _, p := range []string{gone, stays} {
		if err := os.WriteFile(p, []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	o.NoteAgentWrite(gone)
	o.NoteAgentWrite(stays)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	o.RestampBaseline()

	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(stays, future, future); err != nil {
		t.Fatal(err)
	}
	o.CheckTurnBoundary()
	if got := pendingTurns3241(o, stays); got != 1 {
		t.Fatalf("surviving file lost tracking after restamp: turns=%d want 1", got)
	}
}

// ---- from zz_issue3607_test.go ----

func TestIssue3607_ProseInCommentsNotFlagged(t *testing.T) {
	cases := []struct {
		name, fp, added string
	}{

		{"js policy comment", "a.js", "/* do not use eslint-disable in this repo */\n"},

		{"py docstring prose", "a.py", "\"\"\"Use # noqa only as last resort.\"\"\"\n"},

		{"html comment", "a.html", "<!-- we avoid eslint-disable here -->\n"},
	}
	for _, c := range cases {
		if w := checkSuppressionDirectives(c.fp, "", c.added); len(w) != 0 {
			t.Fatalf("%s: prose flagged as suppression: %v", c.name, w)
		}
	}
}

func TestIssue3607_RealDirectivesStillFlagged(t *testing.T) {
	cases := []struct {
		name, fp, added string
	}{
		{"js real block disable", "a.js", "/* eslint-disable */\n"},
		{"js next-line with rules", "a.js", "// eslint-disable-next-line no-foo\n"},
		{"py bare comment start", "a.py", "# noqa only as last resort\n"},
		{"py trailing after code", "a.py", "value = compute()  # noqa\n"},
	}
	for _, c := range cases {
		if w := checkSuppressionDirectives(c.fp, "", c.added); len(w) == 0 {
			t.Fatalf("%s: real directive no longer flagged", c.name)
		}
	}
}

func TestIssue3607_ProseMentionUnit(t *testing.T) {

	if !proseMention("/* do not use eslint-disable in this repo */", 14, "eslint-disable") {
		t.Fatal("policy prose not detected")
	}

	if proseMention("x = 1; /* eslint-disable */", 10, "eslint-disable") {
		t.Fatal("real trailing directive misread as prose")
	}

	if !proseMention("Use # noqa only as last resort", 4, "# noqa") {
		t.Fatal("docstring prose not detected")
	}

	if proseMention("value  # noqa", 7, "# noqa") {
		t.Fatal("bare trailing directive misread as prose")
	}

	if proseContinuation("no-foo", false) || proseContinuation("no-console, no-alert", false) {
		t.Fatal("rule argument treated as prose continuation")
	}
	if !proseContinuation("in this repo", false) {
		t.Fatal("prose continuation not detected")
	}
}

// ---- from zz_issue3632_test.go ----

func TestIssue3632_RunCommandPayloadMarkersNotPoor(t *testing.T) {
	cases := []string{

		"if strings.Contains(lower, \"[output truncated]\") ||\n\t\tstrings.Contains(lower, \"[result too large]\") {",

		"internal/agent/tool_effectiveness.go:167:[output truncated]",
		"search hit: [max results reached]",
		"log line mentions [... mcp result truncated: 4096 bytes] mid-sentence",
	}
	for _, c := range cases {
		if isPoorResult("run_command", c) {
			t.Fatalf("run_command payload literal miscounted as poor result: %q", c)
		}
	}

	if !isPoorResult("run_command", "\n\n[... MCP result truncated: 9000 bytes total, showing first 4000 ...]") {
		t.Fatal("line-start advisory must still count as poor result")
	}
	if !isPoorResult("run_command", "... [LSP output truncated]") {
		t.Fatal("ellipsis-prefixed advisory line must still count as poor result")
	}
}

func TestIssue3632_RunCommandRealTruncationStillPoor(t *testing.T) {
	if !isPoorResult("run_command", "... [37 lines omitted - output truncated, showing tail] ...") {
		t.Fatal("truncateMiddle's real degradation marker must still count as poor result")
	}
}

func TestIssue3632_OtherToolsGenericMarkersUnchanged(t *testing.T) {

	if !isPoorResult("some_tool", "ok\n[output truncated]") {
		t.Fatal("generic marker branch must keep firing for other tools")
	}
}

// ---- from zz_issue3684_test.go ----

func TestIssue3684_HookRejectionLeavesNoStaleRunningEntry(t *testing.T) {
	_, cleanup := journalDirForTest(t)
	defer cleanup()
	sid := "issue3684-rejected"
	MarkRunning(sid, "probe prompt", 4242)

	MarkCompleted(sid, false, 0, 0)
	if info := CheckCrashedRun(sid); info != nil {
		t.Fatalf("hook-rejected session must not look crashed, got %+v", info)
	}
}

func TestIssue3684_RealRunningStillDetected(t *testing.T) {
	_, cleanup := journalDirForTest(t)
	defer cleanup()
	sid := "issue3684-crash"

	MarkRunning(sid, "probe prompt", 0)

	if info := CheckCrashedRun(sid); info == nil {
		t.Fatal("a genuine leftover running entry must still be detected as crashed")
	}
}

// ---- from zz_issue3724_test.go ----

func TestIssue3724_ContractionApostropheNoPhantomKeyword(t *testing.T) {
	kw := extractKeywords("Don't break the user's API contract")
	for _, k := range kw {
		if strings.Contains(k, "t break the user") {
			t.Fatalf("contraction pairing produced a phantom keyword: %q", k)
		}
	}
	if len(kw) != 0 {
		t.Logf("expected no keywords for pure prose item, got: %v", kw)
	}
}

func TestIssue3724_ProsePlanItemNotPermanentlyUnaddressed(t *testing.T) {

	kw := extractKeywords("make sure it's backwards compatible and don't regress the API")
	if len(kw) != 0 {
		t.Fatalf("prose-only item must extract zero keywords, got: %v", kw)
	}
}

func TestIssue3724_RealQuotedTermStillExtracted(t *testing.T) {
	kw := extractKeywords("Update the 'config' struct and don't touch tests")
	found := false
	for _, k := range kw {
		if k == "config" {
			found = true
		}
		if strings.Contains(k, "t touch") || strings.Contains(k, "struct and don") {
			t.Fatalf("contraction residue leaked into keywords: %v", kw)
		}
	}
	if !found {
		t.Fatalf("real single-quoted term 'config' must still be extracted, got: %v", kw)
	}
}

func TestIssue3724_DoubleQuoteAndBacktickUnaffected(t *testing.T) {
	kw := extractKeywords(`Use "session manager" and the ` + "`proto`" + ` codec`)
	for _, want := range []string{"session manager", "proto"} {
		found := false
		for _, k := range kw {
			if k == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("quoted term %q missing from %v", want, kw)
		}
	}
}

// ---- from zz_issue3752_lint_tags_test.go ----

func TestIssue3752VetCarriesBuildTags(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	makefile := "TAGS := mytag3752\n\nbuild:\n\tgo build -tags \"$(TAGS)\" ./...\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefile), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := detectLintCommand(dir)
	if cmd != "go vet -tags mytag3752 ./..." {
		t.Fatalf("detectLintCommand = %q, want %q", cmd, "go vet -tags mytag3752 ./...")
	}
}

func TestIssue3752VetPlainWithoutTags(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cmd := detectLintCommand(dir); cmd != "go vet ./..." {
		t.Fatalf("detectLintCommand = %q, want plain go vet when no tags are known", cmd)
	}
}

func TestIssue3752MakeLintStillWins(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makefile := "TAGS := mytag3752\n\nlint:\n\tgo vet -tags \"$(TAGS)\" ./...\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefile), 0o644); err != nil {
		t.Fatal(err)
	}
	if cmd := detectLintCommand(dir); cmd != "make lint" {
		t.Fatalf("detectLintCommand = %q, want make lint (authoritative project config)", cmd)
	}
}

func TestIssue3752CompileErrorsNotLintWarnings(t *testing.T) {

	output := "# github.com/topcheer/ggcode/internal/agent [build failed]\n" +
		"internal/agent/agent.go:381: undefined: attemptBriefState\n" +
		"internal/agent/tool.go:12: imported and not used: \"fmt\"\n" +
		"internal/agent/x.go:8:2: undeclared name: missingThing\n" +
		"internal/agent/y.go:3:1: missing return\n"
	warnings := extractLintWarnings(output)
	if len(warnings) != 0 {
		t.Fatalf("compile errors leaked as lint warnings: %v", warnings)
	}
}

func TestIssue3752RealVetFindingsStillExtracted(t *testing.T) {

	output := "internal/agent/verify.go:120: Printf-style function has dynamic arg list\n" +
		"internal/util/x.go:42: copylocks: assignment copies lock value\n"
	warnings := extractLintWarnings(output)
	if len(warnings) != 2 {
		t.Fatalf("real vet findings must be kept, got %v", warnings)
	}
}

// ---- from zz_issue3794_test.go ----

func TestIssue3794_A_PassingPytestNotAttributed(t *testing.T) {
	s := newCausalAttributionState()
	s.recordEdit("edit_file", "pkg/tests/test_x.py", 2)

	out := `$ pytest tests/ --lf
tests/test_x.py::test_failure_retry PASSED
================= 0 failed, 12 passed in 3.4s =================`
	if hint := s.attributeFailure(out); hint != nil {
		t.Fatalf("passing pytest output must not be attributed, got: %+v", hint.step)
	}
}

func TestIssue3794_A_DoubleColonNoDigitsExtractsNothing(t *testing.T) {
	s := newCausalAttributionState()
	s.recordEdit("edit_file", "pkg/tests/test_x.py", 2)

	out := `$ pytest tests/ --lf
tests/test_x.py::test_failure_retry PASSED
check failed: see tests/test_x.py::test_failure_retry`
	if hint := s.attributeFailure(out); hint != nil && hint.fileMatch {
		t.Fatalf("zero-digit :: extraction cited as file evidence: %+v", hint)
	}
}

func TestIssue3794_B_DisjointRecencyScoresZero(t *testing.T) {
	s := newCausalAttributionState()

	s.recordEdit("edit_file", "internal/bbb/unrelated.go", 5)

	out := `# internal/aaa
./internal/aaa/broken.go:12:5: cannot use x (variable of type int) as string value
FAIL	github.com/ggcode/internal/aaa [build failed]`

	if hint := s.attributeFailure(out); hint != nil {
		t.Fatalf("recency-only disjoint edit must not clear the suspect threshold, got: %+v", hint.step)
	}

	if step, crs := s.takeFinalSuspect(); step != nil && crs != 0 {
		t.Fatalf("disjoint edit persisted as suspect: %+v crs=%d", step, crs)
	}
}

func TestIssue3794_B_RealOverlapStillAttributed(t *testing.T) {
	s := newCausalAttributionState()
	s.recordEdit("edit_file", "internal/agent/causal_attribution.go", 4)

	out := `# internal/agent
./causal_attribution.go:42:10: undefined: fooBar
FAIL	github.com/ggcode/internal/agent [build failed]`

	hint := s.attributeFailure(out)
	if hint == nil {
		t.Fatal("real overlap must still attribute")
	}
	if !hint.fileMatch {
		t.Fatalf("file-tier match must keep the file-evidence flag, got: %+v", hint)
	}
}

// ---- from zz_issue3908_test.go ----

func TestIssue3908_QuotedSeparatorNotSplit(t *testing.T) {
	cmds := []string{
		`git commit -m "fix bug && go test ./..."`,
		`echo "a && go test"`,
		`grep "make test && go build" Makefile`,
		`git commit -m 'fix && go test ./...'`,
	}
	for _, cmd := range cmds {
		for _, seg := range splitCompoundCommand(cmd) {
			seg = strings.ToLower(strings.TrimSpace(stripEnvAssignments(seg)))
			if isVerifyCommandSegment(seg) {
				t.Fatalf("quoted literal must not yield a verify segment: %q -> %q", cmd, seg)
			}
			if isRealTestSegment(seg) {
				t.Fatalf("quoted literal must not yield a real-test segment: %q -> %q", cmd, seg)
			}
		}
	}
}

func TestIssue3908_RealCompoundStillSplits(t *testing.T) {
	segs := splitCompoundCommand("cd /app && go test ./... ; make verify-ci | tee log")
	if len(segs) != 4 {
		t.Fatalf("real compound must keep splitting, got %d: %q", len(segs), segs)
	}
	found := false
	for _, seg := range segs {
		if isVerifyCommandSegment(strings.TrimSpace(stripEnvAssignments(seg))) {
			found = true
		}
	}
	if !found {
		t.Fatal("real verify segments must still be recognized")
	}

	if got := splitCompoundCommand("sleep 5 &"); len(got) != 1 || strings.TrimSpace(got[0]) != "sleep 5" {
		t.Fatalf("background form regressed: %q", got)
	}

	got := splitCompoundCommand("a && && b")
	if len(got) == 0 {
		t.Fatalf("expected segments, got none")
	}
	for _, seg := range got {
		if seg == "" {
			t.Fatalf("no empty string segments allowed: %q", got)
		}
	}
}

// ---- from zz_issue5217_test.go ----

// #5217: a `gh issue comment --body '...git branch -D...'` (pure API call,
// zero git operations) triggered a CRITICAL branch_force_delete because
// the detector matched the literal text anywhere in the command string.
// Both layers (detector + #5213 probe) are now argv-grounded: patterns
// only fire inside shell segments that actually invoke git.

func TestIssue5217_ProseInGhCommentBodyDoesNotFireDetector(t *testing.T) {
	// exact reproduction from the issue: prose quoting the command
	cmd := "gh issue comment 5212 --body 'discussion of raw `git branch -D` semantics'"
	if branchForceDeleteInGitSegment(cmd) {
		t.Fatal("prose mention inside a gh body must NOT fire branch_force_delete")
	}
}

func TestIssue5217_ProseDoesNotFeedProbe(t *testing.T) {
	cmd := "gh issue comment 5212 --body 'we deleted main via git branch -D main yesterday'"
	if got := extractForceDeletedBranches(cmd); len(got) != 0 {
		t.Errorf("prose branches must not be extracted for probing, got %v", got)
	}
}

func TestIssue5217_RealGitCommandStillFires(t *testing.T) {
	if !branchForceDeleteInGitSegment("git branch -D feature") {
		t.Fatal("real git branch -D must fire")
	}
	if !branchForceDeleteInGitSegment("cd /repo && git branch -D feature | cat") {
		t.Fatal("chained git segment must fire")
	}
	if !branchForceDeleteInGitSegment("GIT_TRACE=1 git branch --delete --force feature") {
		t.Fatal("env-prefixed git invocation must fire")
	}
	if got := extractForceDeletedBranches("cd /repo && git branch -D feature"); len(got) != 1 || got[0] != "feature" {
		t.Errorf("probe must extract from real segments, got %v", got)
	}
}

func TestIssue5217_GitSegmentScoping(t *testing.T) {
	// non-git segment mentioning the text must not leak into the git segment's verdict
	cmd := "echo 'git branch -D prose-only' && git status"
	if branchForceDeleteInGitSegment(cmd) {
		t.Error("echo segment is prose; git status segment is not a branch delete - must not fire")
	}
	// branch -f move family
	if !branchForceMoveInGitSegment("git branch -f main origin/main") {
		t.Error("branch -f in a git segment must fire the move check")
	}
	if branchForceMoveInGitSegment("cat notes.md # mentions git branch -f") {
		t.Error("prose branch -f must not fire")
	}
}

func TestIssue5217_SafeDeleteStillNotForce(t *testing.T) {
	if branchForceDeleteInGitSegment("git branch -d feature") {
		t.Error("safe delete (-d) must not fire branch_force_delete")
	}
}

func TestIssue5217_GitLedSegmentsHelper(t *testing.T) {
	segs := gitLedSegments("FOO=1 git -C /x status; echo hi && git commit -m 'msg with git branch -D inside'")
	if len(segs) != 2 {
		t.Fatalf("want 2 git-led segments (env prefix tolerated; commit message prose ignored as text of that segment), got %q", segs)
	}
	if !strings.HasPrefix(segs[0], "git -C /x status") {
		t.Errorf("env prefix must be stripped from segment verdict, got %q", segs[0])
	}
}

// ---- from zz_issue5268_gate_test.go ----

// #5268 item 1 residual: quoted prose mentioning destructive git commands
// must not trip the lexical destructive gate, while real invocations and
// $( ) substitution bodies must keep firing.

func issue5268FiredNames(t *testing.T, shellCmd string) map[string]bool {
	t.Helper()
	got := map[string]bool{}
	for _, p := range detectDestructiveInShellCommand(shellCmd) {
		got[p.name] = true
	}
	return got
}

func TestIssue5268_QuotedProseDoesNotTripGitGate(t *testing.T) {
	prose := []string{
		"echo 'never run git reset --hard on main'",
		`echo "note: git stash drop loses data"`,
		"echo 'avoid git filter-branch'",
		"echo 'git rebase -i is dangerous'",
		`printf '%s' "git push --force origin main would be bad here"`,
		"echo 'docs say: git push --force-with-lease is safer, still avoid'",
		"echo 'git checkout -- . discards everything'",
		"echo 'git clean -fdx wipes untracked files'",
	}
	for _, cmd := range prose {
		if got := issue5268FiredNames(t, cmd); len(got) > 0 {
			t.Errorf("quoted prose %q fired gate: %v", cmd, got)
		}
	}
}

func TestIssue5268_RealGitCommandsStillFire(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{"git reset --hard HEAD~1", "reset_hard"},
		{"git push --force origin main", "force_push"},
		{"git push --force-with-lease origin main", "force_with_lease"},
		{"git stash drop", "stash_drop"},
		{"git rebase main", "rebase"},
		{"git filter-branch --env-filter x", "filter_branch"},
		{"git checkout -- .", "discard_all"},
		{"git clean -fdx", "clean_force"},
		{"rm -rf build && echo 'rm -rf build'", "rm_rf"},
		{"echo $(git reset --hard)", "reset_hard"},
	}
	for _, c := range cases {
		got := issue5268FiredNames(t, c.cmd)
		if !got[c.want] {
			t.Errorf("cmd %q: expected %q to fire, got %v", c.cmd, c.want, got)
		}
	}
}

func TestIssue5268_BlankQuotedSegments(t *testing.T) {
	// Single quotes blank fully, double quotes keep $() bodies visible.
	cmd := `echo 'git reset --hard' "$(git status)" end`
	got := blankQuotedSegments(cmd)
	// Same length, single-quoted span fully blanked, $() body kept.
	if len(got) != len(cmd) {
		t.Errorf("length changed: %d -> %d", len(cmd), len(got))
	}
	if strings.Contains(got, "git reset") {
		t.Errorf("single-quoted literal leaked through: %q", got)
	}
	if !strings.Contains(got, "$(git status)") {
		t.Errorf("double-quoted $() body was blanked: %q", got)
	}
	if strings.Contains(got, "git reset") {
		t.Error("single-quoted literal leaked through")
	}
}

func TestIssue5268_InterpreterPayloadQuotedSpansStillFire(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{`sh -c "git reset --hard HEAD~1"`, "reset_hard"},
		{`sh -c "git push --force origin main"`, "force_push"},
		{`bash -c 'git stash drop'`, "stash_drop"},
		{`sudo sh -c "git checkout -- ."`, "discard_all"},
		{`/bin/sh -c "git clean -fdx"`, "clean_force"},
	}
	for _, c := range cases {
		got := issue5268FiredNames(t, c.cmd)
		if !got[c.want] {
			t.Errorf("payload cmd %q: expected %q to fire, got %v", c.cmd, c.want, got)
		}
	}
}

// ---- from zz_issue556_test.go ----

func TestIssue556HardcodedPathURLRouteExempt(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "net/http HandleFunc",
			src:  "package main\n\nimport \"net/http\"\n\nfunc routes() {\n\thttp.HandleFunc(\"/home/dashboard\", handler)\n}\n",
		},
		{
			name: "gin router group",
			src:  "package main\n\nfunc routes(r *gin.Engine) {\n\tr.GET(\"/home/dashboard\", handler)\n}\n",
		},
		{
			name: "echo group",
			src:  "package main\n\nfunc routes(g *echo.Group) {\n\tg.POST(\"/home/login\", handler)\n}\n",
		},
		{
			name: "mux Handle",
			src:  "package main\n\nfunc routes(m *http.ServeMux) {\n\tm.Handle(\"/home/settings\", h)\n}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkHardcodedPaths("app.go", "", tc.src)
			for _, w := range got {
				if strings.Contains(w, "home path") {
					t.Fatalf("URL route literal falsely flagged as machine-specific home path:\nsource: %s\nwarning: %s", tc.src, w)
				}
			}
		})
	}
}

func TestIssue556HardcodedPathCommentExempt(t *testing.T) {
	src := "package main\n\n// Deploy copies the binary to /home/deployer/bin/app on the server.\nfunc f() {}\n"
	if got := checkHardcodedPaths("app.go", "", src); len(got) != 0 {
		t.Fatalf("path in comment flagged: %v", got)
	}
}

func TestIssue556HardcodedPathRealPathStillReported(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "os.Open linux home",
			src:  "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/devuser/notes.txt\")\n\t_ = f\n}\n",
			want: "Linux home path",
		},
		{
			name: "os.Open macos home",
			src:  "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/Users/john/notes.txt\")\n\t_ = f\n}\n",
			want: "macOS home path",
		},
		{
			name: "http word inside path value does not exempt",
			src:  "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/us/http-cache/file\")\n\t_ = f\n}\n",
			want: "Linux home path",
		},
		{
			name: "path used in struct literal, no route context",
			src:  "package main\n\nvar cfg = struct{ Dir string }{Dir: \"/root/svc/data\"}\n",
			want: "Linux root home path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkHardcodedPaths("app.go", "", tc.src)
			found := false
			for _, w := range got {
				if strings.Contains(w, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("real filesystem path NOT reported (want %q), warnings: %v", tc.want, got)
			}
		})
	}
}

func TestIssue556HardcodedPathDeltaStillWorks(t *testing.T) {
	old := "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/dev/old.txt\")\n\t_ = f\n}\n"

	newC := "package main\n\nfunc f() {\n\tf, _ := os.Open(\"/home/dev/old.txt\")\n\tg, _ := os.Open(\"/home/dev/new.txt\")\n\t_, _ = f, g\n}\n"
	got := checkHardcodedPaths("app.go", old, newC)
	if len(got) == 0 {
		t.Fatal("newly introduced path not flagged in delta mode")
	}

	if got2 := checkHardcodedPaths("app.go", old, old); len(got2) != 0 {
		t.Fatalf("unchanged content flagged: %v", got2)
	}
}

func TestIssue556ExitCallCheckTombstone(t *testing.T) {

	data, err := os.ReadFile(filepath.Join("exit_call_check.go"))
	if err != nil {
		t.Skipf("cannot read exit_call_check.go: %v", err)
	}
	src := string(data)
	for _, marker := range []string{
		"isCmdPackage",
	} {
		if !strings.Contains(src, marker) {
			t.Fatalf("tombstone missing marker %q in exit_call_check.go", marker)
		}
	}
}

// ---- from zz_issue564_test.go ----

func TestIssue564_ErrorCounterComparisonNotFlagged(t *testing.T) {
	src := `package x
func f(errorCount, errorTotal int) bool {
	if errorCount == errorTotal {
		return true
	}
	return false
}
`
	got := checkSuspiciousComparison("counter.go", "", src)
	if got != "" {
		t.Errorf("errorCount == errorTotal should not be flagged, got: %s", got)
	}
}

func TestIssue564_RealErrorComparisonStillFlagged(t *testing.T) {
	src := `package x
func f(errRead, errWrite error) bool {
	if errRead == errWrite {
		return true
	}
	return false
}
`
	got := checkSuspiciousComparison("errs.go", "", src)
	if !strings.Contains(got, "errors.Is") {
		t.Errorf("errRead == errWrite should still be flagged, got: %q", got)
	}
}

func TestIssue564_SelectorCounterFieldNotFlagged(t *testing.T) {
	src := `package x
type s struct{ errorCount, errorTotal int }
func f(v s) bool {
	if v.errorCount == v.errorTotal {
		return true
	}
	return false
}
`
	got := checkSuspiciousComparison("sel.go", "", src)
	if got != "" {
		t.Errorf("v.errorCount == v.errorTotal should not be flagged, got: %s", got)
	}
}

func TestIssue564_FloatZeroEqualityNotFlagged(t *testing.T) {
	src := `package x
func f(v float64) bool {
	if v == 0.0 {
		return true
	}
	return false
}
`
	got := checkSuspiciousComparison("zero.go", "", src)
	if got != "" {
		t.Errorf("v == 0.0 should not be flagged, got: %s", got)
	}
}

func TestIssue564_FloatNonZeroEqualityStillFlagged(t *testing.T) {
	src := `package x
func f(v float64) bool {
	if v == 0.1 {
		return true
	}
	return false
}
`
	got := checkSuspiciousComparison("nz.go", "", src)
	if !strings.Contains(got, "float equality") {
		t.Errorf("v == 0.1 should still be flagged, got: %q", got)
	}
}

func TestIssue564_TestFileSecretExemption(t *testing.T) {

	src := `package x
const awsDocsKey = "AKIAIOSFODNN7EXAMPLE"
const stripeTestKey = "sk_test_4eC39HqLyjWDarjtT1zdc"
`
	if got := checkHardcodedSecrets("fixture_test.go", "", src); len(got) != 0 {
		t.Errorf("_test.go example keys should be exempt, got: %v", got)
	}
}

func TestIssue564_NonTestFileSecretStillFlagged(t *testing.T) {
	src := `package x
const awsDocsKey = "AKIAIOSFODNN7EXAMPLE"
`
	if got := checkHardcodedSecrets("config.go", "", src); len(got) == 0 {
		t.Errorf("non-test file with example-shaped key should still be flagged")
	}
}
