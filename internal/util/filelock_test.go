package util

import (
	"errors"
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

// TryFileLock is the leader-election primitive: it must fail immediately
// (ErrLockBusy) while another holder has the lock, and succeed again once
// the holder releases it.
func TestTryFileLockBusyUntilReleased(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "leader.lock")
	unlock, err := TryFileLock(lockPath)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := TryFileLock(lockPath); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("second acquire must report ErrLockBusy, got %v", err)
	}
	unlock()

	unlock2, err := TryFileLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	unlock2()
}
