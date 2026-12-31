// key regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memory

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from zz_forget_test.go ----

func TestForgetKey_GhostKeyErrors(t *testing.T) {
	am := newTestMemory(t)
	if err := am.ForgetKey("no-such-key"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want not-found error, got %v", err)
	}
}

func TestForgetKey_RemovesFromPromptInjection(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemoryWithSource("build-process", "use make verify-ci", "test"); err != nil {
		t.Fatal(err)
	}
	if err := am.SaveMemoryWithSource("other-note", "keep me", "test"); err != nil {
		t.Fatal(err)
	}
	if err := am.ForgetKey("build-process"); err != nil {
		t.Fatalf("ForgetKey: %v", err)
	}
	inline, index, err := am.LoadForPrompt()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range inline {
		if e.Key == "build-process" {
			t.Fatalf("forgotten key still injected inline: %+v", e)
		}
	}
	for _, k := range index {
		if k == "other-note" || strings.HasPrefix(k, "other-note") {

		}
		if strings.HasPrefix(k, "build-process") {
			t.Fatalf("forgotten key still in index list: %q", k)
		}
	}
}

func TestForgetKey_Idempotent(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemoryWithSource("k1", "v", "test"); err != nil {
		t.Fatal(err)
	}
	if err := am.ForgetKey("k1"); err != nil {
		t.Fatal(err)
	}
	if err := am.ForgetKey("k1"); err != nil {
		t.Fatalf("second ForgetKey must be idempotent, got %v", err)
	}
}

func TestRestoreKey_RevivesInjection(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemoryWithSource("revive-me", "content", "test"); err != nil {
		t.Fatal(err)
	}
	if err := am.ForgetKey("revive-me"); err != nil {
		t.Fatal(err)
	}
	if err := am.RestoreKey("revive-me"); err != nil {
		t.Fatalf("RestoreKey: %v", err)
	}
	inline, index, err := am.LoadForPrompt()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range inline {
		if e.Key == "revive-me" {
			found = true
		}
	}
	for _, k := range index {
		if strings.HasPrefix(k, "revive-me") {
			found = true
		}
	}
	if !found {
		t.Fatal("restored key not visible again (neither inline nor index)")
	}
}

func TestRestoreKey_NotForgottenErrors(t *testing.T) {
	am := newTestMemory(t)
	if err := am.RestoreKey("never-forgotten"); err == nil || !strings.Contains(err.Error(), "not forgotten") {
		t.Fatalf("want not-forgotten error, got %v", err)
	}
}

func TestListForgotten_OldestFirst(t *testing.T) {
	am := newTestMemory(t)
	for _, k := range []string{"b-key", "a-key"} {
		if err := am.SaveMemoryWithSource(k, "v", "test"); err != nil {
			t.Fatal(err)
		}
	}

	if err := am.ForgetKey("a-key"); err != nil {
		t.Fatal(err)
	}
	if err := am.ForgetKey("b-key"); err != nil {
		t.Fatal(err)
	}
	got := am.ListForgotten()
	if len(got) != 2 || !strings.HasPrefix(got[0], "a-key") || !strings.HasPrefix(got[1], "b-key") {
		t.Fatalf("want [a-key, b-key] oldest-first, got %v", got)
	}
}

func TestGarbageCollect_DigestsForgotten(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemoryWithSource("doomed", "v", "test"); err != nil {
		t.Fatal(err)
	}
	if err := am.SaveMemoryWithSource("keeper", "v", "test"); err != nil {
		t.Fatal(err)
	}
	if err := am.ForgetKey("doomed"); err != nil {
		t.Fatal(err)
	}
	stats := am.GarbageCollect()
	if stats.ForgottenRemoved != 1 {
		t.Fatalf("want 1 forgotten removed, got %+v", stats)
	}
	if _, err := os.Stat(filepath.Join(am.dir, "doomed.md")); !os.IsNotExist(err) {
		t.Fatal("forgotten file still on disk after GC")
	}
	if _, err := os.Stat(filepath.Join(am.dir, "keeper.md")); err != nil {
		t.Fatalf("keeper must survive GC: %v", err)
	}

	if err := am.RestoreKey("doomed"); err == nil {
		t.Fatal("RestoreKey after GC digestion must error (nothing to restore)")
	}
}

// ---- from zz_issue3826_test.go ----

func TestIssue3826_FixInfixDoesNotHijackPersistentPrefix(t *testing.T) {
	for _, key := range []string{"release-fix-runbook", "build-fix-guide"} {
		if got := classifyMemory(key); got != CategoryPersistent {
			t.Fatalf("%s classified %v, want persistent (strong ^prefix beats -fix- infix)", key, got)
		}
	}
}

func TestIssue3826_TransientShapesStillTransient(t *testing.T) {

	for _, key := range []string{"impl-task-auth", "session-fix", "session-fix-bug"} {
		if got := classifyMemory(key); got != CategoryTransient {
			t.Fatalf("%s classified %v, want transient", key, got)
		}
	}
	if got := classifyMemory("competitor-analysis"); got != CategoryEvolving {
		t.Fatalf("evolving prefix lost: %v", got)
	}
}

func TestIssue3826_PersistentRunbookNotExpired(t *testing.T) {

	meta := MemoryMeta{Category: classifyMemory("release-fix-runbook")}
	if shouldExpire(meta, time.Now().AddDate(0, 0, 40)) {
		t.Fatal("persistent release-fix-runbook must never expire")
	}
}

func TestIssue3826_SummaryNotStrippedFromDedupKey(t *testing.T) {

	if got, want := dedupKeyFor("research-summary-methods"), "research-summary-methods"; got != want {
		t.Fatalf("dedupKeyFor = %q, want %q (summary must survive)", got, want)
	}
	if got, want := dedupKeyFor("competitor-analysis-2026-07-13-r3"), "competitor-analysis"; got != want {
		t.Fatalf("true version segments still stripped: got %q, want %q", got, want)
	}
}

// ---- from zz_issue3827_test.go ----

func TestIssue3827_OrderSwappedKeysNotDuplicate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cmd-build.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	am := &AutoMemory{dir: dir}
	dup := am.CheckDuplicate("build-cmd", "value")
	if dup.IsDuplicate() {
		t.Fatalf("order-swapped key must not be judged duplicate: %+v (old set-Jaccard scored 1.0)", dup)
	}
}

func TestIssue3827_SubsetPrefixKeyNotDuplicate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "http-timeout-detection.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	am := &AutoMemory{dir: dir}
	dup := am.CheckDuplicate("timeout-detection", "value")

	if dup.IsDuplicate() {
		t.Fatalf("subset key must not be judged duplicate: %+v", dup)
	}
}

func TestIssue3827_GenuinelySimilarOrderedKeysStillFlagged(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build-process.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	am := &AutoMemory{dir: dir}
	// #5121: exact-key detection at 1.0 applies to the no-op rewrite face
	// (identical content); changed-content refresh is the update path.
	dup := am.CheckDuplicate("build-process", "old")
	if !dup.IsDuplicate() || dup.Similarity < 1.0 {
		t.Fatalf("exact key must still be detected at 1.0: %+v", dup)
	}
}

func TestIssue3827_ConsumptionWordBoundary(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "release-process.md"), []byte("body"), 0o644); err != nil {
		t.Fatal(err)
	}
	am := &AutoMemory{dir: dir}
	writeMem(t, dir, "release-process", "body")
	forceUses(t, am, "release-process", 2)

	if got := am.ScanConsumption("see memory release-process-impl for details"); got != 0 {
		t.Fatalf("sibling-key citation must not count: matched=%d", got)
	}

	if got := am.ScanConsumption("per release-process, run version sync first"); got != 1 {
		t.Fatalf("standalone citation must count: matched=%d", got)
	}
}

// ---- from zz_issue4658_test.go ----

func issue4658Setup(t *testing.T) *AutoMemory {
	t.Helper()
	am := NewAutoMemory()
	am.dir = t.TempDir()
	return am
}

func TestIssue4658PruneKeepsMarkForRecreatedFile(t *testing.T) {
	am := issue4658Setup(t)
	mustSaveMemory(t, am, "revive-key", "re-created after digest")

	if err := am.ForgetKey("revive-key"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	am.pruneDigestedForgotten([]string{"revive-key"})

	if _, ok := am.loadForgotten().Entries["revive-key"]; !ok {
		t.Fatal("mark pruned for a live re-created file - entry would revive into prompt injection")
	}

	path := filepath.Join(am.dir, "revive-key.md")
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove live file: %v", err)
	}
	am.pruneDigestedForgotten([]string{"revive-key"})
	if _, ok := am.loadForgotten().Entries["revive-key"]; ok {
		t.Fatal("mark kept for a digested (absent) file - ghost-restore window")
	}
}

func TestIssue4658ForgetKeyNoGhostWhenFileDiesDuringLockWait(t *testing.T) {
	am := issue4658Setup(t)
	mustSaveMemory(t, am, "ghost-key", "doomed")

	unlock := am.lockForgottenWrite()

	path := filepath.Join(am.dir, "ghost-key.md")
	if err := os.Rename(path, filepath.Join(am.dir, "ghost-key.digest.md")); err != nil {
		t.Fatalf("simulate digest rename: %v", err)
	}

	var (
		wg   sync.WaitGroup
		errR error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		errR = am.ForgetKey("ghost-key")
	}()

	time.Sleep(150 * time.Millisecond)
	unlock()
	wg.Wait()

	if errR == nil || !strings.Contains(errR.Error(), "not found") {
		t.Fatalf("ForgetKey err = %v, want \"not found\" (file gone under the lock)", errR)
	}
	if _, ok := am.loadForgotten().Entries["ghost-key"]; ok {
		t.Fatal("ghost mark written for a digested file - permanent ListForgotten/RestoreKey ghost")
	}
}
