// record regression pins, consolidated from the per-issue test files named in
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

// ---- from zz_issue3120_test.go ----

func newSidecarTestMemory(t *testing.T, dir string) *AutoMemory {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &AutoMemory{dir: dir}
}

func TestIssue3120_RecordUseCrossInstanceNoLoss(t *testing.T) {
	dir := t.TempDir()
	a := newSidecarTestMemory(t, dir)
	b := newSidecarTestMemory(t, dir)

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				a.RecordUse([]string{"alpha"}, "index")
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				b.RecordUse([]string{"beta"}, "inline")
			}
		}()
	}
	wg.Wait()

	idx := a.loadUsage()
	if idx.Entries["alpha"] == nil {
		t.Fatal("alpha entry lost to cross-instance last-write-wins (#3120 bug)")
	}
	if idx.Entries["beta"] == nil {
		t.Fatal("beta entry lost to cross-instance last-write-wins (#3120 bug)")
	}
}

func TestIssue3120_RecordUseVsProvenanceNoLoss(t *testing.T) {
	dir := t.TempDir()
	main := newSidecarTestMemory(t, dir)
	sub := newSidecarTestMemory(t, dir)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			main.RecordUse([]string{"shared-key"}, "index")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {

			if err := sub.SaveMemoryWithSource("note-"+string(rune('a'+i)), "body", "test"); err != nil {
				t.Errorf("save: %v", err)
			}
		}
	}()
	wg.Wait()

	idx := main.loadUsage()
	if idx.Entries["shared-key"] == nil {
		t.Fatal("shared-key use entry lost to provenance writes (#3120 bug)")
	}
	for i := 0; i < 20; i++ {
		k := "note-" + string(rune('a'+i))
		rec, ok := idx.Entries[k]
		if !ok || rec.Source == "" {
			t.Fatalf("provenance entry %q lost or sourceless: %+v", k, rec)
		}
	}
}

func TestIssue3120_SidecarIsAtomicJSON(t *testing.T) {
	dir := t.TempDir()
	a := newSidecarTestMemory(t, dir)
	b := newSidecarTestMemory(t, dir)

	var wg sync.WaitGroup
	for w := 0; w < 2; w++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				a.RecordUse([]string{"k1"}, "index")
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				b.RecordUse([]string{"k2"}, "inline")
			}
		}()
	}
	wg.Wait()

	data, err := os.ReadFile(filepath.Join(dir, ".usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("sidecar torn (not valid JSON): %v", err)
	}
}

// ---- from zz_issue3882_test.go ----

func TestIssue3882_RecordOutcomeHoldsCrossProcessLock(t *testing.T) {
	dir := t.TempDir()
	a := NewProjectAutoMemory(dir)
	b := NewProjectAutoMemory(dir)
	if a == nil || b == nil {
		t.Fatal("auto memory nil")
	}

	for i := 0; i < 20; i++ {
		a.RecordOutcome("concurrent-key", "success")
		b.RecordUse([]string{"other-key"}, "test")
	}

	idx := a.loadUsage()
	if idx.Entries["concurrent-key"] == nil {
		t.Fatal("outcome entry lost")
	}
	if idx.Entries["other-key"] == nil {
		t.Fatal("concurrent RecordUse entry lost to last-writer-wins (lock missing)")
	}
}

func TestIssue3882_LockOrderSourceContract(t *testing.T) {
	raw, err := os.ReadFile("usage.go")
	if err != nil {
		t.Fatal(err)
	}
	fnStart := strings.Index(string(raw), "func (am *AutoMemory) RecordOutcome")
	if fnStart < 0 {
		t.Fatal("RecordOutcome not found")
	}
	fn := string(raw)[fnStart:]
	lockAt := strings.Index(fn, "util.FileLock(am.dir")
	muAt := strings.Index(fn, "am.mu.Lock()")
	if lockAt < 0 || muAt < 0 || lockAt > muAt {
		t.Fatal("RecordOutcome must acquire util.FileLock before am.mu (lock outer, mutex inner)")
	}
}

// ---- from zz_issue_sa146_test.go ----

func TestSA146_LoadForPromptPersistsHighConfidenceLoss(t *testing.T) {
	dir := t.TempDir()
	am := &AutoMemory{dir: dir}
	writeMem(t, dir, "build-old-impl", "build command: go build ./...")
	writeMem(t, dir, "build-new-impl", "build command: go build -tags goolm ./...")

	oldPath := filepath.Join(dir, "build-old-impl.md")
	past := time.Now().Add(-400 * 24 * time.Hour)
	if err := os.Chtimes(oldPath, past, past); err != nil {
		t.Fatal(err)
	}

	if _, _, err := am.LoadForPrompt(); err != nil {
		t.Fatal(err)
	}
	loser, ok := am.UsageOf("build-old-impl")
	if !ok || loser.Conflicts != 1 {
		t.Fatalf("loser must carry exactly 1 persisted conflict, got ok=%v %+v", ok, loser)
	}
	winner, ok := am.UsageOf("build-new-impl")
	if !ok || winner.Conflicts != 0 {
		t.Fatalf("winner must stay clean, got ok=%v %+v", ok, winner)
	}
}

func TestSA146_ThinMarginLossNotPersisted(t *testing.T) {
	dir := t.TempDir()
	am := &AutoMemory{dir: dir}
	writeMem(t, dir, "cfg-a-impl", "build command: go build ./...")
	writeMem(t, dir, "cfg-b-impl", "build command: go build -tags goolm ./...")

	if _, _, err := am.LoadForPrompt(); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"cfg-a-impl", "cfg-b-impl"} {
		if info, ok := am.UsageOf(k); ok && info.Conflicts != 0 {
			t.Fatalf("%s must not persist a thin-margin loss: %+v", k, info)
		}
	}
}

func TestSA146_RecordConflictLossDebounceAndReload(t *testing.T) {
	am := newTestAutoMemory(t)
	am.RecordConflictLoss([]string{"k1"})
	am.RecordConflictLoss([]string{"k1"})
	info, _ := am.UsageOf("k1")
	if info.Conflicts != 1 {
		t.Fatalf("debounced count = %d, want 1", info.Conflicts)
	}

	am.useOnce.Store("loss:k1", time.Now().Add(-usageDebounce-time.Minute))
	am.RecordConflictLoss([]string{"k1"})
	info, _ = am.UsageOf("k1")
	if info.Conflicts != 2 {
		t.Fatalf("post-window count = %d, want 2", info.Conflicts)
	}

	am2 := &AutoMemory{dir: am.dir}
	reloaded, ok := am2.UsageOf("k1")
	if !ok || reloaded.Conflicts != 2 {
		t.Fatalf("sidecar reload = ok:%v %+v, want 2 conflicts", ok, reloaded)
	}
}

func TestSA146_TrustPenaltyMonotonicCapped(t *testing.T) {
	now := time.Now()
	mk := func(c int) MemoryMeta {
		return MemoryMeta{Category: CategoryPersistent, CreatedAt: now, Conflicts: c}
	}
	s0 := memoryTrustScore(mk(0), now)
	s1 := memoryTrustScore(mk(1), now)
	s3 := memoryTrustScore(mk(3), now)
	s5 := memoryTrustScore(mk(5), now)
	if !(s1 < s0) {
		t.Fatalf("1 conflict must lower trust: %v -> %v", s0, s1)
	}
	if !(s3 < s1) {
		t.Fatalf("3 conflicts must lower trust below 1: %v -> %v", s1, s3)
	}
	if s5 != s3 {
		t.Fatalf("penalty must cap at %d losses: %v vs %v", trustConflictPenaltyCap, s3, s5)
	}
}

func TestSA146_HighConflictEvictedBeforeNeverUsed(t *testing.T) {
	now := time.Now()
	active := []MemoryMeta{
		{Key: "never-used", Category: CategoryDefault, CreatedAt: now.Add(-2 * 24 * time.Hour)},
		{Key: "loser", Category: CategoryDefault, CreatedAt: now.Add(-3 * 24 * time.Hour), Uses: 4, Conflicts: 2},
		{Key: "used-clean", Category: CategoryDefault, CreatedAt: now.Add(-4 * 24 * time.Hour), Uses: 9},
	}
	kept, evicted := capByCountSplit(active, 2)
	if len(evicted) != 1 || evicted[0].Key != "loser" {
		t.Fatalf("high-conflict loser must be evicted first, evicted=%+v", evicted)
	}
	if len(kept) != 2 {
		t.Fatalf("kept = %d, want 2", len(kept))
	}
}
