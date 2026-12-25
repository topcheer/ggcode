//go:build darwin

package tool

import "github.com/topcheer/ggcode/internal/screen/mac"

// nativeScreenRingSource returns the ScreenCaptureKit stream as the ring
// backend. Without cgo the mac stub reports no Screen Recording permission,
// and for an executable outside the boot disk the native path stays off
// (mac.CapturePathSafe), so the ring stays off and the CLI probes keep
// working.
func nativeScreenRingSource() *screenRingSource {
	if !capturePathSafeFn() || !mac.Permissions().ScreenCapture {
		return nil
	}
	d, ok := nativeMainDisplay()
	if !ok {
		return nil
	}
	return &screenRingSource{grabber: &mac.StreamGrabber{HideCursor: true, FPS: screenRingFPS}, display: d}
}
