//go:build darwin

package tool

import (
	"context"
	goimage "image"
	"math"
	"os"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// In-process capture for the observation and screenshot pipelines: one
// ScreenCaptureKit grab (~30-60 ms) instead of spawning screencapture
// (~110-160 ms). Every helper reports ok=false when the bridge is unavailable
// (no cgo, no Screen Recording permission) so the caller keeps the CLI path.

// nativeGrabRequest describes an in-process capture: a rectangle in logical
// points plus the pixel width the result should have at most.
type nativeGrabRequest struct {
	X, Y, W, H int // logical points, Quartz global space
	OutWidth   int // max result width in pixels (<= 0: native resolution)
	HideCursor bool
}

// nativeGrabRect captures req by asking ScreenCaptureKit for the display
// downscaled just enough that the cropped result is OutWidth pixels wide.
// SCK downscales in the compositor (~60 ms), so no full-resolution bitmap is
// ever shipped to Go and no CatmullRom resize is needed. ok=false means the
// caller should fall back to the screencapture CLI.
func nativeGrabRect(ctx context.Context, req nativeGrabRequest) (goimage.Image, bool, error) {
	if req.W <= 0 || req.H <= 0 {
		return nil, false, nil
	}
	if !mac.Permissions().ScreenCapture {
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
	g := &mac.Grabber{HideCursor: req.HideCursor}
	full, err := g.Grab(ctx, dim, maxEdge)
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

// nativeObserveCapture is the in-process counterpart of the screencapture CLI
// path in captureDesktopObserve. It returns the finalized shot with the same
// scale conventions (logical points per image/raw pixel); ok=false leaves the
// caller on the CLI.
func nativeObserveCapture(ctx context.Context, target desktopCaptureRect, opts image.ScreenshotOptions, hideCursor bool) (shot ResultImage, imgScale float64, rawPath string, rawScale float64, ok bool) {
	bitmap, okGrab, err := nativeGrabRect(ctx, nativeGrabRequest{
		X: target.X, Y: target.Y, W: target.W, H: target.H,
		OutWidth: opts.MaxWidth, HideCursor: hideCursor,
	})
	if !okGrab {
		if err != nil {
			debug.Log("screen", "native observe capture unavailable: %v", err)
		}
		return ResultImage{}, 0, "", 0, false
	}
	fullW := bitmap.Bounds().Dx()
	img, ferr := image.FinalizeBitmap(bitmap, opts)
	if ferr != nil {
		debug.Log("screen", "native observe finalize failed: %v", ferr)
		if opts.RawOutputPath != "" {
			os.Remove(opts.RawOutputPath)
		}
		return ResultImage{}, 0, "", 0, false
	}
	scale := 1.0
	if img.Width > 0 && target.W > 0 {
		scale = float64(target.W) / float64(img.Width)
	}
	if opts.RawOutputPath != "" && fullW > 0 && target.W > 0 {
		return shotFromImage(img, opts.OutputPath), scale, opts.RawOutputPath, float64(target.W) / float64(fullW), true
	}
	if opts.RawOutputPath != "" {
		os.Remove(opts.RawOutputPath)
	}
	return shotFromImage(img, opts.OutputPath), scale, "", 0, true
}

// screenshotOutWidth mirrors FinalizeBitmap's default cap (1920 when the
// caller did not set max_width) so the SCK request is sized right.
func screenshotOutWidth(opts image.ScreenshotOptions) int {
	if opts.MaxWidth > 0 {
		return opts.MaxWidth
	}
	return 1920
}

// nativeScreenshotCapture serves the screenshot tool's capture action through
// the same in-process grab. Window lookups and delays keep the CLI path.
func nativeScreenshotCapture(params screenshotParams, opts image.ScreenshotOptions) (image.ScreenshotResult, bool) {
	if params.Window != "" || params.DelayMs > 0 || params.Display > 1 {
		return image.ScreenshotResult{}, false
	}
	if !mac.Permissions().ScreenCapture {
		return image.ScreenshotResult{}, false
	}
	d, err := mac.MainDisplay()
	if err != nil {
		return image.ScreenshotResult{}, false
	}
	x, y := int(d.X), int(d.Y)
	w, h := int(math.Ceil(d.WidthPt)), int(math.Ceil(d.HeightPt))
	if opts.Region != nil {
		x, y, w, h = opts.Region.X, opts.Region.Y, opts.Region.Width, opts.Region.Height
	}
	bitmap, okGrab, gerr := nativeGrabRect(context.Background(), nativeGrabRequest{
		X: x, Y: y, W: w, H: h, OutWidth: screenshotOutWidth(opts), HideCursor: !opts.Cursor,
	})
	if !okGrab {
		if gerr != nil {
			debug.Log("screen", "native screenshot unavailable: %v", gerr)
		}
		return image.ScreenshotResult{}, false
	}
	img, ferr := image.FinalizeBitmap(bitmap, opts)
	if ferr != nil {
		if opts.RawOutputPath != "" {
			os.Remove(opts.RawOutputPath)
		}
		debug.Log("screen", "native screenshot finalize failed: %v", ferr)
		return image.ScreenshotResult{}, false
	}
	res := image.ScreenshotResult{Image: img}
	if opts.OutputPath != "" {
		res.SavedPath = opts.OutputPath
	}
	return res, true
}

// nativeFrameThumb grabs the main display scaled to width pixels and returns
// its screen-package thumbnail plus the display's logical size. Used by the
// screenshot tool's change watching and the watch wait loop.
func nativeFrameThumb(ctx context.Context, width int) (thumb []uint8, w, h int, ok bool) {
	d, err := mac.MainDisplay()
	if err != nil {
		return nil, 0, 0, false
	}
	lw, lh := int(math.Round(d.WidthPt)), int(math.Round(d.HeightPt))
	img, okGrab, gerr := nativeGrabRect(ctx, nativeGrabRequest{
		X: int(d.X), Y: int(d.Y), W: lw, H: lh, OutWidth: width, HideCursor: true,
	})
	if !okGrab {
		if gerr != nil {
			debug.Log("screen", "native thumb probe failed: %v", gerr)
		}
		return nil, 0, 0, false
	}
	return screen.Thumbnail(img), lw, lh, true
}

// nativeFrameProbeAvailable reports whether the stable-settle probe can poll
// in-process instead of spawning screencapture per frame.
func nativeFrameProbeAvailable() bool {
	return mac.Permissions().ScreenCapture
}

// nativeFrameSignature captures the main display downscaled to 256 px and
// reduces it to the same 64x36 grey grid as the CLI probe. Grabbing the whole
// display (not just a band) detects activity anywhere on screen.
func nativeFrameSignature(ctx context.Context) ([]byte, bool) {
	d, err := mac.MainDisplay()
	if err != nil {
		return nil, false
	}
	g := &mac.Grabber{HideCursor: true}
	img, err := g.Grab(ctx, d, desktopStableGridW*4)
	if err != nil {
		debug.Log("screen", "native frame probe failed: %v", err)
		return nil, false
	}
	sig := greyGridOf(img)
	return sig, sig != nil
}
