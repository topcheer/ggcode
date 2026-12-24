package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestReadMemoryAsOf_SameSecondRewriteUsesTheArchiveStamp reproduces the
// Debian rig condition: the archived v1 copy and the live v2 file carry the
// same second-truncated mtime, so ordering by mtime alone ("last version
// with mtime <= as_of") answers v2 for any as_of inside that second. The
// archive stamp in v1's filename is the real boundary.
func TestReadMemoryAsOf_SameSecondRewriteUsesTheArchiveStamp(t *testing.T) {
	am := NewProjectAutoMemory(t.TempDir())
	if err := am.SaveMemory("build-process", "v1 content"); err != nil {
		t.Fatal(err)
	}
	if err := am.SaveMemory("build-process", "v2 content"); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(am.Dir(), "build-process.md")
	copies, err := filepath.Glob(filepath.Join(am.Dir(), historyDirName, "build-process.*.md"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("expected exactly one archived copy, got %v (err=%v)", copies, err)
	}
	stamp, ok := archiveStamp(filepath.Base(copies[0]))
	if !ok {
		t.Fatalf("archive stamp must parse from %q", filepath.Base(copies[0]))
	}

	// The Debian condition: second-granular mtimes on both versions.
	T := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{copies[0], live} {
		if err := os.Chtimes(p, T, T); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name string
		asOf time.Time
		want string
	}{
		{"same second, before the rewrite", T.Add(500 * time.Millisecond), "v1 content"},
		{"one nanosecond before the stamp", stamp.Add(-time.Nanosecond), "v1 content"},
		{"exactly at the archive stamp", stamp, "v2 content"},
		{"after the stamp", stamp.Add(time.Hour), "v2 content"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content, _, found, err := am.ReadMemoryAsOf("build-process", tc.asOf)
			if err != nil || !found {
				t.Fatalf("as_of %s: found=%v err=%v", tc.asOf, found, err)
			}
			if content != tc.want {
				t.Fatalf("as_of %s: content = %q, want %q", tc.asOf, content, tc.want)
			}
		})
	}

	// held is still the chosen version's own mtime.
	if _, held, _, _ := am.ReadMemoryAsOf("build-process", T.Add(500*time.Millisecond)); !held.Equal(T) {
		t.Fatalf("held = %s, want the chosen version's mtime %s", held, T)
	}
	if _, _, found, _ := am.ReadMemoryAsOf("build-process", T.Add(-time.Second)); found {
		t.Fatal("as_of before the first version must not be found")
	}
}

// TestArchiveStamp_ParsesBothNameShapes: plain and pid-collision archive
// names yield the nanosecond UTC stamp; anything else is "not a stamp".
func TestArchiveStamp_ParsesBothNameShapes(t *testing.T) {
	want := time.Date(2026, 1, 2, 15, 4, 5, 123456789, time.UTC)
	for _, name := range []string{
		"build-process.20260102T150405.123456789.md",
		"build-process.20260102T150405.123456789.4242.md",
		"dotted.key.20260102T150405.123456789.md",
		"dotted.key.20260102T150405.123456789.4242.md",
	} {
		got, ok := archiveStamp(name)
		if !ok || !got.Equal(want) {
			t.Errorf("archiveStamp(%q) = %v, %v; want %v, true", name, got, ok, want)
		}
	}
	for _, name := range []string{
		"build-process.md",
		"build-process",
		"build-process.20260102T150405.md",
		"build-process.not-a-stamp.md",
		"build-process.20260102T150405.abc.md",
		"build-process.20260102T150405.abc.4242.md",
	} {
		if got, ok := archiveStamp(name); ok {
			t.Errorf("archiveStamp(%q) = %v, true; want not ok", name, got)
		}
	}
}
