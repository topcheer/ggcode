//go:build darwin

package tool

import (
	"context"
	goimage "image"
	"math"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// In-process capture for the observation and screenshot pipelines: one
// ScreenCaptureKit grab (~30-60 ms) instead of spawning screencapture
// (~110-160 ms). The platform-independent halves live in
// desktop_native_capture_common.go; ok=false from here keeps the caller on
// the CLI path (no cgo, no Screen Recording permission).

// nativeCaptureReady reports whether a fast capture path can run: in-process
// when the executable sits on the boot disk (mac.CapturePathSafe - once
// used, ScreenCaptureKit's ReplayKit proxy lives for the rest of the process
// and leaks on every reconnect attempt after replayd restarts), else through
// the recyclable capture helper (desktop_capture_helper_darwin.go). Off both,
// the callers keep the screencapture CLI fallback.
func nativeCaptureReady() bool { return inProcessSCK() || helperReady() }

// capturePathSafeFn is mac.CapturePathSafe behind a seam the darwin pin swaps.
var capturePathSafeFn = mac.CapturePathSafe

// nativeGrabRect captures req by asking ScreenCaptureKit for the display
// downscaled just enough that the cropped result is OutWidth pixels wide.
// SCK downscales in the compositor (~60 ms), so no full-resolution bitmap is
// ever shipped to Go and no CatmullRom resize is needed. ok=false means the
// caller should fall back to the screencapture CLI.
func nativeGrabRect(ctx context.Context, req nativeGrabRequest) (goimage.Image, bool, error) {
	if req.W <= 0 || req.H <= 0 {
		return nil, false, nil
	}
	if !nativeCaptureReady() {
		return nil, false, nil
	}
	disps, err := mac.Displays()
	if err != nil || len(disps) == 0 {
		return nil, false, err
	}
	cx, cy := float64(req.X)+float64(req.W)/2, float64(req.Y)+float64(req.H)/2
	dim, found := screen.DisplayGeometry{}, false
	for _, d := range disps {
		if cx >= d.X && cx < d.X+d.WidthPt && cy >= d.Y && cy < d.Y+d.HeightPt {
			dim, found = d, true
			break
		}
	}
	if !found {
		return nil, false, nil
	}
	scale := dim.Scale
	if scale <= 0 {
		scale = 1
	}
	// Native pixel size of the display and of the crop; the SCK request is
	// sized so the grab comes back at most OutWidth pixels wide across the
	// crop. gg_fit applies max_edge to the LONGEST edge, so scale the longer
	// display edge by the same factor as the crop width.
	dispW, dispH := dim.WidthPt*scale, dim.HeightPt*scale
	cropPxW := float64(req.W) * scale
	maxEdge := 0
	if req.OutWidth > 0 && float64(req.OutWidth) < cropPxW {
		down := float64(req.OutWidth) / cropPxW
		maxEdge = int(math.Ceil(math.Max(dispW, dispH) * down))
		if maxEdge < req.OutWidth {
			maxEdge = req.OutWidth
		}
	}
	var full goimage.Image
	if inProcessSCK() {
		g := &mac.Grabber{HideCursor: req.HideCursor}
		full, err = g.Grab(ctx, dim, maxEdge)
	} else if helperReady() {
		// Outside the boot disk the seat does not capture itself: the helper
		// does, and its frame takes the same crop below.
		full, err = helperGrab(ctx, dim, maxEdge, req.HideCursor)
	}
	if full == nil && err == nil {
		return nil, false, nil
	}
	if err != nil {
		debug.Log("screen", "native capture failed: %v", err)
		return nil, false, err
	}
	out, ok := cropDisplayRectMax(full, dim, req.X, req.Y, req.W, req.H, req.OutWidth)
	if !ok {
		return nil, false, nil
	}
	return out, true, nil
}
