//go:build darwin

package tool

import (
	"context"
	"errors"
	goimage "image"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
	"github.com/topcheer/ggcode/internal/screencap"
)

// Capture-helper routing. When the executable sits outside the boot disk the
// seat keeps ScreenCaptureKit out of its own process (mac.CapturePathSafe,
// #6316: the ReplayKit proxy leaks on every reconnect once replayd cannot
// read the executable) and asks the recyclable helper copy instead
// (internal/screencap): the same binary on the boot disk, serving frames
// over stdin/stdout and exiting on its own budgets. Only when the helper is
// unavailable too does the screencapture CLI take over. Inside the seat the
// helper frames are indistinguishable from in-process ones (RGBA8, alpha
// 255), so the crop and ring code below is shared.

// helperCaller is the piece of *screencap.Client the routing uses; tests
// install fakes or nil (helper disabled).
type helperCaller interface {
	Available() bool
	Call(*screencap.Request) (*screencap.Response, []byte, error)
}

// helperClientFn returns the process-wide helper client; nil disables it.
var helperClientFn = func() helperCaller { return screencap.Default() }

// helperCallTimeout bounds a helper grab (the first SCK frame of a fresh
// helper needs ~1-2 s).
const helperCallTimeoutMs = 15000

var (
	helperOnce sync.Once
	helperOK   bool
	helperWhy  string
)

// helperReady reports, once per process, whether the capture helper can
// serve frames: its copy ensured on the boot disk, spawnable, and holding
// the Screen Recording grant. GGCODE_SCREEN_SCK=0 disables it like in-process
// ScreenCaptureKit. A helper that dies later is respawned by the client; a
// helper that cannot start at all keeps the process on the CLI path.
func helperReady() bool {
	helperOnce.Do(func() {
		helperOK, helperWhy = probeHelper()
		if !helperOK {
			debug.Log("screen", "capture helper off: %s", helperWhy)
		}
	})
	return helperOK
}

// parentGrantFn reports this process's Screen Recording preflight; a seam
// so the routing pins run on a machine without the grant.
var parentGrantFn = func() bool { return mac.Permissions().ScreenCapture }

func probeHelper() (bool, string) {
	if mac.SCKForcedOff() {
		return false, "GGCODE_SCREEN_SCK=0"
	}
	// Consent follows the responsible process, so the helper's preflight
	// equals this one (pinned in screencap): without a grant here there is
	// nothing to gain from placing a copy of the binary.
	if !parentGrantFn() {
		return false, "no Screen Recording grant in this process"
	}
	c := helperClientFn()
	if c == nil || !c.Available() {
		return false, "no boot-disk copy"
	}
	resp, _, err := c.Call(&screencap.Request{Op: screencap.OpPing, TimeoutMs: helperCallTimeoutMs})
	switch {
	case err != nil:
		return false, "ping: " + err.Error()
	case resp == nil || !resp.OK:
		why := "no answer"
		if resp != nil && resp.Err != "" {
			why = resp.Err
		}
		return false, "ping: " + why
	case resp.Perms == nil || !resp.Perms.ScreenCapture:
		return false, "helper holds no Screen Recording grant"
	}
	return true, ""
}

// resetHelperForTest re-evaluates helperReady with the installed client.
func resetHelperForTest() { helperOnce, helperOK, helperWhy = sync.Once{}, false, "" }

// inProcessSCK reports whether the seat itself may capture.
func inProcessSCK() bool { return capturePathSafeFn() && mac.Permissions().ScreenCapture }

// helperGrab asks the helper for display d downscaled to maxEdge; ctx bounds
// the request (the ring cancels its grabs when it stops).
func helperGrab(ctx context.Context, d screen.DisplayGeometry, maxEdge int, hideCursor bool) (goimage.Image, error) {
	c := helperClientFn()
	timeoutMs, err := helperTimeoutMs(ctx)
	if err != nil {
		return nil, err
	}
	resp, payload, err := c.Call(&screencap.Request{Op: screencap.OpGrab, DisplayID: d.ID, MaxEdge: maxEdge, ShowCursor: !hideCursor, TimeoutMs: timeoutMs})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, errors.New("capture helper: " + resp.Err)
	}
	img, err := rgbaImage(payload, resp.W, resp.H, resp.Stride)
	if err != nil {
		return nil, err
	}
	return img, nil
}

// helperTimeoutMs is the request deadline: the caller's ctx deadline when it
// is nearer than helperCallTimeoutMs.
func helperTimeoutMs(ctx context.Context) (int, error) {
	ms := helperCallTimeoutMs
	if dl, ok := ctx.Deadline(); ok {
		if until := int(time.Until(dl).Milliseconds()); until < ms {
			ms = until
		}
	}
	if ms <= 0 {
		return 0, context.Canceled
	}
	return ms, nil
}

// helperGrabWindow asks the helper for one window of a process.
func helperGrabWindow(pid int, title string, r screen.Rect, maxEdge int) (goimage.Image, screen.Rect, error) {
	c := helperClientFn()
	resp, payload, err := c.Call(&screencap.Request{Op: screencap.OpGrabWindow, PID: pid, Title: title, Frame: [4]int{r.X, r.Y, r.W, r.H}, MaxEdge: maxEdge, TimeoutMs: helperCallTimeoutMs})
	if err != nil {
		return nil, screen.Rect{}, err
	}
	if !resp.OK {
		return nil, screen.Rect{}, errors.New("capture helper: " + resp.Err)
	}
	img, err := rgbaImage(payload, resp.W, resp.H, resp.Stride)
	if err != nil {
		return nil, screen.Rect{}, err
	}
	return img, screen.Rect{X: resp.Used[0], Y: resp.Used[1], W: resp.Used[2], H: resp.Used[3]}, nil
}

// rgbaImage wraps a helper frame (RGBA8, alpha 255, top-down, Stride bytes
// per row) as an image.NRGBA, repacking a stride-padded buffer row by row.
func rgbaImage(pix []byte, w, h, stride int) (*goimage.NRGBA, error) {
	if w <= 0 || h <= 0 || stride < w*4 || len(pix) < stride*(h-1)+w*4 {
		return nil, screencap.ErrPayload
	}
	if stride == w*4 {
		return &goimage.NRGBA{Pix: pix[:w*h*4], Stride: stride, Rect: goimage.Rect(0, 0, w, h)}, nil
	}
	img := goimage.NewNRGBA(goimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		copy(img.Pix[y*w*4:(y+1)*w*4], pix[y*stride:y*stride+w*4])
	}
	return img, nil
}

// helperRingGrabber is the ring's v1 backend outside the boot disk: the ring
// polls a grab per tick through the helper (screenRingFPS), instead of
// streaming frames over the pipe. A dead helper is respawned by the client
// between ticks.
type helperRingGrabber struct{}

func (helperRingGrabber) Name() string { return "sck-helper" }

func (helperRingGrabber) Grab(ctx context.Context, d screen.DisplayGeometry, maxEdge int) (goimage.Image, error) {
	return helperGrab(ctx, d, maxEdge, true)
}
