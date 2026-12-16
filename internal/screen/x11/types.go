package x11

import "errors"

// ErrUnsupported is returned without the X11 bridge (non-Linux, CGO_ENABLED=0).
var ErrUnsupported = errors.New("screen/x11: unsupported on this platform")

// ErrNoDisplay is returned when no X server is reachable ($DISPLAY unset or
// refused): a headless or Wayland-only session keeps the CLI paths.
var ErrNoDisplay = errors.New("screen/x11: cannot open the X display")

// Perms mirrors the macOS permission report. X11 has no capture or input
// prompt: both are available once the display opens.
type Perms struct {
	ScreenCapture bool
	Accessibility bool
}
