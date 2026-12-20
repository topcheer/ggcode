//go:build !darwin && !windows && !linux

package tool

// nativeScreenRingSource: no in-process capture on this platform, so no
// ring; the probe paths stay in charge.
func nativeScreenRingSource() *screenRingSource { return nil }
