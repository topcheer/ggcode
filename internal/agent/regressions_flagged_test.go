// flagged regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue1060_1064_test.go ----

func TestIssue1060_FStringShellTrueDetected(t *testing.T) {
	warnings := checkInsecurePatterns("app.py", "", "subprocess.run(f\"ls {path}\", shell=True)\n")
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "command injection") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected command injection warning for f-string + shell=True, got %v", warnings)
	}
}

func TestIssue1061_LiteralEvalAndModelEvalNotFlagged(t *testing.T) {
	for _, src := range []string{
		"val = ast.literal_eval(s)\n",
		"loss = model.eval()\n",
	} {
		warnings := checkInsecurePatterns("app.py", "", src)
		for _, w := range warnings {
			if strings.Contains(w, "code injection") {
				t.Fatalf("false positive code injection for %q: %v", src, warnings)
			}
		}
	}

	warnings := checkInsecurePatterns("app.py", "", "result = eval(user_input)\n")
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "code injection") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected code injection warning for eval(user_input), got %v", warnings)
	}
}

func TestIssue1062_GoGetterShapesNotFlagged(t *testing.T) {
	for _, src := range []string{
		"if c.InsecureSkipVerify { return true }\n",
		"return c.InsecureSkipVerify == true\n",
	} {
		warnings := checkInsecurePatterns("x.go", "", src)
		for _, w := range warnings {
			if strings.Contains(w, "TLS bypass") {
				t.Fatalf("false positive TLS bypass for %q: %v", src, warnings)
			}
		}
	}

	for _, src := range []string{
		"tls := &tls.Config{InsecureSkipVerify: true}\n",
		"c.InsecureSkipVerify = true\n",
	} {
		warnings := checkInsecurePatterns("x.go", "", src)
		found := false
		for _, w := range warnings {
			if strings.Contains(w, "TLS bypass") {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected TLS bypass warning for %q, got %v", src, warnings)
		}
	}
}

func TestIssue1063_JSStringLiteralMentionsNotFlagged(t *testing.T) {
	for _, src := range []string{
		"const desc = \"avoid eval() here\";\n",
		"const note = 'NODE_TLS_REJECT_UNAUTHORIZED=0 disables TLS';\n",
	} {
		warnings := checkInsecurePatterns("app.js", "", src)
		if len(warnings) > 0 {
			t.Fatalf("expected no warnings for %q, got %v", src, warnings)
		}
	}

	warnings := checkInsecurePatterns("app.js", "", "eval(userInput);\n")
	if len(warnings) == 0 {
		t.Fatal("expected code injection warning for eval(userInput)")
	}
}

func TestIssue1064_TurkeyNotSensitiveAndInlineBlockCommentStripped(t *testing.T) {

	if isSecuritySensitiveName("turkey") || isSecuritySensitiveName("keyboard") {
		t.Fatal("turkey/keyboard must not be security-sensitive (#1064-A5)")
	}
	if !isSecuritySensitiveName("apiKey") || !isSecuritySensitiveName("encryption_key") || !isSecuritySensitiveName("key") {
		t.Fatal("apiKey/encryption_key/key must remain security-sensitive (#1064-A5)")
	}

	warnings := checkInsecurePatterns("app.py", "", "turkey = random.random()\n")
	for _, w := range warnings {
		if strings.Contains(w, "weak crypto") {
			t.Fatalf("false positive weak crypto for turkey: %v", warnings)
		}
	}

	warnings = checkInsecurePatterns("x.go", "", "cfg := getConfig() {/* InsecureSkipVerify: true */}\n")
	for _, w := range warnings {
		if strings.Contains(w, "TLS bypass") {
			t.Fatalf("false positive TLS bypass from inline block comment: %v", warnings)
		}
	}

	warnings = checkInsecurePatterns("app.py", "", "subprocess.run(cmd, shell=True)  # see also + operator\n")
	for _, w := range warnings {
		if strings.Contains(w, "command injection") {
			t.Fatalf("false positive command injection from trailing comment plus: %v", warnings)
		}
	}
}

func TestIssue1064_A8_NewExtensionsDispatched(t *testing.T) {

	for _, f := range []string{"a.mts", "b.cjs", "c.cts"} {
		warnings := checkInsecurePatterns(f, "", "eval(userInput);\n")
		if len(warnings) == 0 {
			t.Fatalf("expected eval( warning to fire for %s", f)
		}
	}

	warnings := checkInsecurePatterns("a.pyw", "", "requests.get(url, verify=False)\n")
	if len(warnings) == 0 {
		t.Fatal("expected verify=False warning to fire for .pyw")
	}
}

// ---- from zz_issue1109_test.go ----

func TestStripGoCommentsStringLiterals1109(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		expect string
	}{
		{
			name:   "double quoted block-comment marker",
			input:  `msg := "template /* placeholder"` + "\nlog.Fatal(\"x\")",
			expect: "msg := \"template /* placeholder\"\nlog.Fatal(\"x\")",
		},
		{
			name:   "URL slash-slash not treated as comment",
			input:  "u := \"http://example.com\"; log.Fatal(\"x\")",
			expect: "u := \"http://example.com\"; log.Fatal(\"x\")",
		},
		{
			name:   "single quoted rune with slash",
			input:  "c := '/'; log.Fatal(\"x\")",
			expect: "c := '/'; log.Fatal(\"x\")",
		},
		{
			name:   "raw string with slash-slash",
			input:  "p := `/etc//passwd`; log.Fatal(\"x\")",
			expect: "p := `/etc//passwd`; log.Fatal(\"x\")",
		},
		{
			name:   "escaped quote does not close string early",
			input:  `s := "a\" // b"; log.Fatal("x")`,
			expect: `s := "a\" // b"; log.Fatal("x")`,
		},
		{
			name:   "real comments still stripped after string",
			input:  "s := \"ok\"\n// real comment\n/* also real */\nlog.Fatal(\"x\")",
			expect: "s := \"ok\"\n\n\nlog.Fatal(\"x\")",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripGoComments(tt.input)
			if got != tt.expect {
				t.Errorf("stripGoComments(%q) = %q, want %q", tt.input, got, tt.expect)
			}
		})
	}
}

func TestIssue1109A1StringMarkerDoesNotSwallowFatal(t *testing.T) {
	newContent := `package lib

import "log"

func render(tpl string) {
	msg := "template /* placeholder"
	log.Println(msg)
}

func boom() {
	log.Fatal("real failure")
}
`
	warnings := checkLoggingIntel("internal/lib/render.go", "", newContent)
	if len(warnings) == 0 {
		t.Fatalf("expected fatal_in_library warning for real log.Fatal after string containing /* marker, got none")
	}
	if !strings.Contains(warnings[0], "Fatal") {
		t.Errorf("warnings[0] = %q, want fatal-family warning", warnings[0])
	}
}

func TestIssue1109A1SameLineURLThenFatal(t *testing.T) {
	newContent := `package lib

import "log"

func ping(u string) {
	u = "http://example.com/path"; log.Fatal("x")
}
`
	warnings := checkLoggingIntel("internal/lib/ping.go", "", newContent)
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "Fatal") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected fatal_in_library warning when URL // appears on same line as log.Fatal, got %v", warnings)
	}
}

func TestIssue1109A2BlockCommentSensitiveNoFalsePositive(t *testing.T) {
	newContent := `package auth

import "log"

func verify(user string) {
	/*
	log.Printf("token=%s", token)
	*/
	log.Printf("user=%s", user)
}
`
	warnings := checkLoggingIntel("internal/auth/verify.go", "", newContent)
	for _, w := range warnings {
		if strings.Contains(w, "sensitive_log_arg") || strings.Contains(w, "token") && strings.Contains(w, "line 6") {
			t.Errorf("unexpected sensitive-log-arg false positive from block comment: %v", warnings)
			return
		}
	}
}

func TestIssue1109BDeleteOldAddTwoNewSensitiveNotPrefixAssumed(t *testing.T) {
	oldContent := `package api

import "log"

func handler(req string) {
	token := getToken()
	log.Printf("req=%s token=%s", req, token)
}
`

	newContent := `package api

import "log"

func handler(req string) {
	password := getPassword()
	log.Printf("old=%s", password)
}

func cleanup() {
	apiKey := getAPIKey()
	log.Printf("cleanup key=%s", apiKey)
}
`
	warnings := checkLoggingIntel("internal/api/auth.go", oldContent, newContent)
	if len(warnings) < 2 {
		t.Fatalf("content-anchored delta should flag BOTH new instances (got %d): %v", len(warnings), warnings)
	}
	joined := strings.Join(warnings, "|")
	if !strings.Contains(joined, "cleanup") {
		t.Errorf("second new instance (cleanup apiKey) missing from warnings: %v", warnings)
	}
}

func TestIssue1109BUnchangedInstancesNotRefFlagged(t *testing.T) {
	content := `package api

import "log"

func handler(req string) {
	token := getToken()
	log.Printf("req=%s token=%s", req, token)
}
`
	if warnings := checkLoggingIntel("internal/api/auth.go", content, content); len(warnings) != 0 {
		t.Errorf("unchanged file must produce zero warnings, got %v", warnings)
	}
}

func TestIssue1109BFatalDeltaDistinguishesByLine(t *testing.T) {
	oldContent := `package lib

import "log"

func a() {
	log.Fatal("err")
}
`

	newContent := `package lib

import "log"

func b() {
	doWork()
	log.Fatal("boom1")
}

func c() {
	log.Panic("boom2")
}
`
	warnings := checkLoggingIntel("internal/lib/x.go", oldContent, newContent)
	fatalWarns := 0
	for _, w := range warnings {
		if strings.Contains(w, "Fatal") {
			fatalWarns++
		}
	}
	if fatalWarns != 2 {
		t.Errorf("content-anchored delta should flag both NEW fatal instances, got %d of %v", fatalWarns, warnings)
	}
}

func TestIssue1109BRetainedFatalNotRefFlagged(t *testing.T) {
	oldContent := `package lib

import "log"

func a() {
	log.Fatal("err")
}

func b() {
	x()
	log.Panicln("p")
}
`
	warnings := checkLoggingIntel("internal/lib/y.go", oldContent, oldContent+"\n// trailing note\n")
	if len(warnings) != 0 {
		t.Errorf("retained instances across unrelated edit must not re-flag, got %v", warnings)
	}
}

func TestStripInitFuncsNestedBlocks1109(t *testing.T) {
	input := "func init() {\n\tif cfg.Enabled {\n\t\tdo(cfg)\n\t}\n\tif cfg.Strict {\n\t\tpanic(\"strict\")\n\t}\n}\nfunc main() {}"
	got := stripInitFuncs(input)
	want := "\nfunc main() {}"
	if got != want {
		t.Errorf("stripInitFuncs nested-block input = %q, want %q", got, want)
	}
}

func TestStripInitFuncsMultipleInits1109(t *testing.T) {
	input := "a()\nfunc init() { f(1); g() }\nmiddle()\nfunc init(){\n\th()\n}\ntail()"
	got := stripInitFuncs(input)

	want := "a()\n\nmiddle()\n\ntail()"
	if got != want {
		t.Errorf("stripInitFuncs multi-init input = %q, want %q", got, want)
	}
}

func TestIssue1109CInitNestedBlockFatalWhitelisted(t *testing.T) {
	newContent := `package lib

import (
	"log"
	"os"
)

var cfg = load()

func load() *Config { return nil }

func init() {
	if cfg == nil {
		os.Exit(1)
	}
	if cfg.Verbose {
		setupVerbose()
	}
	log.SetFlags(0)
}

func regularPath() {
	log.Fatal("not allowed in library")
}
`
	warnings := checkLoggingIntel("internal/lib/boot.go", "", newContent)
	if len(warnings) != 1 {
		t.Fatalf("#1109 Item C: expected exactly one warning (regularPath log.Fatal), got %v", warnings)
	}
	if !strings.Contains(warnings[0], "Fatal") {
		t.Errorf("warning should be fatal_in_library, got %q", warnings[0])
	}
}

func TestIssue1109CUnterminatedInitLeftUntouched(t *testing.T) {
	input := "prefix func init() { neverClosed( "
	got := stripInitFuncs(input)
	if got != input {
		t.Errorf("unterminated init body should be left untouched: got %q", got)
	}
}

// ---- from zz_issue1135_1137_test.go ----

const issue1135SrcBase = `package main

import (
	"context"
	"net/http"
)

func processItems(ids []int, httpClient *http.Client, rdb *Redis, repo *Repo, cache *Cache, registry *Registry, group *ErrGroup) ([]byte, error) {
	ctx := context.Background()
	var out []byte
	for _, id := range ids {
`

const issue1135SrcTail = `
	}
	return out, nil
}
`

func TestIssue1135_MemoryCacheGetNotFlagged(t *testing.T) {
	src := `package main

func work(cache *Cache, m *KVStore) []byte {
	out := make([]byte, 0)
	for i := 0; i < 100; i++ {
		_ = cache.Get(i)
		m.Delete("k")
		out = append(out, byte(i))
	}
	return out
}
`
	warnings := checkNPlus1Loop("main.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("in-memory cache.Get/m.Delete should not warn, got %d warnings: %v", len(warnings), warnings)
	}
}

func TestIssue1135_RegistryFindAndGroupDoNotFlagged(t *testing.T) {
	src := `package main

import "context"

func lookup(registry *Registry, group *Group, ids []string) error {
	ctx := context.Background()
	for _, id := range ids {
		_, _ = registry.Find(ctx, id)
		if err := group.Do(func() error { return nil }); err != nil {
			return err
		}
	}
	return nil
}
`
	warnings := checkNPlus1Loop("main.go", "", src)
	if len(warnings) != 0 {
		t.Fatalf("registry.Find/group.Do should not warn, got %d warnings: %v", len(warnings), warnings)
	}
}

func TestIssue1135_DBReceiverFindStillFlagged(t *testing.T) {
	src := `package main

func loadUsers(userDB *DB, ids []int) []*User {
	users := make([]*User, 0)
	for _, id := range ids {
		u := userDB.Find(id)
		users = append(users, u)
	}
	return users
}
`
	warnings := checkNPlus1Loop("main.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("userDB.Find should warn exactly once, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "N+1") {
		t.Errorf("warning should mention N+1, got: %s", warnings[0])
	}
}

func TestIssue1135_RedisHGetWithSignalFlagged(t *testing.T) {
	src := `package main

func loadFields(rdb *redis.Client, ids []int) {
	for _, id := range ids {
		_, _ = rdb.HGet("hash", id)
	}
}
`
	warnings := checkNPlus1Loop("main.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("rdb.HGet should warn exactly once, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1135_HttpClientDoWithSignalFlagged(t *testing.T) {
	src := `package main

import "net/http"

func pingAll(httpClient *http.Client, urls []string) {
	for _, u := range urls {
		req, _ := http.NewRequest("GET", u, nil)
		resp, _ := httpClient.Do(req)
		_ = resp
	}
}
`
	warnings := checkNPlus1Loop("main.go", "", src)
	if len(warnings) != 1 {
		t.Fatalf("httpClient.Do should warn exactly once, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1135_GenericVsPreciseReceivers(t *testing.T) {
	generic := issue1135SrcBase + "\t\t_ = opts.Get(\"mode\")\n" + issue1135SrcTail
	warnings := checkNPlus1Loop("main.go", "", generic)
	if len(warnings) != 0 {
		t.Fatalf("opts.Get without receiver signal should be silent, got %d: %v", len(warnings), warnings)
	}

	precise := issue1135SrcBase + "\t\trow := repo.QueryRow(\"SELECT 1\")\n\t\t_ = row\n" + issue1135SrcTail
	warnings = checkNPlus1Loop("main.go", "", precise)
	if len(warnings) != 1 {
		t.Fatalf("repo.QueryRow is a precise SQL verb and should warn, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1136_InsertionAboveTargetNoReWarn(t *testing.T) {
	oldSrc := `package main

func fetch(db *DB, ids []int) []int {
	res := make([]int, 0)
	for _, id := range ids {
		row := db.Query("SELECT 1", id)
		res = append(res, row)
	}
	return res
}
`

	newSrc := `package main

func padHelper(n int) int {
	x := n + 1
	y := x * 2
	z := y - x
	return z
}

func fetch(db *DB, ids []int) []int {
	res := make([]int, 0)
	for _, id := range ids {
		row := db.Query("SELECT 1", id)
		res = append(res, row)
	}
	return res
}
`
	warnings := checkNPlus1Loop("main.go", oldSrc, newSrc)
	if len(warnings) != 0 {
		t.Fatalf("identical call after insertion above target should not re-warn (#1136), got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1136_CommentInsideLoopNoReWarn(t *testing.T) {
	oldSrc := `package main

func fetch(db *DB, ids []int) []int {
	res := make([]int, 0)
	for _, id := range ids {
		row := db.Query("SELECT 1", id)
		res = append(res, row)
	}
	return res
}
`
	newSrc := `package main

func fetch(db *DB, ids []int) []int {
	res := make([]int, 0)
	for _, id := range ids {
		// refreshed docs below
		row := db.Query("SELECT 1", id)
		res = append(res, row)
	}
	return res
}
`
	warnings := checkNPlus1Loop("main.go", oldSrc, newSrc)
	if len(warnings) != 0 {
		t.Fatalf("comment-only change should not re-warn (#1136), got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1136_DeltaKeyPositionIndependent(t *testing.T) {
	srcA := `package main

func f(db *DB, xs []int) {
	for range xs {
		db.Query("q", 1)
	}
}
`
	srcB := `package main

func padding(a, b, c int) int {
	s := a + b
	s += c
	return s
}

func f(db *DB, xs []int) {
	for range xs {
		db.Query("q", 1)
	}
}
`
	fsetA := token.NewFileSet()
	fA, errA := parser.ParseFile(fsetA, "a.go", srcA, 0)
	fsetB := token.NewFileSet()
	fB, errB := parser.ParseFile(fsetB, "b.go", srcB, 0)
	if errA != nil || errB != nil {
		t.Fatalf("parse failed: %v / %v", errA, errB)
	}
	pA := findIOInLoops(fA)
	pB := findIOInLoops(fB)
	if len(pA) != 1 || len(pB) != 1 {
		t.Fatalf("expected 1 pattern each, got %d / %d", len(pA), len(pB))
	}
	if pA[0].String() != pB[0].String() {
		t.Errorf("keys must be position-independent:\n A=%q\n B=%q", pA[0].String(), pB[0].String())
	}
	if pA[0].pos == pB[0].pos {
		t.Errorf("display positions are expected to differ across shifted parses")
	}
}

func TestIssue1136_SecondIdenticalCallReportsOnce(t *testing.T) {
	oldSrc := `package main

func fetch(db *DB, ids []int) []int {
	res := make([]int, 0)
	for _, id := range ids {
		row := db.Query("SELECT 1", id)
		res = append(res, row)
	}
	return res
}
`
	newSrc := `package main

func fetch(db *DB, ids []int) []int {
	res := make([]int, 0)
	for _, id := range ids {
		row := db.Query("SELECT 1", id)
		extra := db.Query("SELECT 1", id)
		res = append(res, row+extra)
	}
	return res
}
`
	warnings := checkNPlus1Loop("main.go", oldSrc, newSrc)
	if len(warnings) != 1 {
		t.Fatalf("exactly one new identical call should yield one warning (#1136), got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "database query") {
		t.Errorf("unexpected warning text: %s", warnings[0])
	}
}

func TestIssue1137_NestedLoopSingleCount(t *testing.T) {
	newSrc := `package main

func matrixScan(db *DB, n int) {
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			row := db.Query("SELECT cell", i, j)
			_ = row
		}
	}
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "m.go", newSrc, 0)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	patterns := findIOInLoops(f)
	if len(patterns) != 1 {
		t.Fatalf("nested loop must contain exactly 1 distinct call site (#1137), got %d", len(patterns))
	}

	warnings := checkNPlus1Loop("main.go", "", newSrc)
	if len(warnings) != 1 {
		t.Fatalf("expected exactly 1 warning for 1 nested call site, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1137_TripleNestingSingleCount(t *testing.T) {
	newSrc := `package main

func cubeScan(db *DB, n int) {
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			for k := 0; k < n; k++ {
				db.Exec("UPDATE cell SET v = 1 WHERE i = ? AND j = ? AND k = ?", i, j, k)
			}
		}
	}
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "c.go", newSrc, 0)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	patterns := findIOInLoops(f)
	if len(patterns) != 1 {
		t.Fatalf("triple nesting must still be 1 distinct call site (#1137), got %d", len(patterns))
	}

	warnings := checkNPlus1Loop("main.go", "", newSrc)
	if len(warnings) != 1 {
		t.Fatalf("expected exactly 1 warning, got %d: %v", len(warnings), warnings)
	}
}

func TestIssue1137_TwoDistinctCallsTwoWarnings(t *testing.T) {
	newSrc := `package main

func mixed(db *DB, n int) {
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			r := db.Query("SELECT cell", i, j)
			w := db.Exec("WRITE", i, j)
			_, _ = r, w
		}
	}
}
`
	warnings := checkNPlus1Loop("main.go", "", newSrc)
	if len(warnings) != 2 {
		t.Fatalf("two distinct call sites should give 2 warnings, got %d: %v", len(warnings), warnings)
	}
}

// ---- from zz_issue1166_test.go ----

const issue1166CommaOkSrc = `package sample

type Config struct{ Host string }

func FromMap(m map[string]Config, name string) string {
	v, e := m[name]
	if !e {
		return ""
	}
	return v.Host
}

func FromAssert(x interface{}) string {
	v, e := x.(Config)
	_ = e
	return v.Host
}

func FromChannel(ch chan Config) string {
	v, e := <-ch
	_ = e
	return v.Host
}
`

const issue1166ErrorReturnSrc = `package sample

type Config struct{ Host string }

func load() (Config, error) {
	return Config{}, nil
}

func RealBug() string {
	v, err := load()
	return v.Host
}
`

func TestIssue1166_CommaOkAssignmentsNotFlagged(t *testing.T) {
	if got := checkNilDerefAfterError("sample.go", "", issue1166CommaOkSrc); got != "" {
		t.Fatalf("comma-ok forms flagged as error-return, got:\n%s", got)
	}
}

func TestIssue1166_ErrorReturnStillFlagged(t *testing.T) {
	got := checkNilDerefAfterError("sample.go", "", issue1166ErrorReturnSrc)
	if got == "" {
		t.Fatal("expected a nil-deref-after-error warning for a true error-return assignment")
	}
}

func TestIssue1166_CommaOkDeltaSuppressed(t *testing.T) {
	oldSrc := issue1166CommaOkSrc + "\nfunc extra() {}\n"
	if got := checkNilDerefAfterError("sample.go", oldSrc, issue1166CommaOkSrc); got != "" {
		t.Fatalf("comma-ok forms flagged in delta mode, got:\n%s", got)
	}
}

// ---- from zz_issue2218_test.go ----

func TestIssue2218SuffixAmbiguityFlagged(t *testing.T) {
	amb := bareAmbiguousNames([]causalEditStep{
		{filePath: "pkg/api/types.go"}, {filePath: "internal/api/types.go"},
	}, []string{"api/types.go"})
	if !amb["api/types.go"] {
		t.Fatal("dir-suffix reference matching 2 distinct edit paths must be flagged ambiguous")
	}
}

func TestIssue2218BareProbeUnchanged(t *testing.T) {
	amb := bareAmbiguousNames([]causalEditStep{
		{filePath: "packages/a/api.ts"}, {filePath: "packages/b/api.ts"},
	}, []string{"api.ts"})
	if !amb["api.ts"] {
		t.Fatal("bare-name ambiguity regression")
	}
	if amb["packages/b/api.ts"] {
		t.Fatal("dir-carrying refs only match via the suffix anchor, base probe must not fire for them")
	}
}

// ---- from zz_issue2648_probe_test.go ----

func TestIssue2648_MutexClosePathsNotFlagged(t *testing.T) {

	src1 := `package p
func send(ch chan int) error {
	if err := doSomething(); err != nil {
		close(ch)
		return err
	}
	ch <- 1
	close(ch)
	return nil
}
func doSomething() error { return nil }
`
	if got := collectChannelSafetyIssues(src1); len(got) != 0 {
		t.Errorf("early-return mutual exclusion: expected 0 issues, got %v", got)
	}

	src2 := `package p
func fin(ch chan int, failed bool) {
	if failed {
		close(ch)
	} else {
		ch <- 1
		close(ch)
	}
}
`
	if got := collectChannelSafetyIssues(src2); len(got) != 0 {
		t.Errorf("if/else sibling exclusion: expected 0 issues, got %v", got)
	}
}

func TestIssue2648_TrueDoubleCloseStillFlagged(t *testing.T) {
	src := `package p
func bad(ch chan int) {
	close(ch)
	close(ch)
}
`
	if got := collectChannelSafetyIssues(src); got["bad|ch|double-close"] != 1 {
		t.Errorf("true double-close not detected: %v", got)
	}
}

// ---- from zz_issue2920_test.go ----

func TestIssue2920ShadowedZeroCapLiteralNoFalsePositive(t *testing.T) {
	code := `package main
func g(items []int, slow bool) []int {
	out := make([]int, 0, len(items))
	for _, x := range items {
		out = append(out, x)
	}
	if slow {
		out := []int{}
		_ = out
	}
	return out
}
`
	if got := checkMissingPrealloc("test.go", "", code); len(got) != 0 {
		t.Errorf("preallocated loop with legal nested shadow must not warn, got: %v", got)
	}
}

func TestIssue2920ShadowedVarDeclNoFalsePositive(t *testing.T) {
	code := `package main
func g(items []int, cond bool) []int {
	out := make([]int, 0, len(items))
	for _, x := range items {
		out = append(out, x)
	}
	if cond {
		var out []int
		_ = out
	}
	return out
}
`
	if got := checkMissingPrealloc("test.go", "", code); len(got) != 0 {
		t.Errorf("var-decl shadow must not flip the preallocated entry, got: %v", got)
	}
}

func TestIssue2920ConflictingShadowConservativelySuppressed(t *testing.T) {
	code := `package main
func g(items []int, cond bool) []int {
	out := []int{}
	for _, x := range items {
		out = append(out, x)
	}
	if cond {
		out := make([]int, 0, len(items))
		_ = out
	}
	return out
}
`
	if got := checkMissingPrealloc("test.go", "", code); len(got) != 0 {
		t.Errorf("conflicting same-name declarations must suppress conservatively, got: %v", got)
	}
}

func TestIssue2920UnshadowedZeroCapStillFlagged(t *testing.T) {
	code := `package main
func g(items []int) []int {
	out := []int{}
	for _, x := range items {
		out = append(out, x)
	}
	return out
}
`
	if got := checkMissingPrealloc("test.go", "", code); len(got) == 0 {
		t.Error("plain zero-cap append loop must still be flagged")
	}
}

// ---- from zz_issue2938_test.go ----

func TestIssue2938SelectSiblingCasesNotFlagged(t *testing.T) {
	src := `package p
func f(done chan struct{}, ch chan int) {
	select {
	case <-done:
		close(ch)
	case ch <- 1:
	}
}
`
	instances := findChannelSafetyIssues(src)
	for _, inst := range instances {
		t.Fatalf("#2938: select sibling close/send falsely flagged: %v", inst)
	}
}

func TestIssue2938SwitchSiblingCasesNotFlagged(t *testing.T) {
	src := `package p
func g(ch chan int, mode int) {
	switch mode {
	case 1:
		close(ch)
	case 2:
		close(ch)
	}
}
`
	instances := findChannelSafetyIssues(src)
	for _, inst := range instances {
		t.Fatalf("#2938: switch sibling double-close falsely flagged: %v", inst)
	}
}

func TestIssue2938LoopSelectStillChecked(t *testing.T) {

	src := `package p
func h(done chan struct{}, ch chan int) {
	for {
		select {
		case <-done:
			close(ch)
		case ch <- 1:
		}
	}
}
`
	instances := findChannelSafetyIssues(src)
	if len(instances) == 0 {
		t.Fatalf("#2938: close inside for+select loop must still be detected (conservative in-loop scope)")
	}
	joined := ""
	for _, inst := range instances {
		joined += strings.ToLower(inst.kind)
	}
	if !strings.Contains(joined, "loop") {
		t.Fatalf("#2938: expected a close-in-loop finding for the for+select form, got %v", instances)
	}
}

func TestIssue2938SameCasePairStillChecked(t *testing.T) {

	src := `package p
func k(mode int, ch chan int) {
	switch mode {
	case 1:
		close(ch)
		ch <- 1
	}
}
`
	instances := findChannelSafetyIssues(src)
	found := false
	for _, inst := range instances {
		if strings.Contains(strings.ToLower(inst.kind), "send") {
			found = true
		}
	}
	if !found {
		t.Fatalf("#2938: same-clause close-then-send must still be flagged, got %v", instances)
	}
}

// ---- from zz_issue2987_test.go ----

const issue2987PoolSrc = `package pool

import "sync"

type Pool struct{ wg sync.WaitGroup }

func (p *Pool) Run() {
	for i := 0; i < 3; i++ {
		p.wg.Add(1)
		go p.worker()
	}
	p.wg.Wait()
}

func (p *Pool) worker() {
	defer p.wg.Done()
	_ = 1
}
`

func TestIssue2987NonServerReceiverWorkerNotFlagged(t *testing.T) {
	for _, iss := range checkWaitGroupMisuse("pool.go", "", issue2987PoolSrc) {
		if strings.Contains(iss, "Done() is called but Add() is never called") {
			t.Fatalf("#2987: *Pool receiver worker (spawner Adds) must be exempt, got: %s", iss)
		}
	}
}

func TestIssue2987LocalWGVariableStillChecked(t *testing.T) {

	src := `package p
import "sync"
func (m *Manager) bad() {
	var wg sync.WaitGroup
	wg.Done()
	_ = m
}
`
	found := false
	for _, iss := range checkWaitGroupMisuse("m.go", "", src) {
		if strings.Contains(iss, "Done() is called but Add() is never called") {
			found = true
		}
	}
	if !found {
		t.Fatalf("#2987: local-var Done-without-Add must stay flagged")
	}
}

func TestIssue2987ReceiverFieldHeuristicUnit(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", issue2987PoolSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	var worker *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "worker" {
			worker = fd
		}
	}
	if worker == nil {
		t.Fatal("worker method not found")
	}
	if !recvFieldWGDone(worker) {
		t.Fatalf("#2987: recvFieldWGDone must match p.wg.Done() form")
	}
}

// ---- from zz_issue3360_test.go ----

func TestIssue3360_PseudoVersionPinsNotFlagged(t *testing.T) {
	vuln := vulnEntry{maxSafeV: "0.31.0"}
	cases := []struct{ name, ver string }{
		{"no-base pseudo", "v0.0.0-20250101120000-abcdef123456"},
		{"base-tag pseudo", "v0.30.0-0.20241220120000-123456abcdef"},
		{"recent commit pseudo", "v0.0.0-20260101120000-fedcba654321"},
	}
	for _, c := range cases {
		if isVulnerableVersion(c.ver, vuln) {
			t.Fatalf("%s (%s): pseudo-version pin must not be flagged as a known Critical CVE", c.name, c.ver)
		}
	}
}

func TestIssue3360_PrereleaseSortsBelowRelease(t *testing.T) {
	vuln := vulnEntry{maxSafeV: "0.31.0"}

	if !isVulnerableVersion("v0.31.0-rc1", vuln) {
		t.Fatal("prerelease of the unpatched line must be vulnerable (rc1 < 0.31.0)")
	}

	if isVulnerableVersion("v0.31.0", vuln) {
		t.Fatal("the patched release must be safe")
	}
	if !isVulnerableVersion("v0.30.2", vuln) {
		t.Fatal("below the patched release must stay vulnerable")
	}
}

func TestIssue3360_CompareVersionsSemverOrdering(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.31.0", "0.31.0-rc1", 1},
		{"0.31.0-rc1", "0.31.0", -1},
		{"0.31.0-rc1", "0.31.0-rc2", -1},
		{"0.31.0", "0.31.0", 0},
		{"0.30.9", "0.31.0", -1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// ---- from zz_issue3363_test.go ----

func TestIssue3363_LargeNPseudoPinsNotFlagged(t *testing.T) {
	vuln := vulnEntry{maxSafeV: "0.31.0"}
	cases := []struct{ name, ver string }{
		{"N=999 boundary (was last to match)", "v0.30.0-999.20241220123456-abcdef123456"},
		{"N=1000 first escape", "v0.30.0-1000.20241220123456-abcdef123456"},
		{"N=3750 real-world sparse-tag", "v0.30.0-3750.20241220123456-abcdef123456"},
		{"no-base pseudo still skipped", "v0.0.0-20250101120000-abcdef123456"},
		{"+incompatible pseudo", "v2.0.0-20200302210943-78000ba7a073+incompatible"},
	}
	for _, c := range cases {
		if isVulnerableVersion(c.ver, vuln) {
			t.Fatalf("%s (%s): pseudo-version pin must not be flagged as a known Critical CVE", c.name, c.ver)
		}
	}
}

func TestIssue3363_NonPseudoNotExempted(t *testing.T) {
	vuln := vulnEntry{maxSafeV: "0.31.0"}

	if isGoPseudoVersion("v0.30.0-rc1") {
		t.Fatal("plain prerelease must not match the pseudo-version regex")
	}
	if !isVulnerableVersion("v0.30.0-rc1", vuln) {
		t.Fatal("prerelease below maxSafeV must stay vulnerable")
	}

	if !isVulnerableVersion("v0.30.2", vuln) {
		t.Fatal("version below maxSafeV must stay vulnerable")
	}
	if isVulnerableVersion("v0.31.0", vuln) {
		t.Fatal("patched release must be safe")
	}
}

// ---- from zz_issue3541_test.go ----

func TestIssue3541_LegitChecksumNotFlagged(t *testing.T) {
	for _, src := range []string{
		"digest = hashlib.md5(content).hexdigest()  # file checksum",
		"cache_key = hashlib.sha1(blob).hexdigest()",
		"dedup = hashlib.md5(chunk).digest()  # content-addressed storage",
	} {
		if got := findInsecurePatternsPython(src); len(got) != 0 {
			t.Fatalf("legit non-security MD5/SHA1 flagged (%q): %+v", src, got)
		}
	}
}

func TestIssue3541_PasswordHashingStillFlagged(t *testing.T) {
	for _, src := range []string{
		"hashed = hashlib.md5(password.encode()).hexdigest()",
		"h = hashlib.sha1(token).hexdigest()",
		"digest = hashlib.md5(secret_bytes).hexdigest()",
	} {
		found := false
		for _, inst := range findInsecurePatternsPython(src) {
			if inst.category == "weak crypto" {
				found = true
			}
		}
		if !found {
			t.Fatalf("genuine security-context weak hash NOT flagged (%q)", src)
		}
	}
}

// ---- from zz_issue3663_test.go ----

func TestIssue3663_SourceEchoToolsNotFlagged(t *testing.T) {

	src := "+	if strings.Contains(lower, \"[output truncated]\") {\n+\t\treturn true\n"
	for _, name := range []string{"git_show", "git_diff", "batch_replace", "browser"} {
		if isPoorResult(name, src) {
			t.Fatalf("%s flagged for echoed marker literal (payload, not advisory)", name)
		}
	}

	if !isPoorResult("some_mcp_tool", "result:\n[output truncated]\nsee docs") {
		t.Fatal("genuine advisory marker no longer flagged - scope crept too far")
	}
	if !isPoorResult("run_command", "head...\n[12 lines omitted - output truncated, showing tail]\n...tail") {
		t.Fatal("run_command anchored tail marker no longer flagged")
	}

	if isPoorResult("git_diff", "diff --git a/x.go b/x.go\n+only real changes") {
		t.Fatal("clean git_diff flagged as poor")
	}
}

// ---- from zz_issue3742_test.go ----

func TestIssue3742ValueBuilderNotFlagged(t *testing.T) {
	src := `package p

type Config struct{ name string }

func (c Config) WithName(n string) Config { c.name = n; return c }

func (c Config) Clone() (Config, error) { c.name = "clone"; return c, nil }
`
	issues := checkValueRecvMutation("cfg.go", "", src)
	for _, msg := range issues {
		if strings.Contains(msg, "WithName") || strings.Contains(msg, "Clone") {
			t.Fatalf("value-semantics builder falsely flagged: %s", msg)
		}
	}
	if len(issues) != 0 {
		t.Fatalf("expected zero issues for builder-only source, got: %v", issues)
	}
}

func TestIssue3742NestedFieldMutationFlagged(t *testing.T) {

	src := `package p

type Inner struct{ f int }
type Holder struct{ inner Inner }

func (h Holder) SetInner(v int) { h.inner.f = v }
`
	issues := checkValueRecvMutation("holder.go", "", src)
	for _, msg := range issues {
		if strings.Contains(msg, "SetInner") && strings.Contains(msg, "VALUE receiver") {
			t.Fatalf("nested selector chains must be exempt (pointer-field ambiguity, #3799); got: %s", msg)
		}
	}
}

func TestIssue3742PointerBuilderUnaffected(t *testing.T) {

	src := `package p

type Config struct{ name string }
type View struct{ Name string }

func (c Config) ToView() View { c.name = "x"; return View{Name: c.name} }
`
	issues := checkValueRecvMutation("cfg.go", "", src)
	found := false
	for _, msg := range issues {
		if strings.Contains(msg, "ToView") {
			found = true
		}
	}
	if !found {
		t.Fatalf("non-builder value-receiver mutation should still be flagged, issues: %v", issues)
	}
}

func TestIssue3742IndexAssignmentBlindSpotPinned(t *testing.T) {

	src := `package p

type Buf struct{ arr [4]int }

func (b Buf) SetFirst(v int) { b.arr[0] = v }
`
	issues := checkValueRecvMutation("buf.go", "", src)
	for _, msg := range issues {
		if strings.Contains(msg, "SetFirst") {
			t.Fatalf("index assignment is a declared blind spot but was flagged: %s", msg)
		}
	}
}

func TestIssue3742BuilderDeltaSuppressionConsistent(t *testing.T) {

	oldSrc := `package p

type Config struct{ name, tag string }

func (c Config) WithTag(t string) Config { c.tag = t; return c }

func (c Config) Bad() { c.name = "x" }
`
	newSrc := `package p

type Config struct{ name, tag string }

func (c Config) WithTag(t string) Config { c.tag = t; return c }

func (c Config) Bad() { c.name = "y" }
`
	issues := checkValueRecvMutation("cfg.go", oldSrc, newSrc)
	for _, msg := range issues {
		if strings.Contains(msg, "WithTag") {
			t.Fatalf("builder flagged in delta pass: %s", msg)
		}
		if strings.Contains(msg, "Bad") {
			t.Fatalf("pre-existing Bad mutation should be delta-suppressed: %s", msg)
		}
	}
}

// ---- from zz_issue3758_test.go ----

func vrmIssues3758(t *testing.T, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "probe.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var issues []string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			vrmCheckFunc(fn, fset, "probe.go", &issues, nil)
		}
	}
	return issues
}

func TestIssue3758_ReturnNewValueIdiomExempt(t *testing.T) {
	src := `package p
type Counter struct{ count int }
func (c Counter) Add(n int) Counter { c.count += n; return c }
func (c Counter) Bump() (Counter, int) { c.count++; return c, c.count }
`
	if issues := vrmIssues3758(t, src); len(issues) != 0 {
		t.Fatalf("return-new-value idiom must be exempt, got: %v", issues)
	}
}

func TestIssue3758_ShadowedReceiverNameNotFlagged(t *testing.T) {
	src := `package p
type T struct{ field int }
func (t T) Method(x int) int {
	t := T{field: x} // shadows the receiver name
	t.field = 5
	return t.field
}
`
	if issues := vrmIssues3758(t, src); len(issues) != 0 {
		t.Fatalf("shadowed-name mutation must not flag the receiver, got: %v", issues)
	}
}

func TestIssue3758_GenuineLostMutationStillFlagged(t *testing.T) {
	src := `package p
type T struct{ field int }
func (t T) Set(v int) {
	t.field = v // genuinely lost - no return, no shadow
}
`
	if issues := vrmIssues3758(t, src); len(issues) == 0 {
		t.Fatal("a genuine lost mutation must still be flagged")
	}
}

// ---- from zz_issue545_test.go ----

func TestIssue545HTML5ImplicitListItems(t *testing.T) {
	if got := checkTagBalance("list.html", `<ul><li>one<li>two</ul>`); got != "" {
		t.Errorf("legal implicit <li> closing flagged: %s", got)
	}
}

func TestIssue545HTML5ImplicitTableCells(t *testing.T) {
	if got := checkTagBalance("table.html", `<table><tr><td>a<td>b</table>`); got != "" {
		t.Errorf("legal implicit <td> closing flagged: %s", got)
	}
	if got := checkTagBalance("rows.html", `<table><tr><td>a<tr><td>b</table>`); got != "" {
		t.Errorf("legal implicit <td>/<tr> chain closing flagged: %s", got)
	}
}

func TestIssue545HTML5SiblingParagraphs(t *testing.T) {
	if got := checkTagBalance("p.html", `<p>one<p>two`); got != "" {
		t.Errorf("legal trailing optional <p> siblings flagged: %s", got)
	}
	if got := checkTagBalance("pdiv.html", `<div><p>text</div>`); got != "" {
		t.Errorf("legal </div> closing an open <p> flagged: %s", got)
	}
}

func TestIssue545DefinitionListsAndOptions(t *testing.T) {
	if got := checkTagBalance("dl.html", `<dl><dt>term<dd>def<dt>t2<dd>d2</dl>`); got != "" {
		t.Errorf("legal implicit <dt>/<dd> closing flagged: %s", got)
	}
	if got := checkTagBalance("sel.html", `<select><option>a<option>b</select>`); got != "" {
		t.Errorf("legal implicit <option> closing flagged: %s", got)
	}
}

func TestIssue545GenuineMismatchesStillFlagged(t *testing.T) {

	if got := checkTagBalance("bad.html", `<ul><li>one</ol>`); got == "" {
		t.Error("ul/ol mismatch not flagged")
	}

	if got := checkTagBalance("bad2.html", `<div><span></div>`); got == "" {
		t.Error("div/span mismatch not flagged")
	}
	if got := checkTagBalance("bad3.html", `<div><p>a</span>`); got == "" {
		t.Error("stray </span> not flagged")
	}

	if got := checkTagBalance("bad4.html", `<div><p>text`); got == "" {
		t.Error("unclosed <div> not flagged")
	}
}

func TestIssue545JSXAndXHTMLStayStrict(t *testing.T) {

	if got := checkTagBalance("List.jsx", `<ul><li>one<li>two</ul>`); got == "" {
		t.Error("JSX implicit <li> closing must stay strict (not flagged)")
	}

	if got := checkTagBalance("page.xhtml", `<ul><li>one<li>two</ul>`); got == "" {
		t.Error("XHTML implicit <li> closing must stay strict (not flagged)")
	}

	if got := checkTagBalance("feed.xml", `<item>a<item>b</channel>`); got == "" {
		t.Error("XML implicit closing must stay strict (not flagged)")
	}
}

// ---- from zz_issue550_test.go ----

func TestIssue550_NormalizeReconcilePath_AbsoluteMatchesRelative(t *testing.T) {
	wd := "/w/repo"
	abs := normalizeReconcilePath(wd, "/w/repo/internal/agent/foo.go")
	rel := normalizeReconcilePath(wd, "internal/agent/foo.go")
	if abs != rel {
		t.Fatalf("D1: absolute and git-relative forms of the same file must normalize equal: abs=%q rel=%q", abs, rel)
	}
	if rel != "internal/agent/foo.go" {
		t.Fatalf("D1: expected repo-root-relative canonical form, got %q", rel)
	}
}

func TestIssue550_NormalizeReconcilePath_OutsideRepoStaysAbsolute(t *testing.T) {
	got := normalizeReconcilePath("/w/repo", "/tmp/other/x.go")
	if got != "/tmp/other/x.go" {
		t.Fatalf("D1: path outside workingDir must keep its absolute form, got %q", got)
	}
}

func TestIssue550_NormalizeReconcilePath_TrimsPadding(t *testing.T) {
	if got := normalizeReconcilePath("/w/repo", " internal/agent/foo.go\n"); got != "internal/agent/foo.go" {
		t.Fatalf("D2: whitespace-padded path must normalize cleanly, got %q", got)
	}
}

func TestIssue550_ReconcileAbsolutePathEditNotFlagged(t *testing.T) {
	dir := initGitRepo(t)
	foo := filepath.Join(dir, "internal", "agent", "foo.go")
	if err := os.MkdirAll(filepath.Dir(foo), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteCR(t, foo, "package agent\n")
	runGitCR(t, dir, "add", ".")
	runGitCR(t, dir, "commit", "-m", "init")

	mustWriteCR(t, foo, "package agent\n\nfunc Foo() {}\n")

	a := &Agent{changeReconcile: newChangeReconcileState(), workingDir: dir}
	stats := &RunStats{
		ToolCalls:   map[string]int{"edit_file": 1},
		FilesEdited: []string{foo},
	}
	msg := a.checkChangeReconcile(stats)
	if msg != "" {
		t.Fatalf("D1: absolute-path edit of the only changed file must reconcile, got: %s", msg)
	}
}

func TestIssue550_ShortDirTokenIsScopedNotAll(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{"go test ./db/", []string{"db"}},
		{"go build ./a", []string{"a"}},
		{"go test ./x/y/", []string{"x/y"}},
		{"go test ./...", []string{"ALL"}},
		{"go test", []string{"."}},
	}
	for _, c := range cases {
		got := coverageExtractVerifyScopes(c.cmd)
		if len(got) != len(c.want) {
			t.Errorf("B1: coverageExtractVerifyScopes(%q) = %v, want %v", c.cmd, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("B1: coverageExtractVerifyScopes(%q)[%d] = %q, want %q", c.cmd, i, got[i], c.want[i])
			}
		}
	}
}

func TestIssue550_ShortDirScopeDoesNotVerifyUnrelatedPackages(t *testing.T) {
	s := newEditCoverageState()
	s.recordToolCall("edit_file", `{"file_path":"/w/repo/internal/agent/a.go"}`)
	s.recordToolCall("edit_file", `{"file_path":"/w/repo/internal/config/b.go"}`)
	msg := s.recordToolCall("run_command", `{"command":"go test ./db/"}`)
	if msg == "" {
		t.Fatal("B1: `go test ./db/` must not mark unrelated edited packages VERIFIED (ALL inflation)")
	}
	for _, pkg := range []string{"internal/agent", "internal/config"} {
		if !strings.Contains(msg, pkg) {
			t.Errorf("B1: warning must list %s as UNVERIFIED, got: %s", pkg, msg)
		}
	}
}
