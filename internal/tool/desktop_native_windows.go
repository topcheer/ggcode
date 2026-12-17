//go:build windows

package tool

import (
	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/win"
)

// Native desktop backend on Windows (internal/screen/win, Win32 through
// syscall, no cgo). Input needs the interactive window station: a WinRM or
// service session has no desktop to type into, so nativeInput reports nil
// there and the legacy PowerShell/SendInput helpers keep control.

// nativeInput returns the in-process SendInput backend when usable.
func nativeInput() screen.InputBackend {
	if !win.Interactive() {
		return nil
	}
	return win.NewInput()
}

// nativeMainDisplay returns the primary display geometry.
func nativeMainDisplay() (screen.DisplayGeometry, bool) {
	d, err := win.MainDisplay()
	if err != nil || d.WidthPt <= 0 || d.HeightPt <= 0 {
		return screen.DisplayGeometry{}, false
	}
	return d, true
}

// nativeDisplays lists the monitors (EnumDisplayMonitors).
func nativeDisplays() ([]screen.DisplayGeometry, bool) {
	list, err := win.Displays()
	if err != nil {
		return nil, false
	}
	return list, true
}

// nativeKeyComboEvents plans a key chord in-process when every key name is
// known to the Windows virtual-key table. ok=false keeps the legacy path and
// its "unknown key on Windows" error.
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
		if _, ok := win.VKCode(k); !ok {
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
