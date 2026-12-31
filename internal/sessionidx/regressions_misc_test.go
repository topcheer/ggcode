// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package sessionidx

import (
	"os"
	"path/filepath"
	"testing"
)

// ---- from zz_5149_scanlazy_test.go ----

// #5149 scanlazy pins: plain-instance startup must NOT eagerly decode
// sibling indexes (pprof-verified 276MB live at boot before first user
// interaction); decode happens on first query via decodeInto.
func TestScanExternal_PlainLazy(t *testing.T) {
	dir := t.TempDir()
	const live = "scanlive"
	seedSelfCapSession(t, dir, live, 5)
	seedSelfCapSession(t, dir, "sib1", 5)
	seedSelfCapSession(t, dir, "sib2", 5)
	// Materialize sibling idx files (owner-style refresh).
	for _, id := range []string{"sib1", "sib2"} {
		ix, err := Load(dir, id)
		if err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		if err := ix.Refresh(); err != nil {
			t.Fatalf("refresh %s: %v", id, err)
		}
	}

	m := NewManager(dir, live)
	m.Start()
	defer m.Stop()

	// Startup: entries recorded, NOTHING decoded.
	m.mu.Lock()
	n := len(m.external)
	decoded := 0
	for _, ent := range m.external {
		if ent.decoded {
			decoded++
		}
	}
	m.mu.Unlock()
	if n != 2 {
		t.Fatalf("expected 2 external entries, got %d", n)
	}
	if decoded != 0 {
		t.Fatalf("startup decoded %d siblings - scanlazy violated", decoded)
	}

	// First query across sessions: lazy decode engages, results correct.
	res := m.Query([]string{"unicorns"}, "", 10)
	if len(res) == 0 {
		t.Fatal("lazy query must still find sibling hits")
	}
	m.mu.Lock()
	decoded = 0
	for _, ent := range m.external {
		if ent.decoded {
			decoded++
		}
	}
	m.mu.Unlock()
	if decoded == 0 {
		t.Fatal("query must decode hit siblings lazily")
	}

	// Targeted sibling query also works post-lazy.
	if res := m.Query([]string{"unicorns"}, "sib1", 10); len(res) == 0 {
		t.Fatal("targeted sibling query failed")
	}
}

// ---- from zz_real_probe_test.go ----

// Real-file probe (read-only): proves the skip-decode path fires on the
// actual oversized production idx. Gated by GGCODE_REAL_IDX_PROBE so CI
// never touches the developer's home dir (same contract as #5168).
func TestRealProbe_SkipDecodeOnProductionIdx(t *testing.T) {
	dir := os.Getenv("GGCODE_REAL_IDX_PROBE")
	if dir == "" {
		t.Skip("GGCODE_REAL_IDX_PROBE not set")
	}
	entries, err := os.ReadDir(IdxDir(dir))
	if err != nil {
		t.Fatalf("readdir idx/: %v", err)
	}
	var probed, total, invalid int
	var biggest string
	var biggestSz int64
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.Size() > biggestSz && filepath.Ext(e.Name()) == ".idx" {
			biggestSz = fi.Size()
			biggest = e.Name()
		}
		id := filepath.Base(e.Name())
		if filepath.Ext(id) != ".idx" {
			continue
		}
		id = id[:len(id)-4]
		total++
		if !ValidSessionID(id) {
			invalid++
			continue
		}
		ix, err := Load(dir, id)
		if err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		if fi, _ := os.Stat(IdxPath(dir, id)); fi != nil && fi.Size() > idxSkipDecodeBytes {
			probed++
			if !ix.Capped() {
				t.Errorf("%s (%dMB): expected capped=true (skip-decode)", id, fi.Size()>>20)
			}
			if ix.Size() != 0 {
				t.Errorf("%s: expected zero decoded postings, got %d", id, ix.Size())
			}
		}
	}
	if probed == 0 {
		t.Skipf("no oversized idx files probed: total=%d invalid=%d biggest=%s(%dMB)", total, invalid, biggest, biggestSz>>20)
	}
	t.Logf("probe OK: %d oversized idx files skipped decode", probed)
}
