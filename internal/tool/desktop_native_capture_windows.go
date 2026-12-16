//go:build windows

package tool

import (
	"context"
	goimage "image"

	"github.com/topcheer/ggcode/internal/screen/win"
)

// In-process capture on Windows: one GDI BitBlt of the display holding the
// rectangle (~10-30 ms at 1080p) downscaled so the crop is at most OutWidth
// pixels wide, instead of spawning PowerShell per frame. GDI never draws the
// pointer, so HideCursor is implicitly honoured. A service session (WinRM,
// SSH, task scheduler without the interactive flag) has no desktop:
// nativeCaptureReady is false there and the CLI path stays in charge.

func nativeCaptureReady() bool { return win.Interactive() }

func nativeGrabRect(ctx context.Context, req nativeGrabRequest) (goimage.Image, bool, error) {
	if !win.Interactive() {
		return nil, false, nil
	}
	disps, err := win.Displays()
	if err != nil || len(disps) == 0 {
		return nil, false, err
	}
	return nativeGrabUnit(ctx, &win.Grabber{HideCursor: req.HideCursor}, disps, req)
}
