//go:build darwin && cgo

package mac

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"fmt"
	"unicode/utf16"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

// Input posts planned events through CGEvent. It implements screen.InputBackend.
type Input struct{}

// NewInput returns the CGEvent input backend.
func NewInput() *Input { return &Input{} }

// Name implements screen.InputBackend.
func (*Input) Name() string { return "mac-cgevent" }

// Post implements screen.InputBackend: one planned event becomes one CGEvent
// posted to the HID tap. Unknown key names are an error (nothing is posted).
func (*Input) Post(e screen.Event) error {
	flags := C.uint64_t(Flags(e.Modifiers))
	switch e.Kind {
	case screen.EventMouseMove, screen.EventMouseDown, screen.EventMouseUp, screen.EventMouseDrag:
		x, y := e.X, e.Y
		if !e.HasPos {
			cx, cy, err := CursorPosition()
			if err != nil {
				return err
			}
			x, y = cx, cy
		}
		kind := 0
		switch e.Kind {
		case screen.EventMouseDown:
			kind = 1
		case screen.EventMouseUp:
			kind = 2
		case screen.EventMouseDrag:
			kind = 3
		}
		button := 0
		switch screen.NormalizeButton(e.Button) {
		case "right":
			button = 1
		case "middle":
			button = 2
		}
		C.gg_post_mouse(C.int(kind), C.double(x), C.double(y), C.int(button), C.int(e.ClickState), flags)
		return nil

	case screen.EventKeyDown, screen.EventKeyUp:
		code, ok := KeyCode(e.Key)
		if !ok {
			return fmt.Errorf("screen/mac: unknown key %q", e.Key)
		}
		C.gg_post_key(C.uint16_t(code), C.bool(e.Kind == screen.EventKeyDown), flags)
		return nil

	case screen.EventUnicode:
		if e.Text == "" {
			return nil
		}
		for _, units := range unicodeChunks(e.Text, screen.TypeChunkUnits) {
			C.gg_post_unicode((*C.uint16_t)(unsafe.Pointer(&units[0])), C.int(len(units)), flags)
		}
		return nil

	case screen.EventScroll:
		// CGEventCreateScrollWheelEvent uses the current cursor position; the
		// planner already posted the mouse_move that places it.
		C.gg_post_scroll(C.int32_t(e.DY), C.int32_t(e.DX), flags)
		return nil

	case screen.EventSleep:
		// Sleeps are paced by screen.PostAll; a bare sleep event posts nothing.
		return nil
	}
	return fmt.Errorf("screen/mac: unsupported event kind %q", e.Kind)
}

// unicodeChunks splits text into UTF-16 code unit slices of at most max units
// without splitting a surrogate pair (CGEventKeyboardSetUnicodeString holds 20).
func unicodeChunks(text string, max int) [][]uint16 {
	if text == "" || max <= 0 {
		return nil
	}
	var out [][]uint16
	cur := make([]uint16, 0, max)
	for _, r := range text {
		u := utf16.Encode([]rune{r})
		if len(cur)+len(u) > max && len(cur) > 0 {
			out = append(out, cur)
			cur = nil
		}
		cur = append(cur, u...)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}
