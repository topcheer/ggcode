//go:build !windows

package tool

func windowsProfileLockHeld(profileDir string) bool {
	return false
}
