//go:build darwin

package tool

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/screen/mac"
)

// An executable outside the boot disk keeps every in-process capture path
// off (mac.CapturePathSafe), so the desktop tools select the screencapture
// CLI fallback without a ScreenCaptureKit call - the ReplayKit proxy that
// leaks on reconnect is never created in a long-lived seat.
func TestNativeCapturePathsOffOutsideBootDisk(t *testing.T) {
	old := capturePathSafeFn
	t.Cleanup(func() { capturePathSafeFn = old })

	capturePathSafeFn = func() bool { return false }
	if nativeCaptureReady() {
		t.Fatal("nativeCaptureReady() = true outside the boot disk, want false")
	}
	if nativeFrameProbeAvailable() {
		t.Fatal("nativeFrameProbeAvailable() = true outside the boot disk, want false")
	}
	if nativeScreenRingSource() != nil {
		t.Fatal("nativeScreenRingSource() returned a stream source outside the boot disk, want nil (CLI probes)")
	}
	img, ok, err := nativeGrabRect(context.Background(), nativeGrabRequest{X: 0, Y: 0, W: 64, H: 64, OutWidth: 32})
	if ok || img != nil || err != nil {
		t.Fatalf("nativeGrabRect outside the boot disk = %v, %v, %v; want the silent CLI fallback (nil, false, nil)", img, ok, err)
	}

	capturePathSafeFn = func() bool { return true }
	if want := mac.Permissions().ScreenCapture; nativeCaptureReady() != want {
		t.Fatalf("nativeCaptureReady() on the boot disk = %v, want the Screen Recording grant (%v)", nativeCaptureReady(), want)
	}
}
