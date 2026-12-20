//go:build windows

package tool

import (
	"context"
	"fmt"

	"github.com/topcheer/ggcode/internal/image"
)

// The element walk (frontmost or by pid) lives in desktop_ax_windows.go: one
// PowerShell + UI Automation walk that keeps every element's RuntimeId so
// background mode can act on it. Bounds: desktopUIAMaxNodes elements, 18+
// levels, 8 s - UIA crosses a process boundary per element, so a large window
// is cut off rather than hang.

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

func desktopObserveDisplayIndex() int { return 0 }

func desktopSelectAllCombo() string { return "ctrl+a" }
