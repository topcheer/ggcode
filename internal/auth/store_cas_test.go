package auth

import (
	"path/filepath"
	"testing"
	"time"
)

// newStaleStore returns a store holding one expired credential and the
// snapshot of it a refresher would have read (UpdatedAt as persisted).
func newStaleStore(t *testing.T) (*Store, *Info) {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "provider_auth.json"))
	if err := store.Save(&Info{
		ProviderID:   ProviderAnthropic,
		Type:         "oauth",
		AccessToken:  "stale-at",
		RefreshToken: "rt-0",
		ExpiresAt:    time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Load(ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if snap == nil {
		t.Fatal("stale snapshot missing")
	}
	return store, snap
}

func freshInfo(accessToken, refreshToken string) *Info {
	return &Info{
		ProviderID:   ProviderAnthropic,
		Type:         "oauth",
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresAt:    time.Now().Add(time.Hour),
	}
}

func mustLoad(t *testing.T, store *Store) *Info {
	t.Helper()
	got, err := store.Load(ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSaveIfStale_WritesWhenRecordUnchanged(t *testing.T) {
	store, stale := newStaleStore(t)
	kept, err := store.SaveIfStale(stale, freshInfo("fresh-at", "rt-1"))
	if err != nil {
		t.Fatal(err)
	}
	if kept == nil || kept.AccessToken != "fresh-at" || kept.RefreshToken != "rt-1" {
		t.Fatalf("kept = %+v, want the fresh record", kept)
	}
	if got := mustLoad(t, store); got.AccessToken != "fresh-at" || got.RefreshToken != "rt-1" {
		t.Errorf("on disk = %+v, want the fresh record", got)
	}
}

func TestSaveIfStale_KeepsRecordAnotherProcessStored(t *testing.T) {
	store, stale := newStaleStore(t)
	// Another ggcode process completed the same refresh first.
	if err := store.Save(freshInfo("other-at", "rt-other")); err != nil {
		t.Fatal(err)
	}
	// This process finishes later and tries to persist its own result.
	kept, err := store.SaveIfStale(stale, freshInfo("late-at", "rt-late"))
	if err != nil {
		t.Fatal(err)
	}
	if kept == nil || kept.AccessToken != "other-at" {
		t.Fatalf("kept = %+v, want the record the other process stored", kept)
	}
	if got := mustLoad(t, store); got.AccessToken != "other-at" || got.RefreshToken != "rt-other" {
		t.Fatalf("late writer overwrote the newer credential: %+v", got)
	}
}

func TestSaveIfStale_DoesNotResurrectRemovedRecord(t *testing.T) {
	store, stale := newStaleStore(t)
	if err := store.Delete(ProviderAnthropic); err != nil {
		t.Fatal(err)
	}
	kept, err := store.SaveIfStale(stale, freshInfo("late-at", "rt-late"))
	if err != nil {
		t.Fatal(err)
	}
	if kept != nil {
		t.Fatalf("kept = %+v, want nil for a removed record", kept)
	}
	if got := mustLoad(t, store); got != nil {
		t.Fatalf("a credential removed during the refresh was resurrected: %+v", got)
	}
}

func TestDeleteIfStale_RemovesUnchangedRecord(t *testing.T) {
	store, stale := newStaleStore(t)
	kept, err := store.DeleteIfStale(stale)
	if err != nil {
		t.Fatal(err)
	}
	if kept != nil {
		t.Fatalf("kept = %+v, want nil after delete", kept)
	}
	if got := mustLoad(t, store); got != nil {
		t.Fatalf("dead token was not removed: %+v", got)
	}
}

func TestDeleteIfStale_KeepsRecordAnotherProcessStored(t *testing.T) {
	store, stale := newStaleStore(t)
	if err := store.Save(freshInfo("other-at", "rt-other")); err != nil {
		t.Fatal(err)
	}
	kept, err := store.DeleteIfStale(stale)
	if err != nil {
		t.Fatal(err)
	}
	if kept == nil || kept.AccessToken != "other-at" {
		t.Fatalf("kept = %+v, want the record the other process stored", kept)
	}
	if got := mustLoad(t, store); got == nil || got.AccessToken != "other-at" {
		t.Fatalf("stale refresher deleted the newer credential: %+v", got)
	}
}

func TestSaveIfStale_RejectsNil(t *testing.T) {
	store, stale := newStaleStore(t)
	if _, err := store.SaveIfStale(nil, freshInfo("a", "b")); err == nil {
		t.Fatal("nil stale snapshot must be rejected")
	}
	if _, err := store.SaveIfStale(stale, nil); err == nil {
		t.Fatal("nil fresh record must be rejected")
	}
	if _, err := store.DeleteIfStale(nil); err == nil {
		t.Fatal("nil stale snapshot must be rejected")
	}
	if got := mustLoad(t, store); got == nil || got.AccessToken != "stale-at" {
		t.Fatalf("rejected calls must leave the record alone: %+v", got)
	}
}
