// self regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package sessionidx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- from zz_5149_selfcap_test.go ----

// #5149 self-cap pins: a live session whose index outgrows the resident
// cap must stop ingesting postings (heap stays bounded), keep advancing
// IndexedTo (no re-decode churn), and degrade recall queries to a bounded
// source scan so results stay CORRECT.

func seedSelfCapSession(t *testing.T, dir, id string, lines int) string {
	t.Helper()
	src := filepath.Join(dir, id+".jsonl")
	var b strings.Builder
	for i := 0; i < lines; i++ {
		b.WriteString(`{"type":"message","timestamp":"2026-01-01T00:00:` + pad2(i%60) + `Z","message":{"role":"user","content":[{"type":"text","text":"unicorns graze quietly in meadow number ` + itoa(i) + `"}]}}` + "\n")
	}
	if err := os.WriteFile(src, []byte(b.String()), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return src
}

func pad2(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func TestSelfCap_StopsIngestionAndKeepsTailing(t *testing.T) {
	dir := t.TempDir()
	const id = "selfcap1"
	src := seedSelfCapSession(t, dir, id, 40)

	ix, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// 64 bytes admits ~1 posting; 40 distinct lines must trip the cap.
	ix.SetSelfBudget(64)
	if err := ix.Refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !ix.Capped() {
		t.Fatal("expected capped=true after budget exceeded")
	}
	if got := ix.Size(); got > 64+80*40 { // last admitted line may overshoot by one line's worth
		t.Fatalf("Size()=%d, budget blown beyond one-line slack", got)
	}

	// Second Refresh: IndexedTo already at EOF -> no-op; still capped.
	if err := ix.Refresh(); err != nil {
		t.Fatalf("refresh2: %v", err)
	}
	if !ix.Capped() {
		t.Fatal("cap flag must persist")
	}

	// Query on the capped index itself returns nothing (degraded signal).
	if hits := ix.Query([]string{"unicorns"}, 10); len(hits) != 0 {
		t.Fatalf("capped Index.Query must return nil, got %d", len(hits))
	}
	_ = src
}

func TestSelfCap_ManagerQueryDegradesToSourceScan(t *testing.T) {
	dir := t.TempDir()
	const id = "selfcap2"
	seedSelfCapSession(t, dir, id, 40)

	m := NewManager(dir, id)
	m.Start()
	defer m.Stop()

	// Find the self index and cap it hard (simulates a huge transcript).
	self := m.Self()
	if self == nil {
		t.Fatal("self index nil")
	}
	self.SetSelfBudget(64)
	if err := self.Refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !self.Capped() {
		t.Fatal("self must be capped")
	}

	// Recall must still FIND the term - via the bounded source scan.
	res := m.Query([]string{"unicorns"}, "", 10)
	if len(res) == 0 {
		t.Fatal("capped self query must degrade to source scan and still match")
	}
	for _, r := range res {
		if !strings.Contains(r.Line, "unicorns") {
			t.Fatalf("source-scan hit missing term: %q", r.Line[:min(len(r.Line), 80)])
		}
	}
}

func TestSelfCap_UnlimitedDefaultUnaffected(t *testing.T) {
	dir := t.TempDir()
	const id = "selfcap3"
	seedSelfCapSession(t, dir, id, 10)

	ix, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// No SetSelfBudget -> 0 -> uncapped trigram path unchanged.
	if err := ix.Refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if ix.Capped() {
		t.Fatal("uncapped index must not be flagged capped")
	}
	if hits := ix.Query([]string{"unicorns"}, 10); len(hits) == 0 {
		t.Fatal("uncapped query must hit via trigrams")
	}
}

func TestDefaultSelfBudget_EnvOverride(t *testing.T) {
	t.Setenv("GGCODE_SESSIONIDX_SELF_BUDGET", "1048576")
	if got := DefaultSelfBudget(); got != 1<<20 {
		t.Fatalf("env override: got %d", got)
	}
	t.Setenv("GGCODE_SESSIONIDX_SELF_BUDGET", "notanumber")
	if got := DefaultSelfBudget(); got != 256<<20 {
		t.Fatalf("bad env must fall back to default, got %d", got)
	}
}

func TestSelfCap_SkipDecodeForOversizedIdx(t *testing.T) {
	dir := t.TempDir()
	const id = "selfcap4"
	seedSelfCapSession(t, dir, id, 10)

	// Simulate an oversized persisted idx without writing 64MB: shrink the
	// skip threshold, then write a file bigger than it.
	old := idxSkipDecodeBytes
	idxSkipDecodeBytes = 1024
	defer func() { idxSkipDecodeBytes = old }()
	big := make([]byte, 4096)
	if err := os.MkdirAll(IdxDir(dir), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(IdxPath(dir, id), big, 0o600); err != nil {
		t.Fatalf("write idx: %v", err)
	}

	ix, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !ix.Capped() {
		t.Fatal("oversized idx must load capped (decode skipped)")
	}
	if ix.Size() != 0 {
		t.Fatalf("no postings may be decoded, Size=%d", ix.Size())
	}
	// Refresh is a no-op: no ingestion, capped persists.
	if err := ix.Refresh(); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !ix.Capped() {
		t.Fatal("cap must persist across refresh")
	}
}

// ---- from zz_5176_cappedpersist_test.go ----

// Pin for the #5176 follow-up: a capped index must NOT persist its emptied
// postings. Old behavior: Refresh() saved {Trigrams:{}, IndexedTo:EOF}; on
// reload Load() computed approxBytes=Size()~0, SetSelfBudget never re-capped,
// and QueryScoped's source-scan fallback (Capped()-gated) never engaged ->
// all pre-cap content silently unfindable after restart.
func TestSelfCap_CappedIndexIsNotPersisted(t *testing.T) {
	dir := t.TempDir()
	const id = "selfcap2"
	seedSelfCapSession(t, dir, id, 40)

	// Phase 1: uncapped ingest -> persists good postings to disk.
	ix, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := ix.Refresh(); err != nil {
		t.Fatalf("refresh1: %v", err)
	}
	if ix.Capped() {
		t.Fatal("phase 1 must be uncapped (no budget set)")
	}
	if _, err := os.Stat(filepath.Join(IdxDir(dir), id+".idx")); err != nil {
		t.Fatalf("uncapped refresh must persist the idx: %v", err)
	}

	// Phase 2: shrink the budget so the next Refresh trips the cap.
	ix.SetSelfBudget(64) // retroactive drop: already over 64 bytes
	if err := ix.Refresh(); err != nil {
		t.Fatalf("refresh2: %v", err)
	}
	if !ix.Capped() {
		t.Fatal("expected capped=true after budget shrink")
	}

	// Reload cycle: last-good idx must survive on disk (not the emptied one),
	// and SetSelfBudget must re-cap it so the degraded scan re-engages.
	ix2, err := Load(dir, id)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if ix2.Size() == 0 {
		t.Fatal("disk idx was overwritten with empty postings - capped Refresh must not persist")
	}
	ix2.SetSelfBudget(64)
	if !ix2.Capped() {
		t.Fatal("reload of an over-budget idx must re-cap via the retroactive drop")
	}
}

// ---- from zz_issue5184_test.go ----

// #5184: scanExternal full rebuild discarded decoded entries without
// releasing their totalDecoded slots (and left them in evictionOrder), so
// ghost occupancy double-counted on re-decode and eventually rejected all
// admissions until daemon restart.

// TestIssue5184_RebuildCarriesUnchangedDecodedEntry pins the carry path:
// a new sibling idx triggers a rebuild; the already-decoded session with an
// unchanged file (id+mtime+size) must keep its decoded copy - totalDecoded
// stays stable after a second query instead of doubling.
func TestIssue5184_RebuildCarriesUnchangedDecodedEntry(t *testing.T) {
	dir := t.TempDir()
	seedIdx(t, dir, "sessA", 40)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20)
	m.scanExternal()
	_ = m.Query([]string{"token-alpha"}, "sessA", 2)
	afterFirst := m.TotalDecodedBytes()
	if afterFirst == 0 {
		t.Fatal("sessA must be decoded after first query")
	}

	// New sibling session appears -> refreshExternal sees count mismatch and
	// runs scanExternal (full rebuild).
	seedIdx(t, dir, "sibling", 40)
	m.refreshExternal()

	// The unchanged decoded file must survive the rebuild: either carried
	// (decoded stays true, slot intact) or released - never ghosted.
	afterRebuild := m.TotalDecodedBytes()
	if afterRebuild != afterFirst {
		t.Fatalf("rebuild must carry or release decoded slots: got %d, want %d", afterRebuild, afterFirst)
	}
	_ = m.Query([]string{"token-alpha"}, "sessA", 2)
	afterSecond := m.TotalDecodedBytes()
	if afterSecond != afterFirst {
		t.Fatalf("ghost double-count: after second query totalDecoded=%d, first=%d (issue repro was 2x)", afterSecond, afterFirst)
	}
}

// TestIssue5184_RebuildReleasesDroppedDecodedEntry pins the release path:
// when the rebuild drops a decoded entry (idx file removed), its budget
// slot must be released so future decodes are not blocked by ghosts.
func TestIssue5184_RebuildReleasesDroppedDecodedEntry(t *testing.T) {
	dir := t.TempDir()
	seedIdx(t, dir, "gone", 40)
	seedIdx(t, dir, "stay", 40)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20)
	m.scanExternal()
	_ = m.Query([]string{"token-alpha"}, "gone", 2)
	if m.TotalDecodedBytes() == 0 {
		t.Fatal("gone must be decoded after first query")
	}

	// Remove the decoded sibling's idx; a later scan (refreshExternal
	// triggers it whenever the table count drifts - here we call
	// scanExternal directly to pin the rebuild path itself) drops the
	// entry, and the drop must release its slot.
	_ = os.Remove(filepath.Join(IdxDir(dir), "gone.idx"))
	seedIdx(t, dir, "fresh", 40)
	m.scanExternal()

	if got := m.TotalDecodedBytes(); got != 0 {
		t.Fatalf("dropped decoded entry must release its slot: totalDecoded=%d", got)
	}
	// Budget must still admit fresh decodes (no ghost blockage).
	_ = m.Query([]string{"token-alpha"}, "stay", 2)
	if m.TotalDecodedBytes() == 0 {
		t.Fatal("new decode must be admissible after ghost release")
	}
}

// TestIssue5184_SelfOverLimitReleasesSlots pins the early-return path:
// when the self idx exceeds the limit and the whole external table is
// dropped, decoded slots must be released (previously: silent ghosts).
func TestIssue5184_SelfOverLimitReleasesSlots(t *testing.T) {
	dir := t.TempDir()
	seedIdx(t, dir, "ext1", 40)
	m := NewManager(dir, "")
	m.SetTotalBudget(1 << 20)
	m.scanExternal()
	_ = m.Query([]string{"token-alpha"}, "ext1", 2)
	if m.TotalDecodedBytes() == 0 {
		t.Fatal("ext1 must be decoded after first query")
	}

	// Same-package test: register a self index and shrink the self limit so
	// scanExternal takes the drop-everything early return.
	selfIx, err := Load(dir, "ext1")
	if err != nil {
		t.Fatalf("load self: %v", err)
	}
	m.mu.Lock()
	m.self = selfIx
	m.selfLimitBytes = 1
	m.mu.Unlock()

	m.scanExternal()
	if got := m.TotalDecodedBytes(); got != 0 {
		t.Fatalf("dropping the external table must release decoded slots: totalDecoded=%d", got)
	}
	if len(m.evictionOrder) != 0 {
		t.Fatalf("evictionOrder must be cleared with the table, got %d entries", len(m.evictionOrder))
	}
}

// TestIssue5184_OverLimitRefreshReleasesDecodedSlot pins the QA-flagged
// residual in the same ghost class: refreshExternal's over-limit branch
// deleted a decoded entry from m.external without decrementing
// totalDecoded. Neither the rebuild carry loop nor the LRU eviction loop
// can release a slot whose id is gone from the map, so the ghost survived
// until daemon restart - the exact failure mode this issue describes.
func TestIssue5184_OverLimitRefreshReleasesDecodedSlot(t *testing.T) {
	dir := t.TempDir()
	seedIdx(t, dir, "grow", 40)
	m := NewManager(dir, "")
	// externalLimit above the idx size so "grow" is admitted, but small
	// enough that a doubled file will exceed it.
	seedIdx(t, dir, "filler", 40)
	var base int64
	for _, id := range []string{"grow", "filler"} {
		st, err := os.Stat(IdxPath(dir, id))
		if err != nil {
			t.Fatalf("stat %s: %v", id, err)
		}
		if st.Size() > base {
			base = st.Size()
		}
	}
	m.SetExternalLimit(base + 1)
	m.SetTotalBudget(1 << 20)
	m.scanExternal()
	_ = m.Query([]string{"token-alpha"}, "grow", 2)
	first := m.TotalDecodedBytes()
	if first == 0 {
		t.Fatal("grow must be decoded after first query")
	}

	// Rewrite the idx to 2x size (newer mtime) so the refresh takes the
	// grown-past-limit delete branch while the entry is still decoded.
	seedIdx(t, dir, "grow", 80)
	st, err := os.Stat(IdxPath(dir, "grow"))
	if err != nil {
		t.Fatalf("stat grown idx: %v", err)
	}
	if st.Size() <= base+1 {
		t.Fatalf("grown idx %d must exceed externalLimit %d", st.Size(), base+1)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(IdxPath(dir, "grow"), future, future)
	m.refreshExternal()

	if got := m.TotalDecodedBytes(); got != 0 {
		t.Fatalf("over-limit refresh delete must release decoded slot: totalDecoded=%d want 0", got)
	}
	m.mu.Lock()
	hasGrow := m.external["grow"] != nil
	lru := len(m.evictionOrder)
	m.mu.Unlock()
	if hasGrow {
		t.Fatal("grown-past-limit entry must be deleted from the external table")
	}
	// The refresh triggers a scanExternal rebuild (count mismatch), which
	// now also scrubs the stale id out of evictionOrder - pin both halves.
	if lru != 0 {
		t.Fatalf("evictionOrder must not keep ghost ids after over-limit delete: %d entries", lru)
	}

	// Budget must still admit new decodes (no ghost blockage).
	_ = m.Query([]string{"token-alpha"}, "filler", 2)
	if m.TotalDecodedBytes() == 0 {
		t.Fatal("new decode must be admissible after ghost release")
	}
}

// ---- from zz_issue5710_test.go ----

// #5710 regression pins: SetLiveID and TailMissingSources must apply the
// self budget (the 256MB-approx cap) so a transcript-heavy live session or
// host tail build cannot materialize an uncapped trigram index (observed as
// 1-3.3GB heapInuse on fresh instances within their first hour).

// writeTranscript appends n message lines of ~textKB text each to <dir>/<id>.jsonl
// in the real on-disk record shape consumed by indexLine.
func writeTranscript(t *testing.T, dir, id string, n, textKB int) {
	t.Helper()
	var sb strings.Builder
	ts := time.Unix(1700000000, 0)
	chunk := strings.Repeat("配置会话索引内存", 128) // ~3KB per repeat
	for i := 0; i < n; i++ {
		sb.Reset()
		sb.WriteString("{\"type\":\"message\",\"timestamp\":\"")
		sb.WriteString(ts.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano))
		sb.WriteString("\",\"message\":{\"role\":\"user\",\"content\":[{\"type\":\"text\",\"text\":\"")
		written := 0
		for written < textKB*1024 {
			sb.WriteString(chunk)
			written += len(chunk)
		}
		sb.WriteString("\"}]}}\n")
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// SetLiveID over an over-cap transcript must end capped with the postings
// dropped (retroactive SetSelfBudget), not an uncapped full index.
func TestIssue5710SetLiveIDAppliesSelfBudget(t *testing.T) {
	// 40KB budget: approxBytes charges 40B per text byte, so ~1.1KB of
	// message text already exceeds it.
	t.Setenv("GGCODE_SESSIONIDX_SELF_BUDGET", "40960")
	dir := t.TempDir()
	id := "20261116-203000-aaaa1111bbbb2222"
	writeTranscript(t, dir, id, 2, 8) // 2 lines x 8KB text = 16KB text -> approx 640KB > 40KB

	m := NewManager(dir, "")
	m.SetLiveID(id)

	ix := m.Self()
	if ix == nil {
		t.Fatal("self index missing after SetLiveID")
	}
	if !ix.Capped() {
		t.Fatal("#5710: SetLiveID built an uncapped index for an over-budget transcript")
	}
	ix.mu.RLock()
	nTrig := len(ix.triID)
	ix.mu.RUnlock()
	if nTrig != 0 {
		t.Fatalf("#5710: capped SetLiveID index retained %d trigrams (postings must be dropped)", nTrig)
	}
}

// Under the cap the live index still works - the budget must not over-block.
func TestIssue5710SetLiveIDIndexesUnderCap(t *testing.T) {
	t.Setenv("GGCODE_SESSIONIDX_SELF_BUDGET", "4194304") // 4MB: plenty for ~2KB text
	dir := t.TempDir()
	id := "20261116-203001-aaaa1111bbbb2222"
	writeTranscript(t, dir, id, 1, 1)

	m := NewManager(dir, "")
	m.SetLiveID(id)

	ix := m.Self()
	if ix == nil || ix.Capped() {
		t.Fatal("under-cap live session must be indexed without capping")
	}
	ix.mu.RLock()
	nTrig := len(ix.triID)
	ix.mu.RUnlock()
	if nTrig == 0 {
		t.Fatal("under-cap live session indexed no trigrams")
	}
}

// Tail builds must skip sources whose raw size already implies an
// over-budget index (a capped build never persists, so retrying every cycle
// is churn), and must cap the ones it does build.
func TestIssue5710TailSkipsOverCapSources(t *testing.T) {
	// 40KB budget -> skip gate at 1024 raw bytes.
	t.Setenv("GGCODE_SESSIONIDX_SELF_BUDGET", "40960")
	dir := t.TempDir()
	small := "20261116-203002-aaaa1111bbbb2222"
	writeTranscript(t, dir, small, 1, 0) // one tiny line (~400 bytes raw)
	big := "20261116-203003-cccc3333dddd4444"
	writeTranscript(t, dir, big, 2, 8) // ~16KB raw: over the 1024B gate

	m := NewManager(dir, "")
	built := m.TailMissingSources(200 << 20)
	if built != 1 {
		t.Fatalf("#5710: tail built %d indexes, want 1 (only the under-gate source)", built)
	}
	// The small session's idx must exist on disk (persisted build).
	smallIdx := filepath.Join(dir, "idx", small+".idx")
	if _, err := os.Stat(smallIdx); err != nil {
		t.Fatalf("small source must get a persisted idx: %v", err)
	}
	// The big session must NOT get an idx, and a second pass must not retry it.
	bigIdx := filepath.Join(dir, "idx", big+".idx")
	if _, err := os.Stat(bigIdx); err == nil {
		t.Fatal("#5710: over-cap source must not be tail-built (uncapped index / churn)")
	}
	if again := m.TailMissingSources(200 << 20); again != 0 {
		t.Fatalf("#5710: second tail pass retried the skipped source (built %d)", again)
	}
}

func TestIssue5710MaxIndexableSourceBytes(t *testing.T) {
	if got := MaxIndexableSourceBytes(0); got != 0 {
		t.Fatalf("disabled budget must disable the gate, got %d", got)
	}
	if got := MaxIndexableSourceBytes(256 << 20); got != (256<<20)/40 {
		t.Fatalf("gate math wrong: %d", got)
	}
}
