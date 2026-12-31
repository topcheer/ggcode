// match regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_d1_resolve_target_test.go ----

// #5209 D1: resolveTarget disambiguation probe - unit tests for the
// non-browser surfaces (JS construction, placeholder injection, error
// classification). Browser-level behavior is covered by the integration
// suite; these pin the contract pieces reviewers asked for (verdict §6.1 ②:
// ambiguity reports with top-5 candidates).

func TestResolveTargetProbeJSPlaceholderInjection(t *testing.T) {
	out := replaceSelectorPlaceholder(resolveTargetProbeJS, `.btn[class="a"]`)
	if strings.Contains(out, "__SEL__") {
		t.Fatal("placeholder not replaced")
	}
	// The selector must appear JSON-quoted exactly once in the querySelectorAll call.
	if strings.Count(out, `document.querySelectorAll(".btn[class=\"a\"]")`) != 1 {
		t.Errorf("selector not injected as a single JSON-quoted literal:\n%.200s", out)
	}
	// Injected selector must not be able to break out of the string literal.
	if strings.Contains(out, `"__proto__`) && strings.Contains(out, `");`) {
		t.Error("possible literal breakout via crafted selector")
	}
}

func TestIsProbeTransportError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("resolve target probe failed: context deadline exceeded"), true},
		{errors.New("resolve target probe returned malformed data: unexpected end of JSON"), true},
		{errors.New(`no element matches selector ".x"`), false},
		{errors.New(`selector ".x" matches 3 elements with no unique visible one (top candidates: ...)`), false},
	}
	for _, tc := range cases {
		if got := isProbeTransportError(tc.err); got != tc.want {
			t.Errorf("isProbeTransportError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// precheckTarget must degrade to nil (legacy path) on transport errors and
// gate with an error result on semantic findings. The transport side is
// exercised with a cancelled context, which makes the chromedp probe fail
// without a browser.
func TestPrecheckTargetDegradesOnTransportFailure(t *testing.T) {
	b := &Browser{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // probe will fail immediately with a context error
	if res := b.precheckTarget(ctx, ".anything"); res != nil {
		t.Errorf("precheckTarget on cancelled ctx must degrade to nil, got %+v", res)
	}
}

func TestClickAtMatchJS(t *testing.T) {
	js := clickAtMatchJS(`.buy`, 2)
	for _, want := range []string{`document.querySelectorAll(".buy")`, `m[2].click()`, `m.length <= 2`} {
		if !strings.Contains(js, want) {
			t.Errorf("clickAtMatchJS missing %q in:\n%s", want, js)
		}
	}
}

// ---- from zz_issue2146_test.go ----

func TestIssue2146_ExtractAttrMatchNestedSameName(t *testing.T) {
	long := "<span>" + strings.Repeat("x", 150) + "</span>"
	html := `<body><div role="main"><nav>menu</nav>` + long + `<section>` + long + `</section></div></body>`
	got := extractAttrMatch(html, "role", "main")
	if got == "" {
		t.Fatal("extractAttrMatch must capture the main container")
	}
	if !strings.Contains(got, "section") {
		t.Fatal("capture truncated at the first child closing tag")
	}
}

func zz2146min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestIssue2146_ExtractByIDDoesNotTruncateAtFirstChild(t *testing.T) {
	long := "<p>" + strings.Repeat("word ", 60) + "</p>"
	html := `<html><body><div id="content"><h1>Short title</h1>` + long + `<p>tail paragraph with plenty of words to survive the length floor check</p></div></body></html>`
	got := extractByID(html, "content")
	if got == "" {
		t.Fatal("extractByID must capture the whole container, not fail on the short first child")
	}
	if !strings.Contains(got, "tail paragraph") {
		t.Fatalf("capture truncated before the container end: %q", got[:zz2146min(120, len(got))])
	}
	if !strings.Contains(got, "Short title") {
		t.Fatal("capture must include the first child")
	}
}

// ---- from zz_issue2159_test.go ----

func TestExtractAttrMatchDoesNotMatchDataRole(t *testing.T) {
	wrong := `<div data-role="main">` + strings.Repeat("WRONG ", 40) + `</div>`
	real := `<div role="main">` + strings.Repeat("REAL ", 40) + `</div>`
	html := "<body>" + wrong + real + "</body>"

	got := extractAttrMatch(html, "role", "main")
	if got == "" || !strings.Contains(got, "REAL") || strings.Contains(got, "WRONG") {
		t.Fatalf("data-role container won: %q", got)
	}
}

func zz2159min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestExtractFirstTagNestedSameName(t *testing.T) {
	inner := "<article><p>" + strings.Repeat("comment ", 20) + "</p></article>"
	main := "<p>MAINBODY " + strings.Repeat("real ", 40) + "</p>"
	html := "<article>" + inner + main + "</article>"

	got := extractFirstTag(html, "article")
	if got == "" {
		t.Fatal("extraction failed")
	}
	if !strings.Contains(got, "MAINBODY") {
		t.Fatalf("nested same-name comment block replaced the real body: %q...", got[:zz2159min(80, len(got))])
	}
	if !strings.Contains(got, "comment") {
		t.Fatal("inner block must still be INSIDE the capture")
	}
}

func TestExtractByIDDoesNotMatchDataID(t *testing.T) {
	wrong := `<div data-id="content">` + strings.Repeat("WRONG ", 40) + `</div>`
	real := `<div id="content">` + strings.Repeat("REAL ", 40) + `</div>`
	html := "<body>" + wrong + real + "</body>"

	got := extractByID(html, "content")
	if got == "" {
		t.Fatal("real id container starved by a data-id false match")
	}
	if strings.Contains(got, "WRONG") || !strings.Contains(got, "REAL") {
		t.Fatalf("data-id container won over the real id container: %q...", got[:zz2159min(60, len(got))])
	}
}

// ---- from zz_issue4089_fileguard_test.go ----

func TestMatchDoubleStarNoPrefixMultiSegmentSuffix(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{

		{"**/secrets/**", "src/secrets/key.pem", true},
		{"**/secrets/**", "secrets/key.pem", true},
		{"**/secrets/**", "a/b/secrets/c/d.pem", true},
		{"**/secrets/**", "src/other/key.pem", false},
		{"**/secrets/**", "src/xsecrets/key.pem", false},

		{"**/secrets/**", "src/secrets", true},

		{"**/config/prod.yaml", "src/config/prod.yaml", true},
		{"**/config/prod.yaml", "config/prod.yaml", true},
		{"**/config/prod.yaml", "src/config/dev.yaml", false},

		{"**/*.pem", "src/secrets/key.pem", true},
		{"**/*.pem", "src/secrets/key.txt", false},
	}
	for _, c := range cases {
		got, err := matchDoubleStar(c.pattern, c.name)
		if err != nil {
			t.Errorf("matchDoubleStar(%q, %q) error: %v", c.pattern, c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("matchDoubleStar(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

// ---- from zz_issue4459_test.go ----

func TestXdLiteralPatternNeutralizesMatchAllRegex(t *testing.T) {
	cases := map[string]string{
		".":         `\.`,
		".*":        `\.\*`,
		"^":         `\^`,
		"Firefox":   `Firefox`,
		"a|b":       `a\|b`,
		"(edgy)":    `\(edgy\)`,
		"  spaced ": `spaced`,
	}
	for in, want := range cases {
		if got := xdLiteralPattern(in); got != want {
			t.Errorf("xdLiteralPattern(%q) = %q, want %q", in, got, want)
		}
	}

	if got := xdLiteralPattern("."); got != `\.` {
		t.Fatalf("literal quote of '.' changed: %q", got)
	}
}

func TestYdoClickCodeFullButtonMapping(t *testing.T) {
	cases := map[string]string{
		"":       "0xC0",
		"left":   "0xC0",
		"right":  "0xC1",
		"middle": "0xC2",
	}
	for in, want := range cases {
		got, err := ydoClickCode(in)
		if err != nil || got != want {
			t.Errorf("ydoClickCode(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	if _, err := ydoClickCode("sideways"); err == nil {
		t.Error("ydoClickCode(unknown) must error, not silently map to left")
	}
}

func TestYdoButtonMaskFullButtonMapping(t *testing.T) {
	cases := map[string]int{
		"":       0x0,
		"left":   0x0,
		"right":  0x1,
		"middle": 0x2,
	}
	for in, want := range cases {
		got, err := ydoButtonMask(in)
		if err != nil || got != want {
			t.Errorf("ydoButtonMask(%q) = %#x, %v; want %#x, nil", in, got, err, want)
		}
	}
	if _, err := ydoButtonMask("sideways"); err == nil {
		t.Error("ydoButtonMask(unknown) must error, not silently map to left")
	}
}

// ---- from zz_issue4786_test.go ----

// Issue #4786 (S-15): multi_edit_file non-unique anchors must report match
// line numbers, and a batch whose edits overlap must surface the overlap in
// the same first plan round instead of failing a later round after the
// non-unique anchor is fixed.

func TestIssue4786_MultiEditNonUniqueAnchorReportsLineNumbers(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "i18n.go")
	content := "header\nswitch x {\ncase \"save\":\n\tlabel = \"OK\"\ncase \"cancel\":\n\tlabel = \"NO\"\n}\nswitch y {\ncase \"save\":\n\tlabel = \"YES\"\ncase \"cancel\":\n\tlabel = \"NOPE\"\n}\nfooter\n"
	if err := os.WriteFile(fp, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	me := MultiEditFile{}
	input, _ := json.Marshal(map[string]interface{}{
		"file_path": fp,
		"edits": []map[string]string{
			{"old_text": "case \"save\":", "new_text": "case \"saveAs\":"},
		},
	})
	result, err := me.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected uniqueness error, got success: %s", result.Content)
	}
	if !strings.Contains(result.Content, "found 2 times") {
		t.Errorf("expected match count in error, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "Matches start at line(s): 3, 9.") {
		t.Errorf("expected match line numbers 3, 9 in error, got: %s", result.Content)
	}
}

func TestIssue4786_MultiEditOverlapSurfacesInFirstPlanRound(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "blocks.txt")
	// Structurally identical blocks: non-unique anchor at edits[0] plus an
	// overlapping pair at edits[1]/edits[2]. Pre-fix behavior returned only
	// the edits[0] uniqueness error; the overlap fired in a second round
	// after the anchor was disambiguated.
	content := "alpha\ndup block\nbeta\ndup block\ngamma\nmiddle segment here\ndelta\n"
	if err := os.WriteFile(fp, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	me := MultiEditFile{}
	input, _ := json.Marshal(map[string]interface{}{
		"file_path": fp,
		"edits": []map[string]string{
			{"old_text": "dup block", "new_text": "unique A"},
			{"old_text": "gamma\nmiddle segment", "new_text": "GAMMA"},
			{"old_text": "middle segment here", "new_text": "SEGMENT"},
		},
	})
	result, err := me.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected error, got success: %s", result.Content)
	}
	if !strings.Contains(result.Content, "found 2 times") {
		t.Errorf("expected edits[0] uniqueness error in first round, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "Matches start at line(s): 2, 4.") {
		t.Errorf("expected edits[0] match line numbers in first round, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "edits[1] and edits[2]: overlapping matches") {
		t.Errorf("expected overlap conflict surfaced in first round, got: %s", result.Content)
	}
}

func TestIssue4786_MultiEditAggregatesAllPerEditErrors(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "mixed.txt")
	content := "one\ntwo\nthree\nfour\nfive\n"
	if err := os.WriteFile(fp, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	me := MultiEditFile{}
	input, _ := json.Marshal(map[string]interface{}{
		"file_path": fp,
		"edits": []map[string]string{
			{"old_text": "two", "new_text": "TWO"},
			{"old_text": "missing anchor", "new_text": "X"},
			{"old_text": "four", "new_text": "FOUR"},
		},
	})
	result, err := me.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected error, got success: %s", result.Content)
	}
	// edits[1] not-found must not mask valid edits; the whole batch is
	// rejected, and the error must name the failing edit index.
	if !strings.Contains(result.Content, "edits[1]: old_text not found in file") {
		t.Errorf("expected edits[1] not-found error, got: %s", result.Content)
	}
}

func TestIssue4786_MatchLineHintTruncationNote(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 15; i++ {
		sb.WriteString("dup\n")
	}
	hint := MatchLineHint(15, MatchLines(sb.String(), "dup"))
	if !strings.Contains(hint, "Matches start at line(s): 1, 2, 3, 4, 5, 6, 7, 8, 9, 10 (showing first 10).") {
		t.Errorf("unexpected truncation note in hint: %s", hint)
	}
	if hint := MatchLineHint(0, nil); hint != "" {
		t.Errorf("expected empty hint for no matches, got: %s", hint)
	}
}

func TestIssue4786_MultiEditLooseMatchReportsLineNumbers(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "blocks.txt")
	// Two structurally identical blocks whose indentation differs from the
	// probe old_text: whitespace-tolerant matching counts both.
	content := "alpha\n\t\tif x {\n\t\t\tdo()\n\t\t}\nbeta\n\tif x {\n\t\tdo()\n\t}\ngamma\n"
	if err := os.WriteFile(fp, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	me := MultiEditFile{}
	input, _ := json.Marshal(map[string]interface{}{
		"file_path": fp,
		"edits": []map[string]string{
			{"old_text": "\t if x {\n\t\t do()\n\t }", "new_text": "X"},
		},
	})
	result, err := me.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected loose-match uniqueness error, got success: %s", result.Content)
	}
	if !strings.Contains(result.Content, "whitespace-tolerant matching") {
		t.Errorf("expected whitespace-tolerant error, got: %s", result.Content)
	}
	if !strings.Contains(result.Content, "Loose matches start at line(s): 2, 6.") {
		t.Errorf("expected loose match line numbers, got: %s", result.Content)
	}
}
