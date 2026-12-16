//go:build darwin && cgo

package mac

import (
	"context"
	"image"

	"github.com/topcheer/ggcode/internal/screen"
)

// Grabber captures one display for the screen.Capturer loop through
// ScreenCaptureKit one-shot capture (GPU downscale, cursor included).
// CGDisplayCreateImage is obsoleted in the macOS 15 SDK, so callers fall back
// to the screencapture CLI when SCK is unavailable (macOS < 14).
type Grabber struct {
	// Backend forces a capture API; only ""/"auto"/"sck" are supported.
	Backend string
	// HideCursor excludes the pointer from the capture. ScreenCaptureKit
	// draws it by default, matching screencapture -C.
	HideCursor bool
}

// Name implements screen.Grabber.
func (g *Grabber) Name() string {
	if g.Backend == "cg" {
		return "mac-unsupported"
	}
	return "mac-sck"
}

// Grab implements screen.Grabber.
func (g *Grabber) Grab(ctx context.Context, d screen.DisplayGeometry, maxEdge int) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pix, w, h, stride, err := captureRaw(d.ID, maxEdge, !g.HideCursor, g.Backend)
	if err != nil {
		return nil, err
	}
	// The bridge returns RGBA with alpha 255, which is exactly image.NRGBA's
	// layout; the encoder and luma sampler read it without a conversion.
	return &image.NRGBA{Pix: pix, Stride: stride, Rect: image.Rect(0, 0, w, h)}, nil
}
