//go:build !darwin && !windows && !(linux && cgo)

package tool

import (
	"context"
	goimage "image"
)

// Platforms without an in-process capture bridge: nativeGrabRect reports
// unavailable, which makes every shared helper in
// desktop_native_capture_common.go return ok=false so the observation,
// screenshot and settle paths keep their CLI implementations.

func nativeCaptureReady() bool { return false }

func nativeGrabRect(ctx context.Context, req nativeGrabRequest) (goimage.Image, bool, error) {
	return nil, false, nil
}
