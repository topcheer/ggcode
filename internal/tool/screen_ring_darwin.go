//go:build darwin

package tool

import "github.com/topcheer/ggcode/internal/screen/mac"

// nativeScreenRingSource returns the ring's capture backend on macOS: the
// in-process ScreenCaptureKit stream when the executable sits on the boot
// disk (mac.CapturePathSafe), else the capture helper polled at the ring
// rate (v1). Without cgo, Screen Recording, or a usable helper the ring
// stays off and the CLI probes keep working.
func nativeScreenRingSource() *screenRingSource {
	inProcess := inProcessSCK()
	if !inProcess && !helperReady() {
		return nil
	}
	d, ok := nativeMainDisplay()
	if !ok {
		return nil
	}
	if inProcess {
		return &screenRingSource{grabber: &mac.StreamGrabber{HideCursor: true, FPS: screenRingFPS}, display: d}
	}
	return &screenRingSource{grabber: newPollingGrabber(helperRingGrabber{}), display: d}
}
