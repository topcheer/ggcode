//go:build linux && cgo

package tool

import (
	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/x11"
)

// Native desktop backend on X11 Linux (internal/screen/x11, cgo Xlib +
// XTEST). Without a reachable $DISPLAY (headless, Wayland-only session) or
// without cgo every helper reports unavailable and the xdotool/CLI paths stay
// in charge.

func nativeInput() screen.InputBackend {
	if !x11.Permissions().Accessibility {
		return nil
	}
	return x11.NewInput()
}

// nativeMainDisplay returns the monitor under the pointer.
func nativeMainDisplay() (screen.DisplayGeometry, bool) {
	d, err := x11.MainDisplay()
	if err != nil || d.WidthPt <= 0 || d.HeightPt <= 0 {
		return screen.DisplayGeometry{}, false
	}
	return d, true
}

// nativeDisplays lists the Xinerama monitors.
func nativeDisplays() ([]screen.DisplayGeometry, bool) {
	list, err := x11.Displays()
	if err != nil {
		return nil, false
	}
	return list, true
}

// nativeKeyComboEvents plans a key chord in-process when every key name maps
// to an X keysym. ok=false keeps the legacy xdotool path and its messages.
func nativeKeyComboEvents(parts []string) ([]screen.Event, bool) {
	if len(parts) == 0 {
		return nil, false
	}
	keys := make([]string, 0, len(parts))
	for _, p := range parts {
		k := screen.NormalizeKey(p)
		if k == "" {
			return nil, false
		}
		if _, ok := x11.KeysymName(k); !ok {
			return nil, false
		}
		keys = append(keys, k)
	}
	evs, err := screen.PlanEvents(screen.Command{Verb: "press", Keys: keys}, nil, &screen.HeldState{})
	if err != nil {
		return nil, false
	}
	return evs, true
}
