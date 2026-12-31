// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package daemon

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// ---- from zz_issue2739_test.go ----

func TestIssue2739_IdentityMatchesRestartedCmdline(t *testing.T) {
	orig := testProcessCmdline
	t.Cleanup(func() { testProcessCmdline = orig })

	cmdline := strings.Join([]string{
		"/usr/local/bin/ggcode", "--config", "/home/u/.ggcode/ggcode.yaml",
		"daemon", "--follow", "--__daemonized", "--resume", "abc123",
	}, "\x00")
	testProcessCmdline = func(int) string { return cmdline }
	if !daemonIdentityMatches(1234, "/home/u/proj") {
		t.Fatalf("restarted daemon cmdline with --__daemonized must match identity")
	}

	noMarker := strings.Join([]string{
		"/usr/local/bin/ggcode", "--config", "/x.yaml", "daemon", "--follow",
	}, "\x00")
	testProcessCmdline = func(int) string { return noMarker }
	if daemonIdentityMatches(1234, "/home/u/proj") {
		t.Fatalf("cmdline without markers must not match daemon identity")
	}
}

// ---- from zz_issue3462_test.go ----

func TestIssue3462_TruncateRunesSafeBoundary(t *testing.T) {

	s := strings.Repeat("中", 20)
	for _, cut := range []int{1, 2, 4, 58, 61} {
		got := truncateRunesSafe(s, cut)
		if !utf8.ValidString(got) {
			t.Fatalf("cut %d produced invalid UTF-8", cut)
		}
		if len(got) > cut {
			t.Fatalf("cut %d produced %d bytes", cut, len(got))
		}
	}
	if got := truncateRunesSafe(s, 60); got != s {
		t.Fatalf("in-boundary cut must be identity")
	}
}

func TestIssue3462_TruncateForTerminalCJK(t *testing.T) {

	text := strings.Repeat("中", 40)
	got := truncateForTerminal(text, 100)
	if !utf8.ValidString(got) {
		t.Fatalf("truncateForTerminal emitted invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("ellipsis suffix missing: %q", got)
	}

	if n := len(got) - 3; n%3 != 0 {
		t.Fatalf("body byte length %d not a multiple of the CJK rune width", n)
	}
}

func TestIssue3462_SummarizeToolResultCJK(t *testing.T) {
	long := strings.Repeat("构建", 40)
	got := summarizeToolResult(long, 60)
	if !utf8.ValidString(got) {
		t.Fatalf("summarizeToolResult emitted invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("ellipsis suffix missing: %q", got)
	}

	if got := summarizeToolResult("ok", 60); got != "ok" {
		t.Fatalf("short input must pass through, got %q", got)
	}
}

// ---- from zz_pr6195_edit_alias_test.go ----

// #6195: the follow display decodes old_text / new_text only; the arguments
// it is handed may still carry the camelCase / Anthropic aliases, and an
// aliased edit showed +0 -0 where the canonical one shows the real counts.
func TestFormatEditBodyReadsEditKeyAliases(t *testing.T) {
	const canonical = `{"file_path":"/x/a.go","old_text":"a\nb","new_text":"c"}`
	want := formatEditBody(LangEn, canonical, false)
	if !strings.Contains(want, "-1") || !strings.Contains(want, "+0") {
		t.Fatalf("canonical formatEditBody = %q, want the +0 -1 counts", want)
	}
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\nb","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a\nb","new_string":"c"}`,
	} {
		if got := formatEditBody(LangEn, args, false); got != want {
			t.Errorf("formatEditBody(%s) = %q, want the canonical counts %q", args, got, want)
		}
	}
	edits := formatEditBody(LangEn, `{"file_path":"/x/a.go","edits":[{"oldText":"a\nb\nc","newText":"d"}]}`, false)
	if !strings.Contains(edits, "-2") || !strings.Contains(edits, "+0") {
		t.Errorf("camelCase edits[] formatEditBody = %q, want the +0 -2 counts", edits)
	}
}
