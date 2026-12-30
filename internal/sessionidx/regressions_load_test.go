// load regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package sessionidx

import (
	"encoding/gob"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ---- from zz_5156_coldload_test.go ----

// #5149 cold-load pins (user-directed design): the shared index carries
// NOTHING at rest; the first query naming a workspace loads that
// workspace's indexes; a request-free window unloads them again; any
// request resets the window.

func setupWsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	seedIdx(t, dir, "a1", 3)
	seedIdx(t, dir, "a2", 3)
	seedIdx(t, dir, "b1", 3)
	idxJSON := `{"entries":[
		{"id":"a1","workspace":"/w/alpha"},
		{"id":"a2","workspace":"/w/alpha"},
		{"id":"b1","workspace":"/w/beta"}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(idxJSON), 0o600); err != nil {
		t.Fatalf("index.json: %v", err)
	}
	return dir
}

func TestColdLoad_AtRestIsEmpty(t *testing.T) {
	dir := setupWsDir(t)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20) // daemon mode: lazy
	m.scanExternal()

	if got := m.TotalDecodedBytes(); got != 0 {
		t.Fatalf("daemon must start with nothing decoded, got %d bytes", got)
	}
	if ws := m.activeWorkspaces(); len(ws) != 0 {
		t.Fatalf("no workspace may be active at rest: %v", ws)
	}
}

func TestColdLoad_FirstQueryLoadsOnlyThatWorkspace(t *testing.T) {
	dir := setupWsDir(t)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20)
	m.scanExternal()

	got := m.QueryScoped([]string{"token-alpha"}, "", 20, "/w/alpha")
	if len(got) == 0 {
		t.Fatal("expected hits for alpha")
	}
	for _, r := range got {
		if r.SessionID == "b1" {
			t.Fatal("beta index must not be served to an alpha query")
		}
	}
	// Only alpha's two indexes are resident.
	var wantAlpha int64
	for _, id := range []string{"a1", "a2"} {
		st, err := os.Stat(IdxPath(dir, id))
		if err != nil {
			t.Fatalf("stat %s: %v", id, err)
		}
		wantAlpha += st.Size()
	}
	if got := m.TotalDecodedBytes(); got != wantAlpha {
		t.Fatalf("decoded=%d, want exactly alpha's %d", got, wantAlpha)
	}
	ws := m.activeWorkspaces()
	if len(ws) != 1 || ws[0] != "/w/alpha" {
		t.Fatalf("active workspaces = %v, want [/w/alpha]", ws)
	}
}

func TestColdLoad_IdleUnloadFreesWorkspace(t *testing.T) {
	dir := setupWsDir(t)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20)
	m.SetIdleUnload(50 * time.Millisecond)
	m.scanExternal()

	if res := m.QueryScoped([]string{"token-alpha"}, "", 20, "/w/alpha"); len(res) == 0 {
		t.Fatal("alpha query should hit")
	}
	if m.TotalDecodedBytes() == 0 {
		t.Fatal("alpha should be resident right after its query")
	}

	time.Sleep(80 * time.Millisecond) // past the idle window
	m.unloadIdleWorkspaces()

	if got := m.TotalDecodedBytes(); got != 0 {
		t.Fatalf("idle workspace must be unloaded from the heap, still %d bytes", got)
	}
	if ws := m.activeWorkspaces(); len(ws) != 0 {
		t.Fatalf("active set must be empty after unload: %v", ws)
	}
	// And a later query re-activates it transparently.
	if res := m.QueryScoped([]string{"token-alpha"}, "", 20, "/w/alpha"); len(res) == 0 {
		t.Fatal("re-query after unload must still return hits")
	}
}

func TestColdLoad_RequestResetsIdleWindow(t *testing.T) {
	dir := setupWsDir(t)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20)
	m.SetIdleUnload(120 * time.Millisecond)
	m.scanExternal()

	if res := m.QueryScoped([]string{"token-alpha"}, "", 20, "/w/alpha"); len(res) == 0 {
		t.Fatal("first query should hit")
	}
	time.Sleep(70 * time.Millisecond) // inside the window
	if res := m.QueryScoped([]string{"token-alpha"}, "", 20, "/w/alpha"); len(res) == 0 {
		t.Fatal("second query should hit")
	}
	time.Sleep(70 * time.Millisecond) // still inside, counted from the reset
	m.unloadIdleWorkspaces()
	if m.TotalDecodedBytes() == 0 {
		t.Fatal("a request inside the window must reset it - workspace was unloaded too early")
	}

	time.Sleep(140 * time.Millisecond) // now genuinely idle
	m.unloadIdleWorkspaces()
	if got := m.TotalDecodedBytes(); got != 0 {
		t.Fatalf("after a full idle window the workspace must unload, still %d bytes", got)
	}
}

// ---- from zz_5156_corrupt_test.go ----

// #5156: Load must distinguish a genuinely CORRUPT idx (gob decode fails ->
// the shared daemon degrades that session to a source JSONL scan) from a
// merely STALE one (idxVersion mismatch -> the owning instance rebuilds on
// its next Refresh; readers skip it). Conflating them would turn every
// format upgrade into a machine-wide source-scan storm.

func TestLoadFlagsCorruptIdx(t *testing.T) {
	dir := t.TempDir()
	// A source exists so the path is realistic.
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("seed source: %v", err)
	}
	if err := os.MkdirAll(IdxDir(dir), 0o700); err != nil {
		t.Fatalf("mkdir idx: %v", err)
	}
	// Garbage bytes that gob cannot decode.
	if err := os.WriteFile(IdxPath(dir, "s1"), []byte("not-a-gob-stream"), 0o600); err != nil {
		t.Fatalf("write corrupt idx: %v", err)
	}

	ix, err := Load(dir, "s1")
	if err != nil {
		t.Fatalf("Load must not fail on a corrupt idx: %v", err)
	}
	if !ix.corrupt {
		t.Fatal("corrupt idx must set ix.corrupt (daemon degrades to source scan)")
	}
	if ix.stale {
		t.Fatal("corrupt idx must not be reported as merely stale")
	}
}

func TestLoadFlagsStaleIdxOnVersionMismatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "s2.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("seed source: %v", err)
	}
	if err := os.MkdirAll(IdxDir(dir), 0o700); err != nil {
		t.Fatalf("mkdir idx: %v", err)
	}
	// A well-formed gob stream carrying a future idxVersion.
	f, err := os.Create(IdxPath(dir, "s2"))
	if err != nil {
		t.Fatalf("create idx: %v", err)
	}
	d := indexFile{Version: idxVersion + 1, Trigrams: map[string][]Posting{"abc": {{Offset: 0, Length: 2}}}}
	if err := gob.NewEncoder(f).Encode(&d); err != nil {
		f.Close()
		t.Fatalf("encode: %v", err)
	}
	f.Close()

	ix, err := Load(dir, "s2")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if ix.corrupt {
		t.Fatal("version mismatch must NOT be flagged corrupt (would trigger source-scan storm)")
	}
	if !ix.stale {
		t.Fatal("version mismatch must set ix.stale")
	}
	if isCorruptIdx(ix, 100) {
		t.Fatal("isCorruptIdx must be false for a stale (not corrupt) index")
	}
}

// ---- from zz_5164_idvalidate_test.go ----

// #5164 CodeQL pins: session ids arrive from tool arguments and are joined
// into filesystem paths; a traversal id must never escape the sessions dir,
// and a caller-supplied limit must never drive an unbounded allocation.

func TestValidSessionID(t *testing.T) {
	good := []string{"20260716-180903-c595", "abc_DEF.123", "x"}
	for _, id := range good {
		if !ValidSessionID(id) {
			t.Errorf("ValidSessionID(%q) = false, want true", id)
		}
	}
	bad := []string{"", "..", "../../etc/passwd", "a/b", `a\b`, "a\x00b", "with space", "semi;colon"}
	for _, id := range bad {
		if ValidSessionID(id) {
			t.Errorf("ValidSessionID(%q) = true, want false", id)
		}
	}
	// Bounded length.
	long := make([]byte, maxSessionIDLen+1)
	for i := range long {
		long[i] = 'a'
	}
	if ValidSessionID(string(long)) {
		t.Error("oversized id must be rejected")
	}
}

func TestLoadRejectsTraversalID(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir, "../../etc/passwd"); err == nil {
		t.Fatal("Load must reject a traversal session id")
	}
	if ix, err := Load(dir, "safe-id"); err != nil || ix == nil {
		t.Fatalf("Load must accept a valid id: ix=%v err=%v", ix, err)
	}
}

func TestScanSourceRejectsTraversalID(t *testing.T) {
	dir := t.TempDir()
	// A file OUTSIDE the sessions dir that must never be readable.
	outside := filepath.Join(filepath.Dir(dir), "outside-secret.jsonl")
	body := `{"type":"message","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":"token-secret"}]}}` + "\n"
	if err := os.WriteFile(outside, []byte(body), 0o600); err != nil {
		t.Fatalf("seed outside file: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })

	if res := scanSourceForTerms(dir, "../outside-secret", []string{"token-secret"}, 5); len(res) != 0 {
		t.Fatal("degraded scan must refuse a traversal id")
	}
}

func TestClampLimit(t *testing.T) {
	cases := map[int]int{-5: 20, 0: 20, 1: 1, 20: 20, maxQueryLimit: maxQueryLimit, maxQueryLimit + 1: maxQueryLimit}
	for in, want := range cases {
		if got := clampLimit(in); got != want {
			t.Errorf("clampLimit(%d) = %d, want %d", in, got, want)
		}
	}
}

// ---- from zz_idx123_test.go ----

// ---------- ③ dead-idx cleanup ----------

// A persisted idx past the skip threshold is permanently useless (every
// loader caps; capped Refresh is a no-op): Load flags it capped, and the
// manager's directory-enumeration side deletes it on scan (CodeQL-clean:
// the removal path comes from os.ReadDir, not caller input).
func TestDeadIdx_DeletedOnLoad(t *testing.T) {
	dir := t.TempDir()
	const id = "deadidx"
	seedSelfCapSession(t, dir, id, 10)

	old := idxSkipDecodeBytes
	idxSkipDecodeBytes = 1024
	defer func() { idxSkipDecodeBytes = old }()

	if err := os.MkdirAll(IdxDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 4096)
	if err := os.WriteFile(IdxPath(dir, id), big, 0o600); err != nil {
		t.Fatal(err)
	}

	ix, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if !ix.Capped() {
		t.Fatal("oversized idx must load capped")
	}
	if _, err := os.Stat(IdxPath(dir, id)); err != nil {
		t.Fatal("Load itself must NOT remove (taint-clean); manager scan does")
	}

	// Manager scan (enumerated side) removes the dead file.
	m := NewManager(dir, "")
	m.scanExternal()
	if _, err := os.Stat(IdxPath(dir, id)); !os.IsNotExist(err) {
		t.Fatalf("dead idx must be deleted by manager scan, stat err=%v", err)
	}

	// Second load: file gone -> behaves like a fresh index.
	ix2, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if ix2.Capped() {
		t.Fatal("missing file must load as fresh (uncapped) index")
	}
}

// ---------- ② grouped v2 format ----------

// Round-trip: Refresh persists v2 (dict+lines); reload rebuilds the same
// in-memory map; queries still hit; the on-disk size beats the v1 constant
// (~23B/posting) by a wide margin.
func TestGroupedV2_RoundTripAndShrink(t *testing.T) {
	dir := t.TempDir()
	const id = "v2a"
	seedSelfCapSession(t, dir, id, 40)

	ix, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	sizeMem := ix.Size()
	if sizeMem <= 0 {
		t.Fatal("seed must produce postings")
	}

	// Reload from the persisted v2 file.
	ix2, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if ix2.stale {
		t.Fatal("v2 file must not be stale")
	}
	if got := ix2.Size(); got != sizeMem {
		t.Fatalf("round-trip size mismatch: %d vs %d", got, sizeMem)
	}
	if len(ix2.Query([]string{"unicorns"}, 10)) == 0 {
		t.Fatal("query must hit after v2 round-trip")
	}

	// Shrink pin: file bytes must beat v1's measured ~23B/posting with
	// room to spare (grouped: ~2-6B/posting).
	fi, err := os.Stat(IdxPath(dir, id))
	if err != nil {
		t.Fatal(err)
	}
	postings := sizeMem / 40
	if fi.Size() >= int64(postings)*15 {
		t.Fatalf("v2 file %dB >= 15B/posting x %d - grouped encoding not effective", fi.Size(), postings)
	}
}

// Legacy v1 (or any foreign version) loads stale and the owner-style
// Refresh rebuilds it in v2 (user order: no migration, direct rebuild).
func TestStaleForeignVersionRebuildsV2(t *testing.T) {
	dir := t.TempDir()
	const id = "v1x"
	seedSelfCapSession(t, dir, id, 20)

	if err := os.MkdirAll(IdxDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(IdxPath(dir, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := gob.NewEncoder(f).Encode(&indexFile{Version: 99, IndexedTo: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	f.Close()

	ix, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if !ix.stale {
		t.Fatal("foreign version must load stale")
	}
	// Refresh rebuilds from offset 0 (stale loads carry fresh empty data).
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	if ix.Size() <= 0 {
		t.Fatal("rebuild must produce postings")
	}
	ix2, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if ix2.stale {
		t.Fatal("rebuilt file must load clean")
	}
}

// ---------- ① pure client + host tail ----------

func TestPureClientProbeSkipsSelfBuild(t *testing.T) {
	dir := t.TempDir()
	seedSelfCapSession(t, dir, "live1", 10)

	m1 := NewManager(dir, "live1")
	m1.SetSelfProbe(func() bool { return true })
	m1.Start()
	if m1.Self() != nil {
		t.Fatal("probe alive: self index must be skipped (pure client)")
	}
	m1.Stop()

	m2 := NewManager(dir, "live1")
	m2.SetSelfProbe(func() bool { return false })
	m2.Start()
	if m2.Self() == nil {
		t.Fatal("probe dead: legacy local self build expected")
	}
	m2.Stop()
}

func TestTailMissingSources(t *testing.T) {
	dir := t.TempDir()
	// a) session with an existing idx: untouched by the tail.
	seedSelfCapSession(t, dir, "tail_old", 20)
	ix, err := Load(dir, "tail_old")
	if err != nil {
		t.Fatal(err)
	}
	if err := ix.Refresh(); err != nil {
		t.Fatal(err)
	}
	fi0, err := os.Stat(IdxPath(dir, "tail_old"))
	if err != nil {
		t.Fatal(err)
	}
	// b) jsonl-only session: the tail builds it.
	seedSelfCapSession(t, dir, "tail_new", 20)
	// c) oversized source: skipped (admission bound).
	seedSelfCapSession(t, dir, "tail_big", 5)
	big := make([]byte, 64<<10)
	if err := os.WriteFile(filepath.Join(dir, "tail_big.jsonl"), big, 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewManager(dir, "")
	built := m.TailMissingSources(32 << 10) // 32KB bound: skips tail_big
	if built != 1 {
		t.Fatalf("expected exactly 1 build, got %d", built)
	}
	if _, err := os.Stat(IdxPath(dir, "tail_new")); err != nil {
		t.Fatalf("tail must build the missing idx: %v", err)
	}
	fi1, err := os.Stat(IdxPath(dir, "tail_old"))
	if err != nil {
		t.Fatal(err)
	}
	if !fi1.ModTime().Equal(fi0.ModTime()) {
		t.Fatal("existing idx must stay writer-owned (mtime untouched)")
	}
	if _, err := os.Stat(IdxPath(dir, "tail_big")); !os.IsNotExist(err) {
		t.Fatal("oversized source must be skipped by the tail")
	}
}
