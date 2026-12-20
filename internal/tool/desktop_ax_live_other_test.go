//go:build !darwin && !windows && !linux

package tool

// bgLivePermissionOK: no background control on this platform yet, so the live
// tests skip here.
func bgLivePermissionOK() bool { return false }
