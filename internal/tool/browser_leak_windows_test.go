//go:build windows

package tool

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestWindowsProfileLockHeldFailsClosed pins the lockfile arm of the
// Windows GC: present = held, "does not exist" = not held, and any other
// Stat error = held. The old implementation returned err == nil, so a
// permission or I/O error made a possibly-locked profile look free.
func TestWindowsProfileLockHeldFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if windowsProfileLockHeld(dir) {
		t.Fatal("profile dir without a lockfile must not be held")
	}
	if windowsProfileLockHeld(filepath.Join(dir, "missing-dir")) {
		t.Fatal("missing profile dir (ErrNotExist) must not be held")
	}

	if err := os.WriteFile(lockfilePath(dir), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if !windowsProfileLockHeld(dir) {
		t.Fatal("existing lockfile must be held")
	}

	old := lockfileStat
	lockfileStat = func(string) (os.FileInfo, error) { return nil, errors.New("boom") }
	t.Cleanup(func() { lockfileStat = old })
	if !windowsProfileLockHeld(dir) {
		t.Fatal("unknown Stat error must count as held (fail closed)")
	}
}
