//go:build linux && cgo

package tool

import (
	"context"
	goimage "image"

	"github.com/topcheer/ggcode/internal/screen/x11"
)

// In-process capture on X11 Linux: one XGetImage of the screen (~15-40 ms at
// 1080p) instead of spawning a capture CLI per frame. X11 never draws the
// pointer into XGetImage, so HideCursor is implicitly honoured.

func nativeCaptureReady() bool { return x11.Permissions().ScreenCapture }

func nativeGrabRect(ctx context.Context, req nativeGrabRequest) (goimage.Image, bool, error) {
	if !nativeCaptureReady() {
		return nil, false, nil
	}
	disps, err := x11.Displays()
	if err != nil || len(disps) == 0 {
		return nil, false, err
	}
	return nativeGrabUnit(ctx, &x11.Grabber{HideCursor: req.HideCursor}, disps, req)
}
