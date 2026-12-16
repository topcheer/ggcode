package tool

// "stable" settle mode: instead of a fixed settle_ms, poll small
// screenshots until two consecutive frames match, so slow apps get the time
// they need and fast ones are not waited for.

import (
	"bytes"
	"context"
	goimage "image"
	_ "image/jpeg" // decode jpeg captures
	_ "image/png"  // decode png captures (backends without jpeg)
	"time"

	"github.com/topcheer/ggcode/internal/image"
)

const (
	desktopStableMinWait = 1500 * time.Millisecond
	desktopStablePoll    = 200 * time.Millisecond
	// Frames are compared on a coarse grey grid so a blinking caret or a
	// clock digit does not count as "still changing".
	desktopStableGridW     = 64
	desktopStableGridH     = 36
	desktopStableTolerance = 3.0 // mean |diff| per grid cell (0-255)
	// The native probe grabs the display in-process, so it polls far faster
	// than the screencapture CLI and catches short UI transitions.
	desktopStableNativePoll = 60 * time.Millisecond
)

// desktopStableProbe is one frame-signature source. A wait uses a single
// probe for its whole run: the native probe covers the whole display and the
// CLI probe a central band, so their grids are not comparable.
type desktopStableProbe struct {
	name string
	poll time.Duration
	grab func(context.Context) []byte
}

func desktopStableProbeFor() desktopStableProbe {
	if nativeFrameProbeAvailable() {
		return desktopStableProbe{name: "native", poll: desktopStableNativePoll, grab: func(ctx context.Context) []byte {
			sig, ok := nativeFrameSignature(ctx)
			if !ok {
				return nil
			}
			return sig
		}}
	}
	return desktopStableProbe{name: "cli", poll: desktopStablePoll, grab: func(context.Context) []byte { return desktopFrameSignature() }}
}

// waitDesktopStable blocks until two consecutive frames match or maxWait
// elapses. Returns true when the screen became stable.
func waitDesktopStable(ctx context.Context, maxWait time.Duration) bool {
	if maxWait <= 0 {
		return false
	}
	start := time.Now()
	probe := desktopStableProbeFor()
	prev := probe.grab(ctx)
	select {
	case <-ctx.Done():
		return false
	case <-time.After(probe.poll):
	}
	for {
		cur := probe.grab(ctx)
		if prev != nil && cur != nil && framesClose(prev, cur) {
			return true
		}
		prev = cur
		if time.Since(start) >= maxWait {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(probe.poll):
		}
	}
}

// desktopFrameSignature captures a small central band of the primary
// display (a full 4K capture would cost seconds per poll) as a tiny JPEG
// and reduces it to a grey grid.
func desktopFrameSignature() []byte {
	opts := image.ScreenshotOptions{
		Format: "jpeg", Quality: 40, MaxWidth: desktopStableGridW * 4, Display: desktopObserveDisplayIndex(),
	}
	if w, h, _, err := desktopPrimaryLogicalSize(context.Background()); err == nil && w > 0 && h > 0 {
		rw, rh := w/3, h/3
		opts.Region = &image.ScreenshotRegion{X: (w - rw) / 2, Y: (h - rh) / 2, Width: rw, Height: rh}
	}
	res, err := image.CaptureScreen(opts)
	if err != nil {
		return nil
	}
	return greyGrid(res.Image.Data)
}

func greyGrid(data []byte) []byte {
	img, _, err := goimage.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return greyGridOf(img)
}

// greyGridOf reduces any decoded frame to the 64x36 grey grid the stable
// settle compares.
func greyGridOf(img goimage.Image) []byte {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil
	}
	out := make([]byte, desktopStableGridW*desktopStableGridH)
	for gy := 0; gy < desktopStableGridH; gy++ {
		for gx := 0; gx < desktopStableGridW; gx++ {
			x := b.Min.X + (2*gx+1)*b.Dx()/(2*desktopStableGridW)
			y := b.Min.Y + (2*gy+1)*b.Dy()/(2*desktopStableGridH)
			r, g, bb, _ := img.At(x, y).RGBA()
			out[gy*desktopStableGridW+gx] = byte((r + g + bb) / (3 * 257))
		}
	}
	return out
}

func framesClose(a, b []byte) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	var sum float64
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		sum += float64(d)
	}
	return sum/float64(len(a)) <= desktopStableTolerance
}
