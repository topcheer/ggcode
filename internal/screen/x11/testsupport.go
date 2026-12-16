//go:build linux && cgo

package x11

/*
#cgo LDFLAGS: -lX11 -lXtst
#include "bridge.h"
*/
import "C"

import "errors"

// Test support: a mapped, focused window that records input events, so a
// test (or a diagnostic) can prove XTEST events reached the server and the
// focus target. These live in the package rather than a _test.go file because
// the go command does not accept "C" imports in test files.

// TestWindow creates and focuses a white 300x200 window at (50,50).
func TestWindow() error {
	return with(func(dpy *C.Display) error {
		C.gg_x11_test_window(dpy)
		return nil
	})
}

// WaitKey blocks up to timeout for a KeyPress on the focused window and
// returns its keycode and keysym (with the mapping in force). ok=false on
// timeout.
func WaitKey(timeout int) (keycode int, keysym uint64, ok bool) {
	var key C.uint
	var ks C.ulong
	err := with(func(dpy *C.Display) error {
		if C.gg_x11_wait_key(dpy, C.int(timeout), &key, &ks) == 0 {
			return errors.New("timeout")
		}
		return nil
	})
	if err != nil {
		return 0, 0, false
	}
	return int(key), uint64(ks), true
}

// WaitButton blocks up to timeout for a ButtonPress on the focused window
// and returns the button and its root coordinates. ok=false on timeout.
func WaitButton(timeout int) (button, x, y int, ok bool) {
	var b, bx, by C.int
	err := with(func(dpy *C.Display) error {
		if C.gg_x11_wait_button(dpy, C.int(timeout), &b, &bx, &by) == 0 {
			return errors.New("timeout")
		}
		return nil
	})
	if err != nil {
		return 0, 0, 0, false
	}
	return int(b), int(bx), int(by), true
}
