package lanchat

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCloseWaitsForPinPersistence pins the teardown ordering: a signed DM
// schedules an async key-pin save; Close must return only after that save
// finished, so removing the store directory right after Close always works
// (before the fix the removal raced the save and TempDir cleanup failed with
// "directory not empty").
func TestCloseWaitsForPinPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	h := NewHub("self-node", "daemon", "http://127.0.0.1:1", communityKey, NewStore(dir), WorkspaceMeta{})
	key := issue3402Key(t, filepath.Join(t.TempDir(), "peer"))
	h.HandleIncomingMessage(issue3402SignedDM(t, key, "m1", "friend-node", "hello"))

	h.Close()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll after Close: %v (a pin save was still writing)", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("store dir still exists after RemoveAll: %v", err)
	}
	// Close is idempotent.
	h.Close()
}
