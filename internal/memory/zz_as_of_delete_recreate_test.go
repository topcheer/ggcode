package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Same-second delete + recreate on a second-granularity-mtime filesystem (the
// Debian rig condition; found by the #6245 review): a key deleted and recreated
// inside one second must still be found for every later as_of. The live file
// and the tombstone file carry whole-second mtimes (as such a filesystem
// stores them); the tombstone's filename keeps its real nanosecond stamp.
func TestReadMemoryAsOf_SameSecondDeleteRecreateOnCoarseFS(t *testing.T) {
	am := NewProjectAutoMemory(t.TempDir())
	if err := am.SaveMemory("phoenix", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := am.DeleteMemory("phoenix"); err != nil {
		t.Fatal(err)
	}
	if err := am.SaveMemory("phoenix", "v2-recreated"); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(am.Dir(), "phoenix.md")
	info, err := os.Stat(live)
	if err != nil {
		t.Fatal(err)
	}
	whole := info.ModTime().Truncate(time.Second)
	tombs, _ := filepath.Glob(filepath.Join(am.Dir(), historyDirName, "phoenix.tombstone.*"))
	archives, _ := filepath.Glob(filepath.Join(am.Dir(), historyDirName, "phoenix.*.md"))
	for _, p := range append(append([]string{live}, tombs...), archives...) {
		if err := os.Chtimes(p, whole, whole); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("all mtimes now %s; tombstone(s) %d, archived copy(copies) %d", whole, len(tombs), len(archives))

	// as_of well after the recreate: the recreated content must be found.
	content, _, found, err := am.ReadMemoryAsOf("phoenix", time.Now().Add(time.Hour))
	if err != nil || !found {
		t.Fatalf("as_of after a same-second delete+recreate must find v2-recreated: found=%v err=%v", found, err)
	}
	if content != "v2-recreated" {
		t.Fatalf("content = %q, want v2-recreated", content)
	}
}
