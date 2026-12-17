//go:build linux && cgo

package x11

/*
#cgo LDFLAGS: -lX11 -lXtst
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"unicode/utf16"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

// XTEST button numbers: 1-3 are the buttons, 4/5 the vertical wheel
// (up/down) and 6/7 the horizontal wheel (left/right).
const (
	buttonLeft   = 1
	buttonMiddle = 2
	buttonRight  = 3
	wheelUp      = 4
	wheelDown    = 5
	wheelLeft    = 6
	wheelRight   = 7
)

// Input posts planned events through XTEST. It implements
// screen.InputBackend.
type Input struct{}

// NewInput returns the XTEST input backend.
func NewInput() *Input { return &Input{} }

// Name implements screen.InputBackend.
func (*Input) Name() string { return "x11-xtest" }

// Post implements screen.InputBackend: one planned event becomes one XTEST
// fake event. Unknown key names are an error (nothing is posted).
func (*Input) Post(e screen.Event) error {
	switch e.Kind {
	case screen.EventMouseMove, screen.EventMouseDown, screen.EventMouseUp, screen.EventMouseDrag:
		return postMouse(e)
	case screen.EventKeyDown, screen.EventKeyUp:
		return postKey(e)
	case screen.EventUnicode:
		return postUnicode(e.Text)
	case screen.EventScroll:
		return postScroll(e)
	case screen.EventSleep:
		// Sleeps are paced by screen.PostAll; a bare sleep event posts nothing.
		return nil
	}
	return fmt.Errorf("screen/x11: unsupported event kind %q", e.Kind)
}

// postMouse warps the pointer to the point (drag events only move it; a
// button is held from an earlier mouse_down) and posts the button half.
func postMouse(e screen.Event) error {
	x, y := e.X, e.Y
	if !e.HasPos {
		cx, cy, err := CursorPosition()
		if err != nil {
			return err
		}
		x, y = cx, cy
	}
	return with(func(dpy *C.Display) error {
		C.gg_x11_motion(dpy, C.int(int(x)), C.int(int(y)))
		if e.Kind == screen.EventMouseMove || e.Kind == screen.EventMouseDrag {
			return nil
		}
		button, ok := xtestButton(e.Button)
		if !ok {
			return fmt.Errorf("screen/x11: unsupported mouse button %q", e.Button)
		}
		C.gg_x11_button(dpy, C.int(button), C.int(boolDown(e.Kind == screen.EventMouseDown)))
		return nil
	})
}

// postKey taps one keycode. The chord's modifier key_down events were posted
// as their own events by planPress, so the modifiers arrive held.
func postKey(e screen.Event) error {
	name, ok := KeysymName(e.Key)
	if !ok {
		return fmt.Errorf("screen/x11: unknown key %q", e.Key)
	}
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	return with(func(dpy *C.Display) error {
		keycode := C.gg_x11_keycode(dpy, cname)
		if keycode == 0 {
			return fmt.Errorf("screen/x11: no keycode bound for key %q", e.Key)
		}
		C.gg_x11_key(dpy, keycode, C.int(boolDown(e.Kind == screen.EventKeyDown)))
		return nil
	})
}

// postUnicode types text through XTEST (see bridge.c): characters on the
// keyboard on their own keycodes, the rest through a remapped spare keycode.
func postUnicode(text string) error {
	if text == "" {
		return nil
	}
	units := utf16.Encode([]rune(text))
	// The bridge reads unsigned int (32-bit) units; handing it the 16-bit
	// slice read two characters per unit and past the end of the slice, so
	// every letter of 'Ada Lovelace' arrived as CJK garbage while a lone
	// '7' happened to work (seen live through screen-eval on Xvfb).
	wide := make([]C.uint, len(units))
	for i, u := range units {
		wide[i] = C.uint(u)
	}
	return with(func(dpy *C.Display) error {
		n := C.gg_x11_type_unicode(dpy, &wide[0], C.int(len(wide)))
		if n < 0 {
			return errors.New("screen/x11: no spare keycode to type unicode")
		}
		return nil
	})
}

// postScroll maps line units to wheel button clicks: CGEvent's negative-is-down
// sign becomes wheelDown clicks; positive DX scrolls right.
func postScroll(e screen.Event) error {
	return with(func(dpy *C.Display) error {
		click := func(button, count int) {
			for i := 0; i < count; i++ {
				C.gg_x11_button(dpy, C.int(button), 1)
				C.gg_x11_button(dpy, C.int(button), 0)
			}
		}
		switch {
		case e.DY < 0:
			click(wheelDown, -e.DY)
		case e.DY > 0:
			click(wheelUp, e.DY)
		}
		switch {
		case e.DX < 0:
			click(wheelLeft, -e.DX)
		case e.DX > 0:
			click(wheelRight, e.DX)
		}
		return nil
	})
}

func xtestButton(button string) (int, bool) {
	switch screen.NormalizeButton(button) {
	case "right":
		return buttonRight, true
	case "middle":
		return buttonMiddle, true
	case "left", "":
		return buttonLeft, true
	}
	return 0, false
}

func boolDown(b bool) int {
	if b {
		return 1
	}
	return 0
}
