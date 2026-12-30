// diff regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package diff

import (
	"fmt"
	"strings"
	"testing"
)

// ---- from zz_issue537_fix_test.go ----

func TestSplitLinesEmptyReturnsNil(t *testing.T) {
	got := splitLines("")
	if got == nil {
		return
	}
	if len(got) != 0 {
		t.Fatalf("splitLines(\"\") = %q (len %d), want nil/empty", got, len(got))
	}
}

func TestCountChangesEmptyToContent(t *testing.T) {
	additions, deletions := CountChanges("", "a")
	if additions != 1 || deletions != 0 {
		t.Fatalf("CountChanges(\"\", \"a\") = +%d -%d, want +1 -0 (no phantom deletion)", additions, deletions)
	}

	additions, deletions = CountChanges("", "line1\nline2\n")
	if additions != 2 || deletions != 0 {
		t.Fatalf("CountChanges(\"\", \"line1\\nline2\\n\") = +%d -%d, want +2 -0", additions, deletions)
	}

	additions, deletions = CountChanges("a", "")
	if additions != 0 || deletions != 1 {
		t.Fatalf("CountChanges(\"a\", \"\") = +%d -%d, want +0 -1", additions, deletions)
	}
}

func TestUnifiedDiffEmptyToContentNoPhantomDeletion(t *testing.T) {
	result := UnifiedDiff("", "hello\nworld\n", 3)
	if strings.Contains(result, "- ") {
		t.Fatalf("expected no deletion lines for file creation, got:\n%s", result)
	}
	if !strings.Contains(result, "+ hello") || !strings.Contains(result, "+ world") {
		t.Fatalf("expected addition lines, got:\n%s", result)
	}
}

func TestUnifiedDiffHunkHeadersHaveLineNumbers(t *testing.T) {
	old := "line1\nline2\nline3\nline4\nline5\n"
	new := "line1\nmodified\nline3\nline4\nchanged\n"
	result := UnifiedDiff(old, new, 1)

	if !strings.Contains(result, "@@ -") || !strings.Contains(result, " @@") {
		t.Fatalf("expected standard hunk headers \"@@ -l,s +l,s @@\", got:\n%s", result)
	}
	for _, ln := range strings.Split(result, "\n") {
		if ln == "" {
			continue
		}
		if ln == "@@" {
			t.Fatalf("bare \"@@\" marker leaked (invalid unified diff):\n%s", result)
		}
	}

	if !strings.Contains(result, "@@ -1,") || !strings.Contains(result, " +1,") {
		t.Fatalf("expected first hunk header anchored at line 1, got:\n%s", result)
	}
}

func TestUnifiedDiffMultipleHunksEachHeadered(t *testing.T) {
	old := "a\nb\nc\nd\ne\nf\ng\nh\n"
	new := "a\nB\nc\nd\ne\nf\ng\nH\n"
	result := UnifiedDiff(old, new, 0)

	headers := 0
	for _, ln := range strings.Split(result, "\n") {
		if strings.HasPrefix(ln, "@@ -") {
			headers++
		}
	}
	if headers != 2 {
		t.Fatalf("expected 2 hunk headers for two separated changes, got %d:\n%s", headers, result)
	}
	if !strings.Contains(result, "@@ -2,1 +2,1 @@") {
		t.Fatalf("expected header \"@@ -2,1 +2,1 @@\" for line-2 change, got:\n%s", result)
	}
}

func TestUnifiedDiffCreationHunkHeader(t *testing.T) {
	result := UnifiedDiff("", "brand new\ncontent\n", 1)
	if !strings.Contains(result, "@@ -0,0 +1,2 @@") {
		t.Fatalf("expected creation header \"@@ -0,0 +1,2 @@\", got:\n%s", result)
	}
}

// ---- from zz_review_fallback_cap_test.go ----

func bigLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	return lines
}

// fastDiffFallback only trims the common prefix/suffix, so two edits far
// apart in a >5000-line file dumped every line in between as -/+ noise
// (~10000 lines for a two-line change). The changed blocks are now folded.
func TestFastDiffFallbackCapsFarApartChanges(t *testing.T) {
	const n = 5000
	oldLines := bigLines(n)
	newLines := append([]string(nil), oldLines...)
	newLines[5] = "changed line 5"
	newLines[n-5] = "changed line 4995"

	got := UnifiedDiff(strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"), 3)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")

	// header + 3 context + (12 + marker + 12) per block + 3 context
	if len(lines) > 60 {
		t.Fatalf("fallback diff has %d lines for a 2-line change in a %d-line file, want bounded output", len(lines), n)
	}
	if !strings.Contains(got, "diff truncated") {
		t.Errorf("truncation header missing:\n%s", got)
	}
	// prefix=5, suffix=4 -> each block holds 4991 lines, 12 kept at each end.
	if !strings.Contains(got, "(... 4967 more changed lines ...)\n") {
		t.Errorf("middle fold marker missing or wrong count:\n%s", got)
	}
	if strings.Count(got, "(... ") != 2 {
		t.Errorf("expected one fold marker per changed block, got %d", strings.Count(got, "(... "))
	}
	for _, want := range []string{"- line 5\n", "+ changed line 5\n", "- line 4995\n", "+ changed line 4995\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("far-apart edit %q not visible in the folded output:\n%s", want, got)
		}
	}
}

// A block at or under the cap is emitted verbatim: the fold must not kick in
// for ordinary small edits.
func TestFastDiffFallbackKeepsSmallBlocksVerbatim(t *testing.T) {
	oldLines := bigLines(5000)
	newLines := append([]string(nil), oldLines...)
	for i := 10; i < 30; i++ { // 20 changed lines < cap
		newLines[i] = fmt.Sprintf("changed %d", i)
	}

	got := UnifiedDiff(strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"), 3)
	if strings.Contains(got, "(... ") {
		t.Errorf("fold marker must not appear for a block under the cap:\n%s", got)
	}
	if strings.Count(got, "- ") != 20 || strings.Count(got, "+ ") != 20 {
		t.Errorf("changed lines = %d/-, %d/+, want 20/20", strings.Count(got, "- "), strings.Count(got, "+ "))
	}
}
