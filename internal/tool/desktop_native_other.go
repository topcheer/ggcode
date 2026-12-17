//go:build !darwin && !windows && !(linux && cgo)

package tool

import (
	"github.com/topcheer/ggcode/internal/screen"
)

// Platforms without an in-process input bridge: every helper reports
// unusable so desktop_native_common.go returns handled=false and the caller
// keeps its own implementation (xdotool, AppleScript, ...).

func nativeInput() screen.InputBackend { return nil }

func nativeMainDisplay() (screen.DisplayGeometry, bool) { return screen.DisplayGeometry{}, false }

func nativeDisplays() ([]screen.DisplayGeometry, bool) { return nil, false }

func nativeKeyComboEvents(parts []string) ([]screen.Event, bool) { return nil, false }
