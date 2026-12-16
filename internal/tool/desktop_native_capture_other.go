//go:build !darwin

package tool

import (
	"context"

	"github.com/topcheer/ggcode/internal/image"
)

// Non-darwin builds have no in-process capture bridge: every helper reports
// unavailable so the observation, screenshot and settle paths keep their
// existing CLI implementations.

func nativeObserveCapture(ctx context.Context, target desktopCaptureRect, opts image.ScreenshotOptions, hideCursor bool) (shot ResultImage, imgScale float64, rawPath string, rawScale float64, ok bool) {
	return ResultImage{}, 0, "", 0, false
}

func nativeScreenshotCapture(params screenshotParams, opts image.ScreenshotOptions) (image.ScreenshotResult, bool) {
	return image.ScreenshotResult{}, false
}

func nativeFrameProbeAvailable() bool { return false }

func nativeFrameSignature(ctx context.Context) ([]byte, bool) { return nil, false }

func nativeFrameThumb(ctx context.Context, width int) (thumb []uint8, w, h int, ok bool) {
	return nil, 0, 0, false
}
