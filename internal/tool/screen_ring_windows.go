//go:build windows

package tool

import "github.com/topcheer/ggcode/internal/screen/win"

// nativeScreenRingSource polls the GDI grabber at the ring's frame rate
// (BitBlt has no push mode). A service session has no desktop: no ring.
func nativeScreenRingSource() *screenRingSource {
	if !win.Interactive() {
		return nil
	}
	d, ok := nativeMainDisplay()
	if !ok {
		return nil
	}
	return &screenRingSource{grabber: newPollingGrabber(&win.Grabber{HideCursor: true}), display: d}
}
