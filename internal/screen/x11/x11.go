//go:build linux && cgo

package x11

/*
#cgo LDFLAGS: -lX11 -lXtst -lXinerama
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"sync"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/pix"
)

// conn is the process-wide X connection. Xlib is not thread-safe, so every
// call holds the mutex; the display opens lazily on first use and a failed
// open is retried on the next call (a later $DISPLAY or server start works).
type conn struct {
	mu  sync.Mutex
	dpy *C.Display
}

var display conn

// with runs f on the open display.
func with(f func(dpy *C.Display) error) error {
	display.mu.Lock()
	defer display.mu.Unlock()
	if display.dpy == nil {
		dpy := C.gg_x11_open()
		if dpy == nil {
			return ErrNoDisplay
		}
		display.dpy = dpy
	}
	return f(display.dpy)
}

// Permissions reports the capabilities available to this process.
func Permissions() Perms {
	if err := (with(func(*C.Display) error { return nil })); err != nil {
		return Perms{}
	}
	return Perms{ScreenCapture: true, Accessibility: true}
}

// rootGeometry returns the default screen's size in pixels.
func rootGeometry() (int, int, bool) {
	var w, h int
	err := with(func(dpy *C.Display) error {
		var raw C.gg_x11_screen
		if C.gg_x11_screen_geometry(dpy, &raw) == 0 {
			return errors.New("screen/x11: screen geometry unavailable")
		}
		w, h = int(raw.width), int(raw.height)
		return nil
	})
	return w, h, err == nil
}

// maxMonitors bounds one Xinerama query; a layout with more monitors keeps
// the first maxMonitors (matches the macOS bridge's display bound).
const maxMonitors = 16

// Displays returns the monitor layout in pixels (scale 1): one entry per
// Xinerama monitor in root coordinates (Xorg derives them from RandR, so a
// RandR multi-output desktop is split into its monitors), or the whole
// screen when the server reports no layout (Xvfb without Xinerama).
func Displays() ([]screen.DisplayGeometry, error) {
	var list []screen.DisplayGeometry
	err := with(func(dpy *C.Display) error {
		var raw [maxMonitors]C.gg_x11_monitor
		n := int(C.gg_x11_monitors(dpy, &raw[0], maxMonitors))
		if n > maxMonitors {
			n = maxMonitors
		}
		for i := 0; i < n; i++ {
			if raw[i].width <= 0 || raw[i].height <= 0 {
				continue
			}
			list = append(list, screen.DisplayGeometry{
				ID: uint32(len(list) + 1), X: float64(raw[i].x), Y: float64(raw[i].y),
				WidthPt: float64(raw[i].width), HeightPt: float64(raw[i].height), Scale: 1,
			})
		}
		if len(list) > 0 {
			return nil
		}
		w, h, ok := rootGeometry()
		if !ok {
			return errors.New("screen/x11: screen geometry unavailable")
		}
		list = append(list, screen.DisplayGeometry{
			ID: 1, WidthPt: float64(w), HeightPt: float64(h), Scale: 1,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return list, nil
}

// MainDisplay returns the monitor under the pointer, or the first monitor
// when the pointer is on none of them. Input and element coordinates are
// root coordinates, so a multi-monitor layout only changes which rectangle
// a capture covers.
func MainDisplay() (screen.DisplayGeometry, error) {
	list, err := Displays()
	if err != nil || len(list) == 0 {
		return screen.DisplayGeometry{}, err
	}
	if x, y, cerr := CursorPosition(); cerr == nil {
		for _, d := range list {
			if x >= d.X && x < d.X+d.WidthPt && y >= d.Y && y < d.Y+d.HeightPt {
				return d, nil
			}
		}
	}
	return list[0], nil
}

// CursorPosition returns the pointer location in screen pixels.
func CursorPosition() (float64, float64, error) {
	var x, y C.int
	err := with(func(dpy *C.Display) error {
		if C.gg_x11_cursor(dpy, &x, &y) == 0 {
			return errors.New("screen/x11: XQueryPointer failed")
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return float64(x), float64(y), nil
}

// Grabber captures the screen through XGetImage on the root window
// (~15-40 ms for a 1080p screen over the socket). The X server never draws
// the pointer into XGetImage, so HideCursor is implicit.
type Grabber struct {
	HideCursor bool
}

// Name implements screen.Grabber.
func (g *Grabber) Name() string { return "x11-getimage" }

// Grab implements screen.Grabber: the display rectangle, downscaled so its
// long edge is at most maxEdge pixels.
func (g *Grabber) Grab(ctx context.Context, d screen.DisplayGeometry, maxEdge int) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w := int(math.Ceil(d.WidthPt))
	h := int(math.Ceil(d.HeightPt))
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("screen/x11: invalid screen size %dx%d", w, h)
	}
	raw, stride, err := grabRect(int(d.X), int(d.Y), w, h)
	if err != nil {
		return nil, err
	}
	return pix.FitMaxEdge(pix.BGRAToNRGBA(raw, w, h, stride), maxEdge), nil
}

// grabRect copies a root-window rectangle out of the server into a Go slice.
func grabRect(x, y, w, h int) ([]byte, int, error) {
	var out []byte
	stride := 0
	err := with(func(dpy *C.Display) error {
		var cstride C.int
		p := C.gg_x11_grab(dpy, C.int(x), C.int(y), C.int(w), C.int(h), &cstride)
		if p == nil {
			return errors.New("screen/x11: XGetImage failed or unsupported pixel layout")
		}
		defer C.free(unsafe.Pointer(p))
		out = C.GoBytes(unsafe.Pointer(p), C.int(w*h*pix.BytesPerPixel))
		stride = int(cstride)
		return nil
	})
	return out, stride, err
}
