package tool

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHasBeenSeen(t *testing.T) {
	tracker := NewFileIntegrityTracker()
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "seen.go")
	os.WriteFile(path, []byte("x"), 0644)

	if tracker.HasBeenSeen(path) {
		t.Error("expected HasBeenSeen=false for unseen file")
	}

	tracker.RecordRead(path)
	if !tracker.HasBeenSeen(path) {
		t.Error("expected HasBeenSeen=true after RecordRead")
	}
}
