package util

import (
	"path/filepath"
	"testing"
)

func TestFileLockAcquireReleaseCycle(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := FileLock(lockPath)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	unlock()

	unlock2, err := FileLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	unlock2()
}
