// empty regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"maunium.net/go/mautrix"
)

// ---- from zz_issue1851_test.go ----

func TestSyncStoreKeyedByNameAndUser(t *testing.T) {
	dir := t.TempDir()
	a := newSyncStoreForAdapter(dir, "work", "@alice:example.org")
	b := newSyncStoreForAdapter(dir, "work", "@bob:example.org")
	if a.path == b.path {
		t.Fatalf("same-named adapters with different users must get different store files: %q", a.path)
	}

	if err := a.SaveNextBatch(context.Background(), "@alice:example.org", "tok-alice"); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.LoadNextBatch(context.Background(), "@bob:example.org"); got != "" {
		t.Fatalf("bob's store leaked alice's token: %q", got)
	}
}

func TestSyncStoreMigratesLegacyNameOnlyPath(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "work.json")
	if err := os.WriteFile(legacy, []byte(`{"user_id":"@alice:example.org","next_batch":"kept-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := newSyncStoreForAdapter(dir, "work", "@alice:example.org")
	if store.path == legacy {
		t.Fatal("user-scoped path expected")
	}
	if got, _ := store.LoadNextBatch(context.Background(), "@alice:example.org"); got != "kept-token" {
		t.Fatalf("legacy token must survive the migration, got %q", got)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy file must be renamed away, stat err = %v", err)
	}

	store2 := newSyncStoreForAdapter(dir, "work", "@alice:example.org")
	if got, _ := store2.LoadNextBatch(context.Background(), "@alice:example.org"); got != "kept-token" {
		t.Fatalf("token must remain after repeated opens, got %q", got)
	}
}

func TestSyncStoreEmptyUserFallsBackToNameOnly(t *testing.T) {
	dir := t.TempDir()
	store := newSyncStoreForAdapter(dir, "work", "")
	want := filepath.Join(dir, "work.json")
	if store.path != want {
		t.Fatalf("empty userID must keep the name-only path: got %q want %q", store.path, want)
	}
}

func TestCryptoDBKeyedByNameAndUser(t *testing.T) {
	dir := t.TempDir()
	a := newCryptoDBForAdapter(dir, "work", "@alice:example.org")
	b := newCryptoDBForAdapter(dir, "work", "@bob:example.org")
	if a == b {
		t.Fatalf("same-named adapters with different users must get different crypto dbs: %q", a)
	}
}

func TestCryptoDBMigratesLegacyNameOnlyPath(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "work.db")
	if err := os.WriteFile(legacy, []byte("legacy-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := newCryptoDBForAdapter(dir, "work", "@alice:example.org")
	if got == legacy {
		t.Fatal("user-scoped crypto db path expected")
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatalf("migrated db must exist: %v", err)
	}
	if string(data) != "legacy-db" {
		t.Fatalf("legacy crypto db content must survive the rename, got %q", data)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy db must be renamed away, stat err = %v", err)
	}
}

func TestCryptoDBEmptyUserFallsBackToNameOnly(t *testing.T) {
	dir := t.TempDir()
	got := newCryptoDBForAdapter(dir, "work", "")
	want := filepath.Join(dir, "work.db")
	if got != want {
		t.Fatalf("empty userID must keep the name-only path: got %q want %q", got, want)
	}
}

func TestSelfHealingSyncerFiresTokenResetCallback(t *testing.T) {
	dir := t.TempDir()
	store := &fileSyncStore{path: filepath.Join(dir, "m.json")}
	var reset int32
	wrapped := &selfHealingSyncer{
		DefaultSyncer: mautrix.NewDefaultSyncer(),
		store:         store,
		onTokenReset:  func() { atomic.AddInt32(&reset, 1) },
	}
	_, err := wrapped.OnFailedSync(nil, &mautrix.HTTPError{
		RespError: &mautrix.RespError{ErrCode: "M_UNKNOWN_POS", StatusCode: http.StatusBadRequest},
	})
	if err == nil {
		t.Fatal("M_UNKNOWN_POS must return an error (Sync exits, outer loop reconnects)")
	}
	if atomic.LoadInt32(&reset) != 1 {
		t.Fatal("onTokenReset must fire exactly once on M_UNKNOWN_POS (didFirstSync gate reset #2112)")
	}

	_, _ = wrapped.OnFailedSync(nil, &mautrix.HTTPError{
		RespError: &mautrix.RespError{ErrCode: "M_LIMIT_EXCEEDED", StatusCode: http.StatusTooManyRequests},
	})
	if atomic.LoadInt32(&reset) != 1 {
		t.Fatal("onTokenReset must not fire for unrelated sync errors")
	}
}

// ---- from zz_issue2967_test.go ----

func TestIssue2967ChannelIDFallbackResolves(t *testing.T) {
	var sessions sync.Map
	sessions.Store("sess-1", &pcSession{})
	binding := ChannelBinding{TargetID: "app-77", ChannelID: "sess-1"}
	if got := resolvePCSessionID(&sessions, binding); got != "sess-1" {
		t.Fatalf("#2967: fallback failed, got %q want sess-1 (app reply routing stays broken)", got)
	}
}

func TestIssue2967DirectTargetIDHitUnchanged(t *testing.T) {
	var sessions sync.Map
	sessions.Store("sess-1", &pcSession{})
	binding := ChannelBinding{TargetID: "sess-1", ChannelID: "sess-9"}
	if got := resolvePCSessionID(&sessions, binding); got != "sess-1" {
		t.Fatalf("#2967: direct TargetID hit must stay preferred, got %q", got)
	}
}

func TestIssue2967BothMissReturnsOriginal(t *testing.T) {
	var sessions sync.Map
	sessions.Store("other", &pcSession{})
	binding := ChannelBinding{TargetID: "app-77", ChannelID: "sess-gone"}

	if got := resolvePCSessionID(&sessions, binding); got != "app-77" {
		t.Fatalf("#2967: both-miss must return original for accurate error, got %q", got)
	}
}

func TestIssue2967EmptyBindingReturnsEmpty(t *testing.T) {
	var sessions sync.Map
	if got := resolvePCSessionID(&sessions, ChannelBinding{}); got != "" {
		t.Fatalf("#2967: empty binding must resolve empty, got %q", got)
	}
}
