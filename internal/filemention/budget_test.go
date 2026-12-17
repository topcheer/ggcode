package filemention

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// createFiles writes n empty files named prefix + zero-padded index into dir,
// which must already exist. It avoids the per-file MkdirAll that writeFile
// does, so multi-thousand-entry fixtures stay cheap.
func createFiles(t testing.TB, dir string, n int, prefix string) {
	t.Helper()
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, fmt.Sprintf("%s%05d.txt", prefix, i))
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRecursiveFuzzySearchVisitCapStopsWalk proves the visited-entry budget
// bounds the walk deterministically: filepath.WalkDir visits entries in
// lexical order, so a matching file placed after thousands of non-matching
// ones is only reached when the walk is unbounded.
func TestRecursiveFuzzySearchVisitCapStopsWalk(t *testing.T) {
	root := t.TempDir()
	createFiles(t, root, 3000, "a")
	if err := os.WriteFile(filepath.Join(root, "zzz_match.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	got := RecursiveFuzzySearchBudgeted(root, "zzz_match", 4, 30, time.Hour, 100)
	if len(got) != 0 {
		t.Fatalf("visit cap not enforced: walk reached a file beyond the cap: %v", got)
	}

	got = RecursiveFuzzySearchBudgeted(root, "zzz_match", 4, 30, time.Hour, 1<<30)
	if len(got) != 1 || got[0] != "zzz_match.txt" {
		t.Fatalf("unbounded walk should find the match, got %v", got)
	}
}

// TestCompleteMentionLargeDirectoryStaysBounded guards the synchronous
// keystroke path: a directory larger than MaxCompletionScans must still
// return in bounded time and never more than MaxCompletions entries.
func TestCompleteMentionLargeDirectoryStaysBounded(t *testing.T) {
	dir := t.TempDir()
	createFiles(t, dir, MaxCompletionScans+1000, "f")

	start := time.Now()
	got := CompleteMention("", dir, nil)
	elapsed := time.Since(start)

	if len(got) != MaxCompletions {
		t.Fatalf("expected exactly the %d-completion cap, got %d", MaxCompletions, len(got))
	}
	if elapsed > 10*time.Second {
		t.Fatalf("completion scan over %d entries took %v; budget not enforced", MaxCompletionScans+1000, elapsed)
	}
}

// TestRecursiveFuzzySearchLargeTreeStaysBounded guards the fuzzy fallback on
// a tree large enough to exhaust the visit cap if the budget were ignored.
func TestRecursiveFuzzySearchLargeTreeStaysBounded(t *testing.T) {
	root := t.TempDir()
	const dirs, perDir = 100, 100
	for d := 0; d < dirs; d++ {
		dir := filepath.Join(root, fmt.Sprintf("d%03d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		createFiles(t, dir, perDir, "f")
	}

	start := time.Now()
	got := RecursiveFuzzySearch(root, "zzznomatch", 8, 30)
	elapsed := time.Since(start)

	if len(got) != 0 {
		t.Fatalf("expected no matches, got %v", got)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("search over %d files took %v; budget not enforced", dirs*perDir, elapsed)
	}
}

func BenchmarkCompleteMentionLargeDirectory(b *testing.B) {
	dir := b.TempDir()
	createFiles(b, dir, 20000, "f")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		CompleteMention("f", dir, nil)
	}
}

func BenchmarkRecursiveFuzzySearchLargeTree(b *testing.B) {
	root := b.TempDir()
	for d := 0; d < 100; d++ {
		dir := filepath.Join(root, fmt.Sprintf("d%03d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		createFiles(b, dir, 100, "f")
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		RecursiveFuzzySearch(root, "zzznomatch", 8, 30)
	}
}
