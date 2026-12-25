//go:build darwin

package tool

import (
	"context"
	"errors"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
	"github.com/topcheer/ggcode/internal/screencap"
)

// Tests run without the capture helper unless a pin installs a fake or the
// real client: no test may copy the test binary into the user's app support
// directory or spawn a helper on the desktop (TestMain keeps the ring off for
// the same reason). helperReady is memoized once per process, so every pin
// that changes the client calls resetHelperForTest first.
func init() { helperClientFn = func() helperCaller { return nil } }

// fakeHelper answers the protocol in-process.
type fakeHelper struct {
	perms     bool
	grant     bool // answer grabs with a frame
	frameWH   [2]int
	transport error // every call fails (helper died before answering)
	calls     int
	grabs     int
	windows   int
}

func (f *fakeHelper) Available() bool { return true }

func (f *fakeHelper) Call(req *screencap.Request) (*screencap.Response, []byte, error) {
	f.calls++
	if f.transport != nil {
		return nil, nil, f.transport
	}
	switch req.Op {
	case screencap.OpPing:
		return &screencap.Response{OK: true, Perms: &screencap.Perms{ScreenCapture: f.perms}}, nil, nil
	case screencap.OpGrab:
		if !f.grant {
			return &screencap.Response{Err: "screen recording denied"}, nil, nil
		}
		f.grabs++
		w, h := f.frameWH[0], f.frameWH[1]
		if w <= 0 || h <= 0 {
			w, h = 16, 8
		}
		return &screencap.Response{OK: true, W: w, H: h, Stride: w * 4}, make([]byte, w*h*4), nil
	case screencap.OpGrabWindow:
		f.windows++
		w, h := 40, 20
		return &screencap.Response{OK: true, W: w, H: h, Stride: w * 4, Used: [4]int{1, 2, 40, 20}}, make([]byte, w*h*4), nil
	}
	return &screencap.Response{Err: "unknown op"}, nil, nil
}

// installHelper swaps the seams for one pin and restores them afterwards.
func installHelper(t *testing.T, inProcess bool, h helperCaller) *fakeHelper {
	t.Helper()
	oldPath, oldClient, oldGrab := capturePathSafeFn, helperClientFn, grabWindowFn
	t.Cleanup(func() {
		capturePathSafeFn, helperClientFn, grabWindowFn = oldPath, oldClient, oldGrab
		resetHelperForTest()
	})
	capturePathSafeFn = func() bool { return inProcess }
	helperClientFn = func() helperCaller { return h }
	// No pin may capture a real window: the in-process call answers the
	// gate's refusal, exactly as it does for an external-disk executable.
	grabWindowFn = func(int, string, screen.Rect, int) ([]byte, int, int, int, screen.Rect, error) {
		return nil, 0, 0, 0, screen.Rect{}, errFakeGate
	}
	resetHelperForTest()
	f, _ := h.(*fakeHelper)
	return f
}

var errFakeGate = errors.New("fake gate: capture path unsafe")

// Outside the boot disk the seat captures through the helper: readiness,
// the observation crop and the ring all go through it, and no in-process
// ScreenCaptureKit call is made.
func TestNativeCaptureRoutesThroughHelperOffBootDisk(t *testing.T) {
	d, ok := nativeMainDisplay()
	if !ok {
		t.Skip("no display geometry (headless)")
	}
	// A frame at half the display's pixel size, so the crop maps 2:1.
	h := &fakeHelper{perms: true, grant: true, frameWH: [2]int{int(d.WidthPt*d.Scale) / 2, int(d.HeightPt*d.Scale) / 2}}
	installHelper(t, false, h)

	if !helperReady() {
		t.Fatalf("helperReady() = false with a granted helper: %s", helperWhy)
	}
	if !nativeCaptureReady() {
		t.Fatal("nativeCaptureReady() = false with a granted helper, want true")
	}
	img, ok, err := nativeGrabRect(context.Background(), nativeGrabRequest{X: 0, Y: 0, W: 64, H: 64, OutWidth: 32})
	if !ok || img == nil || err != nil {
		t.Fatalf("nativeGrabRect through the helper = %v, %v, %v; want a cropped frame", img, ok, err)
	}
	if h.grabs != 1 {
		t.Fatalf("helper saw %d grabs, want 1", h.grabs)
	}
	if img.Bounds().Dx() != 32 {
		t.Fatalf("crop width = %d, want 32", img.Bounds().Dx())
	}
	src := nativeScreenRingSource()
	if src == nil {
		t.Fatal("nativeScreenRingSource() = nil with a granted helper, want the helper-polled ring")
	}
	if got := src.grabber.Name(); got != "sck-helper" {
		t.Fatalf("ring grabber = %q, want sck-helper", got)
	}
	wimg, used, err := desktopGrabWindowDarwin(0, "Title", screen.Rect{X: 0, Y: 0, W: 100, H: 50}, 200)
	if err != nil || wimg == nil || used.W != 40 {
		t.Fatalf("desktopGrabWindowDarwin through the helper = %v, %v, %v; want the helper's 40x20 frame", wimg, used, err)
	}
	if h.windows != 1 {
		t.Fatalf("helper saw %d window grabs, want 1", h.windows)
	}
}

// A helper that answers with an error or dies makes the caller take the CLI
// fallback; one that cannot even be pinged is unavailable for the process,
// which turns the fast path off entirely.
func TestNativeCaptureHelperFailureFallsBackToCLI(t *testing.T) {
	h := &fakeHelper{perms: true}
	installHelper(t, false, h)
	if !nativeCaptureReady() {
		t.Fatal("nativeCaptureReady() = false with a granted helper, want true")
	}
	img, ok, err := nativeGrabRect(context.Background(), nativeGrabRequest{X: 0, Y: 0, W: 64, H: 64, OutWidth: 32})
	if ok || img != nil || err == nil {
		t.Fatalf("nativeGrabRect with a failing helper = %v, %v, %v; want the CLI fallback (nil, false, error)", img, ok, err)
	}

	dead := &fakeHelper{perms: true, transport: errors.New("EOF")}
	installHelper(t, false, dead)
	if helperReady() {
		t.Fatal("helperReady() = true after a failed ping, want false")
	}
	if nativeCaptureReady() || nativeScreenRingSource() != nil {
		t.Fatal("capture paths open without a usable helper, want CLI only")
	}
	if _, _, err := desktopGrabWindowDarwin(0, "Title", screen.Rect{W: 10, H: 10}, 100); !errors.Is(err, errWindowCaptureOff) {
		t.Fatalf("desktopGrabWindowDarwin without a helper = %v, want errWindowCaptureOff", err)
	}
}

// The helper's own preflight decides: a helper without the Screen Recording
// grant is treated exactly like the no-permission path (no fast path, no
// repeated asks).
func TestNativeCaptureHelperNeedsTheGrant(t *testing.T) {
	h := &fakeHelper{perms: false, grant: true}
	installHelper(t, false, h)
	if helperReady() {
		t.Fatal("helperReady() = true without the helper's grant, want false")
	}
	if nativeCaptureReady() || nativeScreenRingSource() != nil {
		t.Fatal("capture paths open without the helper's grant, want CLI only")
	}
}

// macScreenRecordingGranted is the real grant of the test process.
func macScreenRecordingGranted() bool { return mac.Permissions().ScreenCapture }

// On the boot disk the seat captures itself and never talks to the helper.
func TestNativeCaptureInProcessIgnoresHelperOnBootDisk(t *testing.T) {
	h := &fakeHelper{perms: true, grant: true}
	installHelper(t, true, h)
	if h.calls != 0 {
		t.Fatalf("helper saw %d calls on the boot disk, want 0", h.calls)
	}
	if nativeCaptureReady() != macScreenRecordingGranted() {
		t.Fatalf("nativeCaptureReady() on the boot disk = %v, want the grant", nativeCaptureReady())
	}
}
