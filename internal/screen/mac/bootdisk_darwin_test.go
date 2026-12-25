//go:build darwin && cgo

package mac

import "testing"

// GGCODE_SCREEN_SCK=0 turns ScreenCaptureKit off everywhere: the in-process
// gate and the capture helper both read SCKForcedOff. The values match the
// documented set (case-insensitive, surrounding spaces ignored).
func TestSCKForcedOffReadsTheEnv(t *testing.T) {
	for _, v := range []string{"0", "false", "off", " OFF "} {
		t.Setenv("GGCODE_SCREEN_SCK", v)
		if !SCKForcedOff() {
			t.Fatalf("SCKForcedOff() with GGCODE_SCREEN_SCK=%q = false, want true", v)
		}
	}
	for _, v := range []string{"", "1", "true", "on", "force"} {
		t.Setenv("GGCODE_SCREEN_SCK", v)
		if SCKForcedOff() {
			t.Fatalf("SCKForcedOff() with GGCODE_SCREEN_SCK=%q = true, want false", v)
		}
	}
}

// BootDiskPath is the capture helper's placement rule: the boot disk's own
// directories qualify, a path that does not exist does not.
func TestBootDiskPathNamesTheBootDisk(t *testing.T) {
	if !BootDiskPath("/") {
		t.Fatal(`BootDiskPath("/") = false, want true`)
	}
	if BootDiskPath("/nonexistent/zz/ggcode") {
		t.Fatal(`BootDiskPath("/nonexistent/zz/ggcode") = true, want false`)
	}
}
