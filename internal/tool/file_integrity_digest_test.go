package tool

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTrackedDigestCache_SkipsUnchangedFiles pins the digest cache (Room host
// profile, 2027-01-02: trackedFileDigest allocated 15.5 GB in 3 h because every
// run_command snapshot re-read each tracked file): an unchanged file is read
// once across snapshots; a new mtime or a new size re-reads it; the digest
// value itself is the one trackedFileDigest computes.
func TestTrackedDigestCache_SkipsUnchangedFiles(t *testing.T) {
	tracker := NewFileIntegrityTracker()
	path := filepath.Join(t.TempDir(), "cached.txt")
	if err := os.WriteFile(path, []byte("v1 content"), 0o644); err != nil {
		t.Fatal(err)
	}
	tracker.RecordRead(path)
	key := normalizePath(path)
	want, ok := trackedFileDigest(path)
	if !ok {
		t.Fatal("trackedFileDigest failed on a fresh file")
	}

	digestFileReads.Store(0)
	snap := tracker.SnapshotTrackedWithDigests()
	if got := digestFileReads.Load(); got != 1 {
		t.Fatalf("first snapshot read %d files, want 1", got)
	}
	if got := snap[key].Digest; got != want {
		t.Fatalf("first snapshot digest %d, want %d", got, want)
	}

	// Unchanged: the second snapshot reads nothing.
	snap = tracker.SnapshotTrackedWithDigests()
	if got := digestFileReads.Load(); got != 1 {
		t.Fatalf("second snapshot re-read %d unchanged file(s); want 0 reads", got-1)
	}
	if got := snap[key].Digest; got != want {
		t.Fatalf("cached digest %d, want %d", got, want)
	}

	// A new mtime is a new key: re-read, same content, same digest.
	bumpMtime(t, path)
	snap = tracker.SnapshotTrackedWithDigests()
	if got := digestFileReads.Load(); got != 2 {
		t.Fatalf("snapshot after an mtime change read %d file(s), want 1", got-1)
	}
	if got := snap[key].Digest; got != want {
		t.Fatalf("digest after an mtime-only change %d, want %d", got, want)
	}
	snap = tracker.SnapshotTrackedWithDigests()
	if got := digestFileReads.Load(); got != 2 {
		t.Fatalf("snapshot after the re-read read %d file(s); want 0", got-2)
	}

	// A new size under the same mtime is a new key too: re-read, new digest.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("v2 content, longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	longer, ok := trackedFileDigest(path)
	if !ok || longer == want {
		t.Fatalf("the longer content must digest differently: got %d, want != %d (ok=%v)", longer, want, ok)
	}
	readsBefore := digestFileReads.Load()
	snap = tracker.SnapshotTrackedWithDigests()
	if got := digestFileReads.Load(); got != readsBefore+1 {
		t.Fatalf("snapshot after a size change read %d file(s), want 1", got-readsBefore)
	}
	if got := snap[key].Digest; got != longer {
		t.Fatalf("digest after a size change %d, want %d", got, longer)
	}
}

// TestTrackedDigestCache_EvictsOldest pins the bound: past the cap the oldest
// entry goes first, a re-inserted key is never evicted through its stale slot,
// and the cache never grows past the cap.
func TestTrackedDigestCache_EvictsOldest(t *testing.T) {
	var c digestCache
	c.cap = 2
	k1 := digestCacheKey{path: "a", size: 1, nanos: 1}
	k2 := digestCacheKey{path: "b", size: 1, nanos: 1}
	k3 := digestCacheKey{path: "c", size: 1, nanos: 1}
	c.put(k1, 11)
	c.put(k2, 22)
	c.put(k3, 33)
	if len(c.items) != 2 {
		t.Fatalf("cache holds %d entries past cap 2", len(c.items))
	}
	if d, ok := c.get(k1); ok {
		t.Fatalf("oldest entry survived: %d", d)
	}
	for _, k := range []digestCacheKey{k2, k3} {
		if _, ok := c.get(k); !ok {
			t.Fatalf("entry %s evicted before the oldest", k.path)
		}
	}
	// Re-insert the evicted key: the new entry evicts k2 (now the oldest),
	// and the stale slot of k1 never evicts its own live entry.
	c.put(k1, 44)
	if len(c.items) != 2 {
		t.Fatalf("cache holds %d entries past cap 2 after re-insert", len(c.items))
	}
	if d, ok := c.get(k1); !ok || d != 44 {
		t.Fatalf("re-inserted entry = %d, %v; want 44, true", d, ok)
	}
	if _, ok := c.get(k2); ok {
		t.Fatal("the oldest entry was not evicted by the re-insert")
	}
	if _, ok := c.get(k3); !ok {
		t.Fatal("the newest entry was evicted by the re-insert")
	}

	// The tracker's own cache stays bounded across snapshots of many files.
	tracker := NewFileIntegrityTracker()
	tracker.digests.cap = 3
	dir := t.TempDir()
	for _, name := range []string{"one", "two", "three", "four", "five"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		tracker.RecordRead(p)
	}
	for i := 0; i < 3; i++ {
		tracker.SnapshotTrackedWithDigests()
	}
	if got := len(tracker.digests.items); got > 3 {
		t.Fatalf("tracker cache holds %d entries, cap 3", got)
	}
}

// TestChangedSinceDigests_ContentConfirmUnchanged pins that the cache leaves
// the #5268 semantics as they were: an mtime bump with identical content is
// absorbed (not a command write) and advances the baseline, a real change is
// flagged, and a second comparison sees nothing new.
func TestChangedSinceDigests_ContentConfirmUnchanged(t *testing.T) {
	tracker := NewFileIntegrityTracker()
	path := filepath.Join(t.TempDir(), "confirm.txt")
	if err := os.WriteFile(path, []byte("same content"), 0o644); err != nil {
		t.Fatal(err)
	}
	tracker.RecordRead(path)
	snap := tracker.SnapshotTrackedWithDigests()

	// Identical rewrite (a sync tool touching the file): absorbed.
	if err := os.WriteFile(path, []byte("same content"), 0o644); err != nil {
		t.Fatal(err)
	}
	bumpMtime(t, path)
	if changed := tracker.ChangedSinceDigests(snap); len(changed) != 0 {
		t.Fatalf("identical-content mtime bump flagged as changed: %v", changed)
	}
	if changed := tracker.ChangedSinceDigests(snap); len(changed) != 0 {
		t.Fatalf("absorbed bump re-flagged on the second comparison: %v", changed)
	}

	// A real write after the snapshot: flagged once.
	future := time.Now().Add(2 * time.Hour)
	if err := os.WriteFile(path, []byte("new content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if changed := tracker.ChangedSinceDigests(snap); len(changed) != 1 || changed[0] != normalizePath(path) {
		t.Fatalf("real change not flagged: %v", changed)
	}
}
