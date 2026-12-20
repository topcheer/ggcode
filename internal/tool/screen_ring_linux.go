//go:build linux

package tool

import "github.com/topcheer/ggcode/internal/screen/x11"

// nativeScreenRingSource polls the X11 grabber at the ring's frame rate.
// Wayland has no XImage grab (x11.Permissions is false there): no ring.
func nativeScreenRingSource() *screenRingSource {
	if !x11.Permissions().ScreenCapture {
		return nil
	}
	d, ok := nativeMainDisplay()
	if !ok {
		return nil
	}
	return &screenRingSource{grabber: newPollingGrabber(&x11.Grabber{HideCursor: true}), display: d}
}
