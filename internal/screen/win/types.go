package win

import "errors"

// ErrUnsupported is returned on platforms other than Windows (stub build).
var ErrUnsupported = errors.New("screen/win: unsupported on this platform")

// Perms mirrors the macOS permission report. Windows has no capture or input
// prompt; both are granted when the process runs in an interactive session.
type Perms struct {
	ScreenCapture bool
	Accessibility bool
}
