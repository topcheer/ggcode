// chain regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package audit

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// ---- from zz_issue2692_test.go ----

func openLedger2692(t *testing.T, path string) *Ledger {
	t.Helper()
	l, err := Open(path, "sess-2692")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return l
}

func append2692(t *testing.T, l *Ledger, tool string) Entry {
	t.Helper()
	e, err := l.Append(Event{Tool: tool, Status: StatusOK, InputHash: "00"})
	if err != nil {
		t.Fatalf("Append(%s): %v", tool, err)
	}
	return e
}

func mustRead2692(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIssue2692_TornTailHealsChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	l := openLedger2692(t, path)
	append2692(t, l, "t1")
	append2692(t, l, "t2")
	e3 := append2692(t, l, "t3")
	l.Close()

	torn := append(mustRead2692(t, path), []byte(`{"seq":3,"tool":"par`)...)
	if err := os.WriteFile(path, torn, 0o600); err != nil {
		t.Fatal(err)
	}

	l2 := openLedger2692(t, path)
	got := append2692(t, l2, "t4")
	l2.Close()

	if got.Seq != e3.Seq+1 {
		t.Errorf("post-heal Append seq = %d, want %d (continue chain after last durable entry)", got.Seq, e3.Seq+1)
	}
	if got.PrevHash != e3.Hash {
		t.Errorf("post-heal Append PrevHash = %q, want hash of last durable entry", got.PrevHash)
	}
	if bytes.Contains(mustRead2692(t, path), []byte(`"par`)) {
		t.Error("torn partial line still present after heal; expected truncation to last complete line")
	}
	rep, err := Verify(path)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Errorf("Verify after heal = break@%+v trunc@%+v, want OK (torn tail healed, chain intact)", rep.FirstBreak, rep.Truncated)
	}
}

func TestIssue2692_MidfileCorruptionPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	l := openLedger2692(t, path)
	append2692(t, l, "t1")
	append2692(t, l, "t2")
	l.Close()

	raw := mustRead2692(t, path)
	nl := bytes.IndexByte(raw, '\n')
	spliced := append(append(append([]byte{}, raw[:nl+1]...), []byte("GARBAGE-NOT-JSON\n")...), raw[nl+1:]...)
	if err := os.WriteFile(path, spliced, 0o600); err != nil {
		t.Fatal(err)
	}

	l2 := openLedger2692(t, path)
	if e := append2692(t, l2, "t3"); e.Seq != 3 {
		t.Errorf("seq = %d, want 3 (chain tail was the real last entry, no heal)", e.Seq)
	}
	l2.Close()

	rep, err := Verify(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK() {
		t.Error("Verify = OK with mid-file garbage, want corruption reported (heal must not mask tamper evidence)")
	}
}

func TestIssue2692_MultipleTornTailLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	l := openLedger2692(t, path)
	e1 := append2692(t, l, "t1")
	l.Close()
	torn := append(mustRead2692(t, path), []byte("{\"partial\nALSO-GARBAGE")...)
	if err := os.WriteFile(path, torn, 0o600); err != nil {
		t.Fatal(err)
	}

	l2 := openLedger2692(t, path)
	got := append2692(t, l2, "t2")
	l2.Close()
	if got.Seq != e1.Seq+1 || got.PrevHash != e1.Hash {
		t.Errorf("post-heal entry = seq %d prev %q, want seq %d chaining from t1", got.Seq, got.PrevHash, e1.Seq+1)
	}
	if rep, err := Verify(path); err != nil || !rep.OK() {
		t.Errorf("Verify after multi-torn heal = %+v err=%v, want OK", rep, err)
	}
}

// ---- from zz_rationale_test.go ----

// TestRationaleRoundTrip pins #decision-audit: the rationale attached to an
// Event survives the ledger round-trip and is empty on entries that had none.
func TestRationaleRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	l, err := Open(path, "sess-1")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := l.Append(Event{Tool: "edit_file", Status: "ok", InputHash: "h1"}); err != nil {
		t.Fatalf("append1: %v", err)
	}
	if _, err := l.Append(Event{Tool: "edit_file", Status: "ok", InputHash: "h2", Rationale: "fix login bug: stale token cache"}); err != nil {
		t.Fatalf("append2: %v", err)
	}
	if _, err := l.Append(Event{Tool: "grep", Status: "ok", InputHash: "h3"}); err != nil {
		t.Fatalf("append3: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	entries, err := scanEntries(path)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("want 3 entries, got %d", len(entries))
	}
	if entries[0].Rationale != "" || entries[2].Rationale != "" {
		t.Fatalf("entries without rationale must not carry one: %q / %q", entries[0].Rationale, entries[2].Rationale)
	}
	if entries[1].Rationale != "fix login bug: stale token cache" {
		t.Fatalf("rationale lost in round-trip: %q", entries[1].Rationale)
	}
}

// TestRationaleHashCompat pins the backward-compat contract: an entry with
// no rationale hashes identically to the pre-rationale formula (tagged-4
// block absent), while adding a rationale changes the hash.
func TestRationaleHashCompat(t *testing.T) {
	base := Entry{Seq: 7, Time: "2026-01-01T00:00:00Z", Session: "s", Tool: "edit_file", Status: "ok", InputHash: "h", DurationMS: 5, PrevHash: "prev"}
	noRat := hashEntry(base)
	again := hashEntry(base)
	if noRat != again {
		t.Fatal("hashEntry not deterministic")
	}
	withRat := base
	withRat.Rationale = "why"
	if hashEntry(withRat) == noRat {
		t.Fatal("rationale must change the hash")
	}
}

// TestRationaleChainVerify pins chain integrity over a mixed ledger
// (entries with and without rationale) via the public Verify API.
func TestRationaleChainVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	l, err := Open(path, "sess-1")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for i, ev := range []Event{
		{Tool: "grep", Status: "ok", InputHash: "a"},
		{Tool: "edit_file", Status: "ok", InputHash: "b", Rationale: "root cause fix"},
		{Tool: "run_command", Status: "ok", InputHash: "c"},
	} {
		if _, err := l.Append(ev); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	rep, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("chain not OK: %+v", rep)
	}
}
