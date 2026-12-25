//go:build darwin && cgo

package mac

/*
#cgo CFLAGS: -fblocks -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Foundation -framework AppKit -framework CoreGraphics -framework ApplicationServices -framework CoreFoundation -framework QuartzCore -framework CoreMedia -framework CoreVideo -framework ScreenCaptureKit -framework ImageIO
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

// permRecheckInterval bounds how often a denied Screen Recording permission is
// re-asked (see Permissions).
const permRecheckInterval = 2 * time.Second

var (
	permMu      sync.Mutex
	permGranted bool      // CGPreflightScreenCaptureAccess said yes once
	permChecked time.Time // when it last said no
)

// Permissions reports the macOS permissions granted to this process.
//
// The Screen Recording answer is memoized: CGPreflightScreenCaptureAccess
// leaves one 64-byte object in the malloc zone on every call (measured on
// macOS 27; an autorelease pool does not drain it), so a tool polling
// readiness would grow the C allocator for nothing. A grant holds for the
// rest of the process (TCC applies a revocation only after a relaunch) and a
// denial is re-asked at most once per permRecheckInterval, so a grant made in
// System Settings is still picked up right away. RequestScreenCapture resets
// the memo.
func Permissions() Perms {
	now := time.Now()
	permMu.Lock()
	granted := permGranted
	if !granted && now.Sub(permChecked) >= permRecheckInterval {
		granted = bool(C.gg_screen_capture_allowed())
		permGranted, permChecked = granted, now
	}
	permMu.Unlock()
	return Perms{
		ScreenCapture: granted,
		Accessibility: bool(C.gg_accessibility_trusted()),
	}
}

// RequestScreenCapture asks macOS to show the Screen Recording prompt (it only
// appears once per process) and returns the current state. The prompt can
// change the answer, so the memo Permissions keeps is reset first.
func RequestScreenCapture() bool {
	permMu.Lock()
	permGranted, permChecked = false, time.Time{}
	permMu.Unlock()
	granted := bool(C.gg_request_screen_capture())
	if granted {
		permMu.Lock()
		permGranted, permChecked = true, time.Now()
		permMu.Unlock()
	}
	return granted
}

// Displays returns the active displays in Quartz global points (top-left
// origin of the main display, Y down) with their backing scale.
func Displays() ([]screen.DisplayGeometry, error) {
	const maxDisplays = 16
	var raw [maxDisplays]C.gg_display
	n := int(C.gg_displays(&raw[0], C.int(maxDisplays)))
	if n <= 0 {
		return nil, errors.New("screen/mac: no active display")
	}
	out := make([]screen.DisplayGeometry, 0, n)
	for i := 0; i < n; i++ {
		d := raw[i]
		out = append(out, screen.DisplayGeometry{
			ID:       uint32(d.id),
			X:        float64(d.x),
			Y:        float64(d.y),
			WidthPt:  float64(d.width),
			HeightPt: float64(d.height),
			Scale:    float64(d.scale),
		})
	}
	return out, nil
}

// MainDisplay returns the primary display geometry.
func MainDisplay() (screen.DisplayGeometry, error) {
	list, err := Displays()
	if err != nil {
		return screen.DisplayGeometry{}, err
	}
	mainID := uint32(C.gg_main_display_id())
	for _, d := range list {
		if d.ID == mainID {
			return d, nil
		}
	}
	return list[0], nil
}

// CursorPosition returns the pointer location in global logical points.
func CursorPosition() (float64, float64, error) {
	var x, y C.double
	if !bool(C.gg_cursor_position(&x, &y)) {
		return 0, 0, errors.New("screen/mac: cannot read cursor position")
	}
	return float64(x), float64(y), nil
}

// captureRaw grabs one display into an RGBA buffer (passed to Go, freed on the
// C side) at no more than maxEdge on the long edge. showCursor includes the
// pointer in the capture. backend selects the capture API: "" or "auto" and
// "sck" both use ScreenCaptureKit; "cg" is rejected.
func captureRaw(displayID uint32, maxEdge int, showCursor bool, backend string) (pix []byte, w, h, stride int, err error) {
	if !CapturePathSafe() {
		return nil, 0, 0, 0, ErrCapturePathUnsafe
	}
	if !Permissions().ScreenCapture {
		return nil, 0, 0, 0, fmt.Errorf("%w: Screen Recording (System Settings > Privacy & Security > Screen Recording)", ErrPermission)
	}
	cBackend := C.CString(backend)
	defer C.free(unsafe.Pointer(cBackend))
	var cw, ch, cstride C.int
	var cerr *C.char
	cShow := C.int(1)
	if !showCursor {
		cShow = 0
	}
	buf := C.gg_capture_display(C.uint32_t(displayID), C.int(maxEdge), cShow, cBackend, &cw, &ch, &cstride, &cerr)
	if buf == nil {
		msg := "display capture failed"
		if cerr != nil {
			msg = C.GoString(cerr)
			C.gg_free_string(cerr)
		}
		return nil, 0, 0, 0, errors.New("screen/mac: " + msg)
	}
	defer C.gg_free_buffer(unsafe.Pointer(buf))
	w, h, stride = int(cw), int(ch), int(cstride)
	if w <= 0 || h <= 0 || stride < w*4 {
		return nil, 0, 0, 0, errors.New("screen/mac: invalid capture geometry")
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(buf)), stride*h)
	pix = make([]byte, len(src))
	copy(pix, src)
	return pix, w, h, stride, nil
}

// AXTree walks the frontmost application's accessibility tree and returns the
// elements (document order, bounded by opts).
func AXTree(opts AXOptions) (AXTreeResult, error) {
	if !Permissions().Accessibility {
		return AXTreeResult{}, fmt.Errorf("%w: Accessibility (System Settings > Privacy & Security > Accessibility)", ErrPermission)
	}
	res := AXTreeResult{}
	cstr := C.gg_ax_tree(C.int(opts.MaxDepth), C.int(opts.MaxNodes), C.int(opts.Budget.Milliseconds()), C.int(opts.ChildCap))
	if cstr == nil {
		return res, errors.New("screen/mac: accessibility walk failed")
	}
	defer C.gg_free_string(cstr)
	jsonBytes := []byte(C.GoString(cstr))
	if err := json.Unmarshal(jsonBytes, &res); err != nil {
		return res, fmt.Errorf("screen/mac: parsing accessibility walk: %w", err)
	}
	if res.Error != "" {
		return res, errors.New("screen/mac: " + res.Error)
	}
	return res, nil
}

// FocusedApp returns the frontmost application's name, bundle id and pid.
func FocusedApp() (FocusedAppInfo, error) {
	var info FocusedAppInfo
	cstr := C.gg_focused_app()
	if cstr == nil {
		return info, errors.New("screen/mac: cannot read frontmost application")
	}
	defer C.gg_free_string(cstr)
	if err := json.Unmarshal([]byte(C.GoString(cstr)), &info); err != nil {
		return info, fmt.Errorf("screen/mac: parsing frontmost application: %w", err)
	}
	if info.Error != "" {
		return info, errors.New("screen/mac: " + info.Error)
	}
	return info, nil
}
