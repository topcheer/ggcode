//go:build linux

package tool

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"

	"github.com/topcheer/ggcode/internal/image"
)

// Linux capture target: X11 knows the cursor (xdotool getmouselocation) and
// the active window geometry (xdotool getwindowgeometry); Wayland has no
// protocol for either from an external client, so it captures the primary
// display. Display geometry comes from image.ListDisplays (xrandr / wlr-randr).

var xdotoolMouseRe = regexp.MustCompile(`^X:(\d+) Y:(\d+) SCREEN:(\d+)`)
var xdotoolGeomRe = regexp.MustCompile(`(?m)^(X|Y|WIDTH|HEIGHT)=(\d+)`)

func desktopCaptureTarget(ctx context.Context, mode string) (desktopCaptureRect, error) {
	displays, err := image.ListDisplays()
	if err != nil || len(displays) == 0 {
		if err == nil {
			err = errors.New("no displays")
		}
		return desktopCaptureRect{}, fmt.Errorf("list displays: %w", err)
	}
	primary := 0
	for i, d := range displays {
		if d.IsPrimary {
			primary = i
			break
		}
	}
	if isWaylandSession() {
		d := displays[primary]
		return linuxDisplayRect(d, "primary display (Wayland: cursor/window targeting unavailable)"), nil
	}
	if mode == "window" {
		out, err := exec.CommandContext(ctx, "xdotool", "getactivewindow", "getwindowgeometry", "--shell").Output()
		if err == nil {
			if r, ok := parseXdotoolGeometry(string(out)); ok {
				return r, nil
			}
		}
		return desktopCaptureRect{}, fmt.Errorf("active window geometry unavailable (xdotool: %v)", err)
	}
	if mode == "display" {
		return linuxDisplayRect(displays[primary], "primary display"), nil
	}
	out, err := exec.CommandContext(ctx, "xdotool", "getmouselocation").Output()
	if err == nil {
		if m := xdotoolMouseRe.FindStringSubmatch(string(out)); m != nil {
			x, _ := strconv.Atoi(m[1])
			y, _ := strconv.Atoi(m[2])
			for i, d := range displays {
				if x >= d.X && x < d.X+d.Width && y >= d.Y && y < d.Y+d.Height {
					label := "display under cursor"
					if i == primary {
						label = "primary display"
					}
					return linuxDisplayRect(d, label), nil
				}
			}
		}
	}
	return linuxDisplayRect(displays[primary], "primary display"), nil
}

// linuxDisplayRect: X11 reports pixels, Wayland scale-adjusted logical
// units; both are what the screenshot backends capture 1:1.
func linuxDisplayRect(d image.DisplayInfo, label string) desktopCaptureRect {
	return desktopCaptureRect{
		X: d.X, Y: d.Y, W: d.Width, H: d.Height, Kind: "display", Label: label,
		Region:   image.ScreenshotRegion{X: d.X, Y: d.Y, Width: d.Width, Height: d.Height},
		MaxWidth: d.Width,
	}
}

func parseXdotoolGeometry(out string) (desktopCaptureRect, bool) {
	vals := map[string]int{}
	for _, m := range xdotoolGeomRe.FindAllStringSubmatch(out, -1) {
		v, _ := strconv.Atoi(m[2])
		vals[m[1]] = v
	}
	x, y, w, h := vals["X"], vals["Y"], vals["WIDTH"], vals["HEIGHT"]
	if w <= 0 || h <= 0 {
		return desktopCaptureRect{}, false
	}
	r := desktopCaptureRect{
		X: x, Y: y, W: w, H: h, Kind: "window", Label: "active window",
		Region:   image.ScreenshotRegion{X: x, Y: y, Width: w, Height: h},
		MaxWidth: w,
	}
	return r, true
}

func menuItems(ctx context.Context, p desktopParams) (Result, error) {
	return Result{IsError: true, Content: "menu_items is macOS-only for now; use menu_select or click the menu bar with x/y and observe"}, nil
}
