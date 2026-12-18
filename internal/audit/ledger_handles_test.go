package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Two handles on one ledger (one per agent in a session) used to keep
// separate chain heads, so every append computed Seq+1/PrevHash from its own
// stale copy and interleaved appends forked the chain. Handles must share one
// head per ledger file.
func TestTwoHandlesOnOneLedgerShareChainHead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l1, err := Open(path, "s1")
	if err != nil {
		t.Fatalf("Open1: %v", err)
	}
	defer l1.Close()
	l2, err := Open(path, "s2")
	if err != nil {
		t.Fatalf("Open2: %v", err)
	}
	defer l2.Close()

	first, err := l1.Append(ev("a", StatusOK))
	if err != nil {
		t.Fatalf("l1.Append: %v", err)
	}
	second, err := l2.Append(ev("b", StatusOK))
	if err != nil {
		t.Fatalf("l2.Append: %v", err)
	}
	if second.Seq != first.Seq+1 || second.PrevHash != first.Hash {
		t.Fatalf("second handle chained onto a stale head: seq=%d prev=%s, want seq=%d prev=%s",
			second.Seq, second.PrevHash, first.Seq+1, first.Hash)
	}
	rep, err := Verify(path)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !rep.OK() || rep.Entries != 2 {
		t.Errorf("report = %+v, want clean 2-entry chain", rep)
	}
}

func TestTwoHandlesConcurrentAppendsStayChained(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l1, err := Open(path, "s1")
	if err != nil {
		t.Fatalf("Open1: %v", err)
	}
	defer l1.Close()
	l2, err := Open(path, "s2")
	if err != nil {
		t.Fatalf("Open2: %v", err)
	}
	defer l2.Close()

	const n = 64
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			if _, err := l1.Append(ev(fmt.Sprintf("a_%d", i), StatusOK)); err != nil {
				t.Errorf("l1.Append: %v", err)
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			if _, err := l2.Append(ev(fmt.Sprintf("b_%d", i), StatusOK)); err != nil {
				t.Errorf("l2.Append: %v", err)
			}
		}(i)
	}
	wg.Wait()

	rep, err := Verify(path)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if rep.Entries != 2*n || !rep.OK() {
		t.Errorf("report = %+v, want clean %d-entry chain", rep, 2*n)
	}
}

// A second ggcode process appending to the same ledger is not visible through
// the registry; the next append must still chain onto the entry it wrote.
func TestAppendAdoptsTailWrittenByAnotherProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := Open(path, "s")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()
	first, err := l.Append(ev("a", StatusOK))
	if err != nil {
		t.Fatalf("Append: %v", err)
	}

	foreign := Entry{
		Seq:        first.Seq + 1,
		Time:       "2026-01-01T00:00:00Z",
		Session:    "other-process",
		Tool:       "foreign",
		Status:     StatusOK,
		InputHash:  "abc123",
		DurationMS: 7,
		PrevHash:   first.Hash,
	}
	foreign.Hash = hashEntry(foreign)
	line, _ := json.Marshal(foreign)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open for foreign append: %v", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		t.Fatalf("foreign append: %v", err)
	}
	f.Close()

	next, err := l.Append(ev("b", StatusOK))
	if err != nil {
		t.Fatalf("Append after foreign write: %v", err)
	}
	if next.Seq != foreign.Seq+1 || next.PrevHash != foreign.Hash {
		t.Fatalf("append ignored the other process's entry: seq=%d prev=%s, want seq=%d prev=%s",
			next.Seq, next.PrevHash, foreign.Seq+1, foreign.Hash)
	}
	rep, err := Verify(path)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !rep.OK() || rep.Entries != 3 {
		t.Errorf("report = %+v, want clean 3-entry chain", rep)
	}
}

// Closing one handle must not pull the descriptor out from under the others;
// the last Close releases it and a subsequent Open rescans the file.
func TestCloseOneHandleKeepsSharedLedgerOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l1, err := Open(path, "s1")
	if err != nil {
		t.Fatalf("Open1: %v", err)
	}
	l2, err := Open(path, "s2")
	if err != nil {
		t.Fatalf("Open2: %v", err)
	}
	if err := l1.Close(); err != nil {
		t.Fatalf("Close1: %v", err)
	}
	if _, err := l1.Append(ev("closed", StatusOK)); err == nil {
		t.Fatal("closed handle must refuse appends")
	}
	second, err := l2.Append(ev("b", StatusOK))
	if err != nil {
		t.Fatalf("l2.Append after l1.Close: %v", err)
	}
	if err := l2.Close(); err != nil {
		t.Fatalf("Close2: %v", err)
	}

	l3, err := Open(path, "s3")
	if err != nil {
		t.Fatalf("Open3: %v", err)
	}
	defer l3.Close()
	third, err := l3.Append(ev("c", StatusOK))
	if err != nil {
		t.Fatalf("l3.Append: %v", err)
	}
	if third.Seq != second.Seq+1 || third.PrevHash != second.Hash {
		t.Errorf("reopen did not continue the chain: seq=%d prev=%s", third.Seq, third.PrevHash)
	}
	rep, err := Verify(path)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !rep.OK() || rep.Entries != 2 {
		t.Errorf("report = %+v, want clean 2-entry chain", rep)
	}
}

// The registry key must not depend on whether the ledger file existed yet or
// on which symlinked spelling of its directory the caller used.
func TestLedgerKeyIsStableAcrossSymlinkedDirAndFirstOpen(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	viaLink := filepath.Join(link, "audit.jsonl")
	viaReal := filepath.Join(real, "audit.jsonl")
	if got := ledgerKey(viaLink); got != ledgerKey(viaReal) {
		t.Fatalf("ledgerKey differs before the file exists: %q vs %q", ledgerKey(viaLink), ledgerKey(viaReal))
	}

	l1, err := Open(viaLink, "s1")
	if err != nil {
		t.Fatalf("Open1: %v", err)
	}
	defer l1.Close()
	if got := ledgerKey(viaLink); got != ledgerKey(viaReal) {
		t.Fatalf("ledgerKey differs after the file exists: %q vs %q", ledgerKey(viaLink), ledgerKey(viaReal))
	}
	l2, err := Open(viaReal, "s2")
	if err != nil {
		t.Fatalf("Open2: %v", err)
	}
	defer l2.Close()
	if l1.core != l2.core {
		t.Fatal("handles opened through the symlink and the real path did not share one core")
	}
}
