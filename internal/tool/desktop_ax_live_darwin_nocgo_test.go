//go:build darwin && !cgo

package tool

// bgLivePermissionOK: the accessibility bridge (internal/screen/mac) is cgo
// only, so a CGO_ENABLED=0 build of the package - what scripts/dev/verify-ci.sh
// vets and tests with - has no background desktop control on macOS and the live
// tests skip. The cgo build carries the real permission check
// (desktop_ax_live_test.go); the generic fallback excludes darwin.
func bgLivePermissionOK() bool { return false }
