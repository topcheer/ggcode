//go:build windows

package tool

import (
	"context"
	"errors"

	"github.com/topcheer/ggcode/internal/image"
)

// UI-tree actions are pending UI Automation on Windows; observations carry
// the screenshot only.
func desktopFrontmostElements(ctx context.Context, maxDepth int) (desktopFrontmostInfo, error) {
	return desktopFrontmostInfo{}, errors.New("element list is not available on Windows yet (UI Automation pending); use x/y with the screenshot")
}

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
	return 0, 0, 0, errors.New("no displays")
}

func desktopObserveDisplayIndex() int { return 0 }

func desktopSelectAllCombo() string { return "ctrl+a" }
