//go:build !(darwin && cgo)

package mac

import "testing"

// Without the native bridge the two capture-helper switches keep their
// documented answers: BootDiskPath never claims a path is on the boot disk
// (so no helper copy is placed), and GGCODE_SCREEN_SCK=0 still turns
// ScreenCaptureKit off everywhere.
func TestStubBootDiskAndSCKSwitch(t *testing.T) {
	if BootDiskPath("/") || BootDiskPath("/Users/x/Library") {
		t.Fatal("BootDiskPath() = true without the native bridge, want false")
	}
	for _, v := range []string{"0", "false", "off", " OFF "} {
		t.Setenv("GGCODE_SCREEN_SCK", v)
		if !SCKForcedOff() {
			t.Fatalf("SCKForcedOff() with GGCODE_SCREEN_SCK=%q = false, want true", v)
		}
	}
	for _, v := range []string{"", "1", "on", "force"} {
		t.Setenv("GGCODE_SCREEN_SCK", v)
		if SCKForcedOff() {
			t.Fatalf("SCKForcedOff() with GGCODE_SCREEN_SCK=%q = true, want false", v)
		}
	}
	if CapturePathSafe() {
		t.Fatal("CapturePathSafe() = true without the native bridge, want false")
	}
}
