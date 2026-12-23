//go:build windows

package tool

import (
	"errors"
	"io/fs"
	"os"
)

// windowsProfileLockHeld reports whether a Chromium profile dir is locked by
// a running browser (its "lockfile" exists). Fails closed: any Stat error
// other than "does not exist" (permission denied, I/O, ...) counts as held,
// so the GC never deletes a profile whose lock state it could not prove
// clear.
func windowsProfileLockHeld(profileDir string) bool {
	_, err := lockfileStat(lockfilePath(profileDir))
	if err == nil {
		return true
	}
	return !errors.Is(err, fs.ErrNotExist)
}

var lockfileStat = os.Stat // test seam
