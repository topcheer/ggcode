//go:build linux

package tool

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/image"
)

// desktopFrontmostElements reuses the AT-SPI probe behind snapshot_ui. The
// walk has no time budget on this platform; the depth cap is the only bound.
func desktopFrontmostElements(ctx context.Context, maxDepth int) (desktopFrontmostInfo, error) {
	els, err := atspiRun(ctx, maxDepth)
	if err != nil {
		return desktopFrontmostInfo{}, err
	}
	out := make([]desktopElement, 0, len(els))
	for _, e := range els {
		out = append(out, desktopElement{
			Role:        e.Role,
			Label:       e.Name,
			X:           float64(e.X),
			Y:           float64(e.Y),
			W:           float64(e.W),
			H:           float64(e.H),
			Interactive: linuxInteractiveRole(e.Role),
		})
	}
	return desktopFrontmostInfo{Elements: out}, nil
}

func linuxInteractiveRole(role string) bool {
	r := strings.ToLower(role)
	// A static text leaf (a counter's value) is readable, not clickable.
	if r == "text" || r == "label" {
		return false
	}
	switch {
	case strings.Contains(r, "button"), strings.Contains(r, "check"), strings.Contains(r, "radio"),
		strings.Contains(r, "text"), strings.Contains(r, "entry"), strings.Contains(r, "menu item"),
		strings.Contains(r, "combo"), strings.Contains(r, "link"), strings.Contains(r, "tab"),
		strings.Contains(r, "toggle"), strings.Contains(r, "slider"), strings.Contains(r, "spin"):
		return true
	}
	return false
}

// desktopPrimaryLogicalSize: image.ListDisplays reports logical sizes on
// Wayland (scale-adjusted) and 1:1 pixels on X11; the primary is marked
// IsPrimary, else the first.
func desktopPrimaryLogicalSize(ctx context.Context) (int, int, float64, error) {
	displays, err := image.ListDisplays()
	if err != nil {
		return 0, 0, 0, err
	}
	for _, d := range displays {
		if d.IsPrimary {
			return d.Width, d.Height, 0, nil
		}
	}
	if len(displays) > 0 {
		return displays[0].Width, displays[0].Height, 0, nil
	}
	return 0, 0, 0, fmt.Errorf("no displays")
}

// gnome-screenshot cannot select a display by index; 0 = default capture.
func desktopObserveDisplayIndex() int { return 0 }

func desktopSelectAllCombo() string { return "ctrl+a" }
