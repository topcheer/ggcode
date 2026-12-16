//go:build linux && cgo

package x11

/*
#cgo LDFLAGS: -lX11 -lXtst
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

// Displays returns the single X screen in pixels (origin 0,0, scale 1).
// Xinerama/RandR multi-monitor layouts are not split for v1; the root window
// spans all of them and the tool works in root coordinates.
func Displays() ([]screen.DisplayGeometry, error) {
	var d screen.DisplayGeometry
	err := with(func(dpy *C.Display) error {
		var raw C.gg_x11_screen
		if C.gg_x11_screen_geometry(dpy, &raw) == 0 {
			return errors.New("screen/x11: screen geometry unavailable")
		}
		d = screen.DisplayGeometry{
			ID: 1, X: float64(raw.x), Y: float64(raw.y),
			WidthPt: float64(raw.width), HeightPt: float64(raw.height), Scale: 1,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return []screen.DisplayGeometry{d}, nil
}

// MainDisplay returns the screen geometry.
func MainDisplay() (screen.DisplayGeometry, error) {
	list, err := Displays()
	if err != nil {
		return screen.DisplayGeometry{}, err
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
