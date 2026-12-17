package tool

import (
	"context"
	goimage "image"
	"math"
	"os"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/screen"
)

// Platform-independent halves of the in-process capture path. Each helper
// is built on nativeGrabRect / nativeCaptureReady / nativeMainDisplay, which
// every platform provides (a stub returns ok=false so the caller keeps its
// CLI implementation).

// nativeGrabRequest describes an in-process capture: a rectangle in logical
// points plus the pixel width the result should have at most.
type nativeGrabRequest struct {
	X, Y, W, H int // logical points, screen space
	OutWidth   int // max result width in pixels (<= 0: native resolution)
	HideCursor bool
}

// nativeGrabUnit grabs req through g on a platform where points are pixels
// (Windows GDI, Linux X11): the display holding the rectangle is grabbed at
// the resolution the crop needs, then cropped. ok=false when no display
// holds the rectangle.
func nativeGrabUnit(ctx context.Context, g screen.Grabber, disps []screen.DisplayGeometry, req nativeGrabRequest) (goimage.Image, bool, error) {
	if req.W <= 0 || req.H <= 0 {
		return nil, false, nil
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
	maxEdge := 0
	if req.OutWidth > 0 && req.OutWidth < req.W {
		down := float64(req.OutWidth) / float64(req.W)
		maxEdge = int(float64(max(dim.WidthPt, dim.HeightPt))*down + 0.5)
		if maxEdge < req.OutWidth {
			maxEdge = req.OutWidth
		}
	}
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
// caller did not set max_width) so the grab is sized right.
func screenshotOutWidth(opts image.ScreenshotOptions) int {
	if opts.MaxWidth > 0 {
		return opts.MaxWidth
	}
	return 1920
}

// nativeDisplayAt resolves the user-facing 1-based display index (0 = the
// main display) against the platform list, the same list nativeGrabRect
// grabs from. ok=false leaves `display: N` on the CLI path.
func nativeDisplayAt(n int) (screen.DisplayGeometry, bool) {
	if n <= 0 {
		return nativeMainDisplay()
	}
	list, ok := nativeDisplays()
	if !ok || n > len(list) {
		return screen.DisplayGeometry{}, false
	}
	d := list[n-1]
	if d.WidthPt <= 0 || d.HeightPt <= 0 {
		return screen.DisplayGeometry{}, false
	}
	return d, true
}

// nativeScreenshotCapture serves the screenshot tool's capture action through
// the same in-process grab. Window lookups and delays keep the CLI path.
func nativeScreenshotCapture(params screenshotParams, opts image.ScreenshotOptions) (image.ScreenshotResult, bool) {
	if params.Window != "" || params.DelayMs > 0 {
		return image.ScreenshotResult{}, false
	}
	if !nativeCaptureReady() {
		return image.ScreenshotResult{}, false
	}
	d, ok := nativeDisplayAt(params.Display)
	if !ok {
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
	d, ok := nativeMainDisplay()
	if !ok {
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
// in-process instead of spawning a capture CLI per frame.
func nativeFrameProbeAvailable() bool {
	return nativeCaptureReady()
}

// nativeFrameSignature captures the main display downscaled to 1024 px and
// reduces it to the same 64x36 grey grid as the CLI probe. Grabbing the whole
// display (not just a band) detects activity anywhere on screen.
func nativeFrameSignature(ctx context.Context) ([]byte, bool) {
	d, ok := nativeMainDisplay()
	if !ok {
		return nil, false
	}
	lw, lh := int(math.Round(d.WidthPt)), int(math.Round(d.HeightPt))
	img, okGrab, gerr := nativeGrabRect(ctx, nativeGrabRequest{
		X: int(d.X), Y: int(d.Y), W: lw, H: lh, OutWidth: desktopStableGridW * 4, HideCursor: true,
	})
	if !okGrab {
		if gerr != nil {
			debug.Log("screen", "native frame probe failed: %v", gerr)
		}
		return nil, false
	}
	sig := greyGridOf(img)
	return sig, sig != nil
}
