// save regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from zz_issue3818_test.go ----

func TestIssue3818_ArchiveVersionReturnsDestination(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemory("build-process", "v1"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(am.dir, "build-process.md")
	dst, err := am.archiveVersion("build-process", path)
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	if dst == "" || !strings.Contains(filepath.ToSlash(dst), historyDirName+"/") {
		t.Fatalf("archive must return the .history destination, got %q", dst)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("live file must be moved away, stat err=%v", err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("archived copy missing: %v", err)
	}
}

func TestIssue3818_RollbackPrimitiveRestoresLive(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemory("api-gotcha", "old"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(am.dir, "api-gotcha.md")
	dst, err := am.archiveVersion("api-gotcha", path)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(dst, path); err != nil {
		t.Fatalf("rollback rename: %v", err)
	}
	cur, err := am.LoadKey("api-gotcha")
	if err != nil || cur != "old" {
		t.Fatalf("rollback must restore live content, got %q err=%v", cur, err)
	}
}

func TestIssue3818_SaveStillArchives(t *testing.T) {
	am := newTestMemory(t)
	if err := am.SaveMemory("build-process", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := am.SaveMemory("build-process", "v2"); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(am.dir, historyDirName, "build-process.*.md"))
	if len(matches) < 1 {
		t.Fatalf("superseding save must archive the outgoing version, got %v", matches)
	}
	cur, err := am.LoadKey("build-process")
	if err != nil || cur != "v2" {
		t.Fatalf("live version must be v2 after save, got %q err=%v", cur, err)
	}
}

// ---- from zz_issue4413_4416_test.go ----

func TestIssue4413ConcurrentForgetsAllPersisted(t *testing.T) {
	am := newTestAutoMemory(t)
	const n = 12
	for i := 0; i < n; i++ {
		if err := am.SaveMemory("issue4413-concurrent", "payload "+time.Now().Format(time.RFC3339Nano)); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = am.ForgetKey("issue4413-concurrent")
		}(i)
	}
	wg.Wait()

	f := am.loadForgotten()
	safe := disambiguateKey("issue4413-concurrent", sanitizeKey("issue4413-concurrent"))
	if _, ok := f.Entries[safe]; !ok {
		t.Fatalf("forget mark lost under concurrency: sidecar has %d entries, want mark for %s", len(f.Entries), safe)
	}
}

func TestIssue4413ForgetRestoreConcurrentConsistency(t *testing.T) {
	am := newTestAutoMemory(t)
	if err := am.SaveMemory("issue4413-fr", "payload"); err != nil {
		t.Fatalf("save: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				_ = am.ForgetKey("issue4413-fr")
			} else {
				_ = am.RestoreKey("issue4413-fr")
			}
		}(i)
	}
	wg.Wait()

	raw, err := os.ReadFile(filepath.Join(am.dir, forgottenFileName))
	if err != nil {
		t.Fatalf("sidecar missing after hammer: %v", err)
	}
	if !jsonValid(raw) {
		t.Fatalf("sidecar corrupt after concurrent forget/restore hammer: %q", raw)
	}
	_ = am.loadForgotten()
}

func jsonValid(b []byte) bool {
	var v any
	return json.Unmarshal(b, &v) == nil
}

func TestIssue4416ConcurrentSaveDuringGCSurvives(t *testing.T) {
	am := newTestAutoMemory(t)

	old := filepath.Join(am.dir, sanitizeKey("issue4416-expired")+".md")
	if err := os.WriteFile(old, []byte("stale"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	const n = 8
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		am.GarbageCollect()
	}()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := am.SaveMemory("issue4416-live", "fresh content "+time.Now().Format(time.RFC3339Nano)); err != nil {
				t.Errorf("concurrent save: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, _, found, err := am.ReadMemoryAsOf("issue4416-live", time.Now()); err != nil || !found {
		t.Fatalf("freshly saved memory lost to concurrent GC (found=%v err=%v)", found, err)
	}
}
