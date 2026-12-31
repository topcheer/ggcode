// delete regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue3880_test.go ----

func TestIssue3880_AsOfAfterDeleteFindsNothing(t *testing.T) {
	dir := t.TempDir()
	am := NewProjectAutoMemory(dir)
	if am == nil {
		t.Fatal("auto memory nil")
	}
	if err := am.SaveMemory("time-travel", "v1"); err != nil {
		t.Fatal(err)
	}
	midAt := time.Now()
	time.Sleep(10 * time.Millisecond)
	if err := am.DeleteMemory("time-travel"); err != nil {
		t.Fatal(err)
	}
	delAt := time.Now()
	time.Sleep(10 * time.Millisecond)

	if _, _, found, _ := am.ReadMemoryAsOf("time-travel", delAt); found {
		t.Fatal("as_of after delete must find nothing (tombstone)")
	}

	content, _, found, err := am.ReadMemoryAsOf("time-travel", midAt)
	if err != nil || !found {
		t.Fatalf("as_of before delete must resolve the archived version: found=%v err=%v", found, err)
	}
	if content != "v1" {
		t.Fatalf("pre-delete content = %q, want v1", content)
	}
}

func TestIssue3880_NestedLayerOrderPreservedWithinLayer(t *testing.T) {
	root := t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{root, filepath.Join(root, "pkg")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "GGCODE.md"), []byte("g"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "AGENTS.md"), []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, err := NestedProjectMemoryFilesForPath(filepath.Join(root, "pkg", "main.go"))
	if err != nil {
		t.Fatal(err)
	}

	var seq []string
	for _, f := range files {
		base := filepath.Base(f)
		if base == "GGCODE.md" || base == "AGENTS.md" {
			seq = append(seq, base+"@"+filepath.Base(filepath.Dir(f)))
		}
	}

	want := []string{
		"GGCODE.md@" + filepath.Base(root), "AGENTS.md@" + filepath.Base(root),
		"GGCODE.md@pkg", "AGENTS.md@pkg",
	}
	if len(seq) < 4 {
		t.Fatalf("expected two layers in output, got %v", seq)
	}
	for i := 0; i+3 < len(seq); i++ {
		if seq[i] == want[0] && seq[i+1] == want[1] && seq[i+2] == want[2] && seq[i+3] == want[3] {
			return
		}
	}
	t.Fatalf("layer order wrong: within-layer priority must be preserved, got %v", seq)
}

// ---- from zz_issue4334_test.go ----

func TestIssue4334_DoubleDeleteKeepsFirstGap(t *testing.T) {
	dir := t.TempDir()
	am := NewProjectAutoMemory(dir)
	if am == nil {
		t.Fatal("auto memory nil")
	}
	if err := am.SaveMemory("dd", "v1"); err != nil {
		t.Fatal(err)
	}
	preDelete := time.Now()
	time.Sleep(10 * time.Millisecond)
	if err := am.DeleteMemory("dd"); err != nil {
		t.Fatal(err)
	}
	firstGapAt := time.Now()
	time.Sleep(10 * time.Millisecond)
	if err := am.SaveMemory("dd", "v2"); err != nil {
		t.Fatal(err)
	}
	midV2 := time.Now()
	time.Sleep(10 * time.Millisecond)
	if err := am.DeleteMemory("dd"); err != nil {
		t.Fatal(err)
	}
	afterSecond := time.Now()
	time.Sleep(10 * time.Millisecond)

	if _, _, found, _ := am.ReadMemoryAsOf("dd", firstGapAt); found {
		t.Fatal("as_of in the first deleted gap must find nothing (tombstone overwrite regression)")
	}

	if _, _, found, _ := am.ReadMemoryAsOf("dd", afterSecond); found {
		t.Fatal("as_of after the second delete must find nothing")
	}

	if content, _, found, _ := am.ReadMemoryAsOf("dd", preDelete); !found || content != "v1" {
		t.Fatalf("pre-delete as_of = (%q, %v), want (v1, true)", content, found)
	}

	if content, _, found, _ := am.ReadMemoryAsOf("dd", midV2); !found || content != "v2" {
		t.Fatalf("recreated-interval as_of = (%q, %v), want (v2, true)", content, found)
	}
}

func TestIssue4334_LegacySingleTombstoneStillHonored(t *testing.T) {
	dir := t.TempDir()
	am := NewProjectAutoMemory(dir)
	if am == nil {
		t.Fatal("auto memory nil")
	}
	if err := am.SaveMemory("legacy-tomb", "v1"); err != nil {
		t.Fatal(err)
	}
	midAt := time.Now()
	time.Sleep(10 * time.Millisecond)
	if err := am.DeleteMemory("legacy-tomb"); err != nil {
		t.Fatal(err)
	}
	delAt := time.Now()
	time.Sleep(10 * time.Millisecond)

	hdir := filepath.Join(am.dir, historyDirName)
	safe := disambiguateKey("legacy-tomb", sanitizeKey("legacy-tomb"))
	matches, _ := filepath.Glob(filepath.Join(hdir, safe+".tombstone.*"))
	var legacyMTime time.Time
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil {
			legacyMTime = info.ModTime()
		}
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}
	if legacyMTime.IsZero() {
		t.Fatal("expected a timestamp-suffixed tombstone to reshape")
	}
	legacy := filepath.Join(hdir, safe+".tombstone")
	if err := os.WriteFile(legacy, []byte("legacy-tomb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(legacy, legacyMTime, legacyMTime); err != nil {
		t.Fatal(err)
	}

	if _, _, found, _ := am.ReadMemoryAsOf("legacy-tomb", delAt); found {
		t.Fatal("legacy single tombstone must still cut the interval after deletion")
	}

	if content, _, found, _ := am.ReadMemoryAsOf("legacy-tomb", midAt); !found || content != "v1" {
		t.Fatalf("pre-delete as_of = (%q, %v), want (v1, true)", content, found)
	}
}

// ---- from zz_issue4657_test.go ----

func issue4657MakeHdirUnwritable(t *testing.T, am *AutoMemory) {
	t.Helper()
	hdir := filepath.Join(am.dir, historyDirName)

	if err := os.MkdirAll(hdir, 0o755); err != nil {
		t.Fatalf("mkdir history: %v", err)
	}
	if err := os.Chmod(hdir, 0o500); err != nil {
		t.Fatalf("chmod history read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(hdir, 0o755) })
}

func issue4657LivePath(am *AutoMemory, key string) string {
	return filepath.Join(am.dir, disambiguateKey(key, sanitizeKey(key))+".md")
}

func TestIssue4657TombstoneFaultRollsBackRename(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-based fault injection does not fail for root")
	}
	am := NewAutoMemory()
	am.dir = t.TempDir()
	mustSaveMemory(t, am, "victim-key", "content that must survive a tombstone fault")

	issue4657MakeHdirUnwritable(t, am)

	err := am.DeleteMemory("victim-key")
	if err == nil {
		t.Fatal("delete unexpectedly succeeded with a read-only history dir")
	}

	if _, statErr := os.Stat(issue4657LivePath(am, "victim-key")); statErr != nil {
		t.Fatalf("live file missing after failed delete (half-deleted state): %v", statErr)
	}

	if got, err := am.LoadKey("victim-key"); err != nil || !strings.Contains(got, "content that must survive") {
		t.Fatalf("LoadKey after rollback = (%q, %v), want the original content", got, err)
	}
}

func TestIssue4657RetryAfterFaultCompletesFullDelete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-based fault injection does not fail for root")
	}
	am := NewAutoMemory()
	am.dir = t.TempDir()
	mustSaveMemory(t, am, "retry-key", "first")

	issue4657MakeHdirUnwritable(t, am)
	if err := am.DeleteMemory("retry-key"); err == nil {
		t.Fatal("expected fault on first delete")
	}

	if err := os.Chmod(filepath.Join(am.dir, historyDirName), 0o755); err != nil {
		t.Fatalf("clear fault: %v", err)
	}
	if err := am.DeleteMemory("retry-key"); err != nil {
		t.Fatalf("retry after fault clearance failed: %v", err)
	}
	if _, statErr := os.Stat(issue4657LivePath(am, "retry-key")); !os.IsNotExist(statErr) {
		t.Fatalf("live file still present after successful retry: %v", statErr)
	}
	if got, err := am.LoadKey("retry-key"); err != nil || got != "" {
		t.Fatalf("LoadKey after completed delete = (%q, %v), want empty", got, err)
	}
}
