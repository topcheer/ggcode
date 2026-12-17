//go:build !darwin || !cgo

package main

import "time"

// axProbe: no native accessibility walk outside darwin+cgo.
func axProbe() string { return "(no native walk on this platform)\n" }

// waitForContent: nothing to poll for without the native walk.
func waitForContent(time.Duration) bool { return true }
