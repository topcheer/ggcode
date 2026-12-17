//go:build linux && !cgo

package image

// x11Displays is unavailable in a cgo-free build; ListDisplays falls back to
// the xrandr / wlr-randr CLIs.
func x11Displays() ([]DisplayInfo, bool) { return nil, false }
