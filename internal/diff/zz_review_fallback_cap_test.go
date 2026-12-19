package diff

import (
	"fmt"
	"strings"
	"testing"
)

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
