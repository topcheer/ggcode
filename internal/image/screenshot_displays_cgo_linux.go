//go:build linux && cgo

package image

import (
	"strconv"

	"github.com/topcheer/ggcode/internal/screen/x11"
)

// x11Displays lists the Xinerama monitors through the in-process X11 backend
// (the same enumeration the in-process capture uses, so `display: N` indices
// agree). It works without the xrandr binary and on layouts without RandR
// (dual-head Xinerama). ok=false when no X display is reachable.
func x11Displays() ([]DisplayInfo, bool) {
	list, err := x11.Displays()
	if err != nil || len(list) == 0 {
		return nil, false
	}
	out := make([]DisplayInfo, 0, len(list))
	for i, d := range list {
		out = append(out, DisplayInfo{
			Index: i + 1, IsPrimary: i == 0, Name: "xinerama-" + strconv.Itoa(i+1),
			X: int(d.X), Y: int(d.Y), Width: int(d.WidthPt), Height: int(d.HeightPt),
		})
	}
	return out, true
}
