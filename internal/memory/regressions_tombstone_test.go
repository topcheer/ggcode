// tombstone regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue3924_test.go ----

func TestIssue3924_TombstoneInvalidatedOnRecreate(t *testing.T) {
	dir := t.TempDir()
	am := NewProjectAutoMemory(dir)
	if am == nil {
		t.Fatal("auto memory nil")
	}
	if err := am.SaveMemory("phoenix", "v1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := am.DeleteMemory("phoenix"); err != nil {
		t.Fatal(err)
	}
	delAt := time.Now()
	time.Sleep(10 * time.Millisecond)

	if _, _, found, _ := am.ReadMemoryAsOf("phoenix", delAt); found {
		t.Fatal("as_of in the deleted gap must find nothing")
	}

	time.Sleep(10 * time.Millisecond)
	if err := am.SaveMemory("phoenix", "v2-recreated"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	afterRecreate := time.Now()

	content, _, found, err := am.ReadMemoryAsOf("phoenix", afterRecreate)
	if err != nil || !found {
		t.Fatalf("as_of after recreate must resolve the new version: found=%v err=%v", found, err)
	}
	if content != "v2-recreated" {
		t.Fatalf("expected v2-recreated, got %q", content)
	}

	if _, _, found, _ := am.ReadMemoryAsOf("phoenix", delAt); found {
		t.Fatal("the deleted gap must stay empty even after a recreate")
	}
}

// ---- from zz_issue4469_mech_test.go ----

func TestGCForgottenDigestArchivesFinalAndWritesSuffixedTombstone(t *testing.T) {
	dir := t.TempDir()
	am := &AutoMemory{dir: dir}
	key := "build-process"
	am.SaveMemoryWithSourceActor(key, "v1 content", "user", "s")
	time.Sleep(10 * time.Millisecond)
	am.SaveMemoryWithSourceActor(key, "v2 content", "user", "s")
	am.ForgetKey(key)
	am.GarbageCollect()

	hdir := filepath.Join(dir, ".history")
	entries, err := os.ReadDir(hdir)
	if err != nil {
		t.Fatalf("history dir: %v", err)
	}
	var archivedV2, suffixedTomb bool
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, key+".tombstone.") {
			suffixedTomb = true
		}
		if strings.HasSuffix(n, ".md") {
			b, _ := os.ReadFile(filepath.Join(hdir, n))
			if strings.Contains(string(b), "v2 content") {
				archivedV2 = true
			}
		}
	}
	if !archivedV2 {
		t.Error("final live version (v2) was not archived by GC forget-digest - unrecoverable loss path still present")
	}
	if !suffixedTomb {
		t.Error("no timestamp-suffixed tombstone written by GC forget-digest")
	}
}
