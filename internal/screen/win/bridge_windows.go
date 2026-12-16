//go:build windows

package win

import (
	"errors"
	"syscall"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

var kernel32 = syscall.NewLazyDLL("kernel32.dll")

// GetSystemMetrics indices.
const (
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
	uoiName           = 2
)

// Permissions reports the capabilities available to this process.
func Permissions() Perms {
	ok := Interactive()
	return Perms{ScreenCapture: ok, Accessibility: ok}
}

// Interactive reports whether the process runs in the interactive window
// station (WinSta0): the only place with a desktop to capture or type into.
// WinRM, service and SSH sessions run in their own station and return false,
// so callers keep their legacy paths instead of posting into the void.
func Interactive() bool {
	station, _, _ := procGetProcessWStation.Call()
	if station == 0 {
		return false
	}
	buf := make([]uint16, 64)
	var needed uint32
	ok, _, _ := procGetUserObjectInfo.Call(station, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return false
	}
	name := syscall.UTF16ToString(buf)
	return name == "WinSta0"
}

// Displays returns the active monitors in virtual-screen pixels (origin of
// the main monitor at 0,0, Y down). Scale is always 1: a DPI-unaware Go
// process sees the virtualized desktop, and capture and input share that
// space, so no conversion is needed.
func Displays() ([]screen.DisplayGeometry, error) {
	var out []screen.DisplayGeometry
	cb := syscall.NewCallback(func(hMonitor, _, _ uintptr, _ uintptr) uintptr {
		var mi monitorInfo
		mi.Size = monitorInfoSize
		if ok, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			out = append(out, screen.DisplayGeometry{
				ID:       uint32(len(out) + 1),
				X:        float64(mi.Monitor.Left),
				Y:        float64(mi.Monitor.Top),
				WidthPt:  float64(mi.Monitor.Right - mi.Monitor.Left),
				HeightPt: float64(mi.Monitor.Bottom - mi.Monitor.Top),
				Scale:    1,
			})
		}
		return 1 // continue
	})
	ok, _, err := procEnumDisplayMonitors.Call(0, 0, cb, 0)
	if ok == 0 {
		return nil, errors.New("screen/win: EnumDisplayMonitors failed: " + err.Error())
	}
	if len(out) == 0 {
		return nil, errors.New("screen/win: no active display")
	}
	return out, nil
}

// MainDisplay returns the primary display geometry (the monitor at the
// virtual-screen origin), falling back to the first monitor.
func MainDisplay() (screen.DisplayGeometry, error) {
	list, err := Displays()
	if err != nil {
		return screen.DisplayGeometry{}, err
	}
	for _, d := range list {
		if d.X == 0 && d.Y == 0 {
			return d, nil
		}
	}
	return list[0], nil
}

// VirtualScreen returns the bounding box of the whole virtual screen in
// pixels: origin and size (the origin is negative when a monitor sits left
// of or above the primary one).
func VirtualScreen() (x, y, w, h int) {
	x, _ = metric(smXVirtualScreen)
	y, _ = metric(smYVirtualScreen)
	w, _ = metric(smCXVirtualScreen)
	h, _ = metric(smCYVirtualScreen)
	return
}

func metric(idx int) (int, error) {
	v, _, err := procGetSystemMetrics.Call(uintptr(idx))
	if int32(v) == 0 {
		return 0, errors.New("screen/win: GetSystemMetrics failed: " + err.Error())
	}
	return int(int32(v)), nil
}
