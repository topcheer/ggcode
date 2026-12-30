// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// ---- from zz_issue2892_test.go ----

// #2892: persist failures must not be silently swallowed - after bounded
// retries the failure is counted (and the originating peer closed on live
// connections). Closed store simulates disk failure (disk full / EIO).
func TestPersistEventDurableRetriesThenCountsFailure(t *testing.T) {
	s, err := openRelayStore(filepath.Join(t.TempDir(), "relay.db"), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	h := newHub(s)
	r := newRoom("tok-persist-fail")
	p := newPeer(h, r, "server", nil)

	h.persistEventDurable(p, "relay.persist-event", r.token,
		relayMessage{SessionID: "s1", EventID: "e1", AuthorityEpoch: 1}, []byte("{}"))

	deadline := time.Now().Add(5 * time.Second)
	for atomic.LoadUint64(&h.stats.persistErrors) < relayPersistMaxAttempts {
		if time.Now().After(deadline) {
			t.Fatalf("persistErrors = %d, want %d (retries exhausted)",
				atomic.LoadUint64(&h.stats.persistErrors), relayPersistMaxAttempts)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := atomic.LoadUint64(&h.stats.persistedEvents); got != 0 {
		t.Fatalf("persistedEvents = %d, want 0 with a failing store", got)
	}
}

// #2892 happy path: one success record, zero error records.
func TestPersistEventDurableSuccess(t *testing.T) {
	s, err := openRelayStore(filepath.Join(t.TempDir(), "relay.db"), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := newHub(s)
	r := newRoom("tok-persist-ok")
	p := newPeer(h, r, "server", nil)

	h.persistEventDurable(p, "relay.persist-event", r.token,
		relayMessage{SessionID: "s1", EventID: "e1", AuthorityEpoch: 1}, []byte("{}"))

	deadline := time.Now().Add(5 * time.Second)
	for atomic.LoadUint64(&h.stats.persistedEvents) < 1 {
		if time.Now().After(deadline) {
			t.Fatal("persistedEvents = 0, want 1")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := atomic.LoadUint64(&h.stats.persistErrors); got != 0 {
		t.Fatalf("persistErrors = %d, want 0", got)
	}
}

// ---- from zz_issue2899_test.go ----

// zz_issue2899_test.go - regression probe for #2899: persisted ACK cursors
// must only move FORWARD. The in-memory path (onAck) has a monotonic guard,
// but saveClientCursor was an unconditional upsert called from per-ack
// goroutines - an out-of-order pair (E2 commits before E1) silently rolled
// the persisted cursor back and replayed already-acked events after a
// restart. A stale upsert must now be a no-op.
func TestIssue2899CursorUpsertMonotonic(t *testing.T) {
	store := newStoreForTest(t)
	token := "token-2899-monotonic"
	hash := hashToken(token)

	if err := store.saveClientCursor(hash, "client-1", "sess-1", "ev-000000002"); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	if err := store.saveClientCursor(hash, "client-1", "sess-1", "ev-000000001"); err != nil {
		t.Fatalf("stale save: %v", err)
	}
	got, err := store.loadClientCursor(hash, "client-1")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got != "ev-000000002" {
		t.Fatalf("#2899: persisted cursor rolled back to %q, want ev-000000002", got)
	}

	if err := store.saveClientCursor(hash, "client-1", "sess-1", "ev-000000010"); err != nil {
		t.Fatalf("forward save: %v", err)
	}
	got, err = store.loadClientCursor(hash, "client-1")
	if err != nil {
		t.Fatalf("load after forward: %v", err)
	}
	if got != "ev-000000010" {
		t.Fatalf("forward save must advance, got %q", got)
	}

	if err := store.saveClientCursor(hash, "client-1", "sess-1", "ev-000000010"); err != nil {
		t.Fatalf("equal save: %v", err)
	}
	got, _ = store.loadClientCursor(hash, "client-1")
	if got != "ev-000000010" {
		t.Fatalf("equal save must not change cursor, got %q", got)
	}
}

// ---- from zz_issue747_cursors_test.go ----

// Regression guard for #747: cleanupExpired must delete expired
// relay_client_cursors rows. Before the fix, retention cleanup removed the
// room but left its cursor rows as permanent orphans (unbounded growth), and
// token-recreated rooms could read back stale cursors.
func TestRelayStoreCleanupExpiredRemovesCursors(t *testing.T) {
	store := newStoreForTest(t)
	token := "token-1234567890abcdef"
	persistTestEvent(t, store, token, "sess-1", "ev-000000001")
	if err := store.saveClientCursor(hashToken(token), "client-1", "sess-1", "ev-000000001"); err != nil {
		t.Fatal(err)
	}

	if got, err := store.loadClientCursor(hashToken(token), "client-1"); err != nil || got != "ev-000000001" {
		t.Fatalf("pre-cleanup cursor = %q, %v; want ev-000000001", got, err)
	}

	if err := store.cleanupExpired(time.Now().Add(defaultCleanupAge + time.Hour)); err != nil {
		t.Fatal(err)
	}

	got, err := store.loadClientCursor(hashToken(token), "client-1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("cursor after cleanup = %q, want removed (empty)", got)
	}
}

// Fresh cursors (within retention) must survive cleanup.
func TestRelayStoreCleanupKeepsFreshCursors(t *testing.T) {
	store := newStoreForTest(t)
	token := "token-1234567890abcdef"
	persistTestEvent(t, store, token, "sess-1", "ev-000000001")
	if err := store.saveClientCursor(hashToken(token), "client-1", "sess-1", "ev-000000001"); err != nil {
		t.Fatal(err)
	}

	if err := store.cleanupExpired(time.Now()); err != nil {
		t.Fatal(err)
	}

	got, err := store.loadClientCursor(hashToken(token), "client-1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "ev-000000001" {
		t.Fatalf("fresh cursor after cleanup = %q, want ev-000000001", got)
	}
}
