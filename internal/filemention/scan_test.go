package filemention

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadDirBudgetedCapsEntries(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 300; i++ {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), "x")
	}

	entries, truncated, err := ReadDirBudgeted(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 10 {
		t.Fatalf("expected capped scan of 10 entries, got %d", len(entries))
	}
	if !truncated {
		t.Fatal("expected truncated=true when the directory has more entries than the cap")
	}

	entries, truncated, err = ReadDirBudgeted(dir, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 300 {
		t.Fatalf("expected full scan of 300 entries, got %d", len(entries))
	}
	if truncated {
		t.Fatal("expected truncated=false when the directory fits under the cap")
	}
	// Sorted by name, matching os.ReadDir semantics within the scanned set.
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Name() >= entries[i].Name() {
			t.Fatalf("entries not sorted: %s >= %s", entries[i-1].Name(), entries[i].Name())
		}
	}

	// Exact-cap directory: cap reached AND directory exhausted -> truncated=false.
	entries, truncated, err = ReadDirBudgeted(dir, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 300 || truncated {
		t.Fatalf("exact-cap scan: got %d entries truncated=%v, want 300 false", len(entries), truncated)
	}

	// Zero/negative cap is a no-op, not an error.
	for _, cap := range []int{0, -1} {
		entries, truncated, err = ReadDirBudgeted(dir, cap)
		if err != nil || entries != nil || truncated {
			t.Fatalf("cap %d: got %v %v %v", cap, entries, truncated, err)
		}
	}

	// Missing directory surfaces the error.
	if _, _, err := ReadDirBudgeted(filepath.Join(dir, "nope"), 10); !os.IsNotExist(err) {
		t.Fatalf("expected not-exist error, got %v", err)
	}
}

func TestReadFileCappedBoundsGrownFile(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.txt")
	writeFile(t, small, "hello")
	data, overLimit, err := ReadFileCapped(small, 100)
	if err != nil || overLimit || string(data) != "hello" {
		t.Fatalf("small file: data=%q overLimit=%v err=%v", data, overLimit, err)
	}

	big := filepath.Join(dir, "big.txt")
	writeFile(t, big, string(make([]byte, 200)))
	data, overLimit, err = ReadFileCapped(big, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !overLimit || data != nil {
		t.Fatalf("grown/oversized file not rejected: overLimit=%v data=%d bytes", overLimit, len(data))
	}

	// Exactly at the limit is still allowed.
	exact := filepath.Join(dir, "exact.txt")
	writeFile(t, exact, string(make([]byte, 100)))
	data, overLimit, err = ReadFileCapped(exact, 100)
	if err != nil || overLimit || len(data) != 100 {
		t.Fatalf("exact-size file: len=%d overLimit=%v err=%v", len(data), overLimit, err)
	}

	// Negative limit rejects without reading.
	data, overLimit, err = ReadFileCapped(small, -1)
	if err != nil || !overLimit || data != nil {
		t.Fatalf("negative limit: data=%v overLimit=%v err=%v", data, overLimit, err)
	}

	// Missing file surfaces the error.
	if _, _, err := ReadFileCapped(filepath.Join(dir, "nope"), 10); !os.IsNotExist(err) {
		t.Fatalf("expected not-exist error, got %v", err)
	}
}

func TestRecursiveFuzzySearch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "alpha.txt"), "x")
	writeFile(t, filepath.Join(root, "beta", "gamma.txt"), "x")
	writeFile(t, filepath.Join(root, ".git", "hidden.txt"), "x")
	writeFile(t, filepath.Join(root, "node_modules", "dep", "index.js"), "x")
	writeFile(t, filepath.Join(root, "vendor", "v.txt"), "x")
	writeFile(t, filepath.Join(root, "dist", "bundle.js"), "x")

	t.Run("subsequence match returns relative paths", func(t *testing.T) {
		got := RecursiveFuzzySearch(root, "gma", 4, 30)
		if len(got) != 1 || got[0] != filepath.Join("beta", "gamma.txt") {
			t.Fatalf("expected [beta/gamma.txt], got %v", got)
		}
	})

	t.Run("empty query matches every file", func(t *testing.T) {
		got := RecursiveFuzzySearch(root, "", 4, 30)
		if len(got) != 2 {
			t.Fatalf("expected 2 walkable files, got %v", got)
		}
	})

	t.Run("ignores vendored and VCS directories", func(t *testing.T) {
		for _, query := range []string{"index", "hidden", "vtxt", "bundle"} {
			if got := RecursiveFuzzySearch(root, query, 8, 30); len(got) != 0 {
				t.Errorf("query %q escaped the skip list: %v", query, got)
			}
		}
	})

	t.Run("respects maxResults", func(t *testing.T) {
		got := RecursiveFuzzySearch(root, "", 4, 1)
		if len(got) != 1 {
			t.Fatalf("expected 1 result, got %v", got)
		}
	})

	t.Run("respects maxDepth", func(t *testing.T) {
		if got := RecursiveFuzzySearchBudgeted(root, "", 0, 30, time.Hour, 1<<30); len(got) != 0 {
			t.Fatalf("maxDepth=0 must not descend, got %v", got)
		}
		got := RecursiveFuzzySearchBudgeted(root, "", 1, 30, time.Hour, 1<<30)
		if len(got) != 2 {
			t.Fatalf("maxDepth=1 should include first-level files, got %v", got)
		}
	})
}

func TestRecursiveFuzzySearchRespectsDeadline(t *testing.T) {
	root := t.TempDir()
	for d := 0; d < 20; d++ {
		dir := filepath.Join(root, fmt.Sprintf("d%02d", d))
		for f := 0; f < 10; f++ {
			writeFile(t, filepath.Join(dir, fmt.Sprintf("file%d.txt", f)), "x")
		}
	}

	start := time.Now()
	got := RecursiveFuzzySearchBudgeted(root, "zzznomatch", 4, 30, 0, 1<<30)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("zero-budget walk did not terminate early: %v", elapsed)
	}
	if len(got) != 0 {
		t.Fatalf("expected no matches, got %v", got)
	}
}

func TestFuzzySubsequenceMatch(t *testing.T) {
	tests := []struct {
		s     string
		query string
		want  bool
	}{
		{"main.go", "mgo", true},
		{"main.go", "omg", false},
		{"main.go", "", true},
		{"readme.md", "rdm", true},
		{"agent.go", "agentgo", true},
	}
	for _, tt := range tests {
		if got := fuzzySubsequenceMatch(tt.s, tt.query); got != tt.want {
			t.Errorf("fuzzySubsequenceMatch(%q, %q) = %v, want %v", tt.s, tt.query, got, tt.want)
		}
	}
}
