//go:build darwin && cgo

package mac

// Retained accessibility walks and element actions: the pieces a background
// (non-disturbing) desktop action needs on macOS. A plain walk copies role,
// label and frame and forgets the elements; a snapshot keeps them so the
// caller can press, focus or type into an element afterwards without the
// app being frontmost and without posting any input event.

/*
#import <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

// ErrAXNoSnapshot is returned when an action is asked of a platform or a walk
// that kept no element handles.
var ErrAXNoSnapshot = errors.New("screen/mac: no accessibility snapshot")

// AXSnapshot is a retained accessibility walk. Result.Elements and the
// handles share one index space: element i of the result is handle i.
// Close releases the elements; a used-after-close snapshot fails with
// ErrAXNoSnapshot rather than acting on a stale element.
type AXSnapshot struct {
	Result AXTreeResult
	h      C.uintptr_t
}

// AXTreeSnapshot walks the frontmost application (pid 0) or the given
// process and keeps its elements addressable. The caller must Close it.
func AXTreeSnapshot(pid int, opts AXOptions) (*AXSnapshot, error) {
	if !Permissions().Accessibility {
		return nil, fmt.Errorf("%w: Accessibility (System Settings > Privacy & Security > Accessibility)", ErrPermission)
	}
	s := &AXSnapshot{}
	var h C.uintptr_t
	cstr := C.gg_ax_tree_snap(C.int(pid), C.int(opts.MaxDepth), C.int(opts.MaxNodes), C.int(opts.Budget.Milliseconds()), C.int(opts.ChildCap), &h)
	if cstr == nil {
		return nil, errors.New("screen/mac: accessibility walk failed")
	}
	defer C.gg_free_string(cstr)
	if err := json.Unmarshal([]byte(C.GoString(cstr)), &s.Result); err != nil {
		if h != 0 {
			C.gg_ax_snap_free(h)
		}
		return nil, fmt.Errorf("screen/mac: parsing accessibility walk: %w", err)
	}
	if s.Result.Error != "" {
		if h != 0 {
			C.gg_ax_snap_free(h)
		}
		return nil, errors.New("screen/mac: " + s.Result.Error)
	}
	s.h = h
	return s, nil
}

// Close releases the retained elements.
func (s *AXSnapshot) Close() {
	if s == nil || s.h == 0 {
		return
	}
	C.gg_ax_snap_free(s.h)
	s.h = 0
}

// PID is the process the snapshot walked.
func (s *AXSnapshot) PID() int {
	if s == nil {
		return 0
	}
	return s.Result.PID
}

func (s *AXSnapshot) valid(i int) error {
	if s == nil || s.h == 0 {
		return ErrAXNoSnapshot
	}
	if i < 0 || i >= len(s.Result.Elements) {
		return fmt.Errorf("screen/mac: element index %d out of range (%d elements)", i, len(s.Result.Elements))
	}
	return nil
}

// axErr frees a C error string and turns it into an error.
func axErr(cerr *C.char) error {
	if cerr == nil {
		return nil
	}
	defer C.gg_free_string(cerr)
	return errors.New(C.GoString(cerr))
}

func cstr(s string) *C.char {
	return C.CString(s)
}

// Perform runs a named accessibility action on element i (AXPress,
// AXConfirm, AXScrollToVisible, AXPick, AXRaise, ...). Nothing is posted to
// the event system: the application performs the action itself.
func (s *AXSnapshot) Perform(i int, action string) error {
	if err := s.valid(i); err != nil {
		return err
	}
	name := cstr(action)
	defer C.free(unsafe.Pointer(name))
	return axErr(C.gg_ax_perform(s.h, C.int(i), name))
}

// Press performs AXPress on element i (buttons, links, menu items, checkboxes).
func (s *AXSnapshot) Press(i int) error { return s.Perform(i, "AXPress") }

// ScrollToVisible performs AXScrollToVisible on element i: brings it into
// view inside its scroll area without a wheel event.
func (s *AXSnapshot) ScrollToVisible(i int) error { return s.Perform(i, "AXScrollToVisible") }

// Confirm performs AXConfirm on element i (a text field's "return").
func (s *AXSnapshot) Confirm(i int) error { return s.Perform(i, "AXConfirm") }

// SetValue replaces element i's value (a text field's whole content, a
// popup's selection) without typing.
func (s *AXSnapshot) SetValue(i int, value string) error {
	if err := s.valid(i); err != nil {
		return err
	}
	v := cstr(value)
	defer C.free(unsafe.Pointer(v))
	return axErr(C.gg_ax_set_value(s.h, C.int(i), v))
}

// Value reads element i's value.
func (s *AXSnapshot) Value(i int) (string, error) {
	if err := s.valid(i); err != nil {
		return "", err
	}
	var cerr *C.char
	v := C.gg_ax_value(s.h, C.int(i), &cerr)
	if v == nil {
		if cerr != nil {
			defer C.gg_free_string(cerr)
			return "", errors.New(C.GoString(cerr))
		}
		return "", nil
	}
	defer C.gg_free_string(v)
	return C.GoString(v), nil
}

// InsertText sets element i's selected text: the text goes in at the caret
// (or replaces the selection) the way typing would, but as one attribute
// write, so the app needs neither keyboard focus nor the frontmost slot.
func (s *AXSnapshot) InsertText(i int, text string) error {
	if err := s.valid(i); err != nil {
		return err
	}
	v := cstr(text)
	defer C.free(unsafe.Pointer(v))
	return axErr(C.gg_ax_insert_text(s.h, C.int(i), v))
}

// SetFocused makes element i the application's own focused element (or
// drops its focus). The application is not activated: its window stays where
// it is, the user's frontmost app keeps the keyboard.
func (s *AXSnapshot) SetFocused(i int, focused bool) error {
	if err := s.valid(i); err != nil {
		return err
	}
	f := 0
	if focused {
		f = 1
	}
	return axErr(C.gg_ax_set_focused(s.h, C.int(i), C.int(f)))
}

// FocusedIndex reports which element is the application's focused one, or
// -1 when it has none or the focused element was not reported.
func (s *AXSnapshot) FocusedIndex() int {
	if s == nil || s.h == 0 {
		return -1
	}
	return int(C.gg_ax_focused_index(s.h))
}

// FocusedInsertText inserts text at the caret of the application's focused
// element (a text field the user or an earlier step focused) without typing.
func (s *AXSnapshot) FocusedInsertText(text string) error {
	if s == nil || s.h == 0 {
		return ErrAXNoSnapshot
	}
	v := cstr(text)
	defer C.free(unsafe.Pointer(v))
	return axErr(C.gg_ax_focused_insert_text(s.h, v))
}

// FocusedSetValue replaces the application's focused element's value.
func (s *AXSnapshot) FocusedSetValue(value string) error {
	if s == nil || s.h == 0 {
		return ErrAXNoSnapshot
	}
	v := cstr(value)
	defer C.free(unsafe.Pointer(v))
	return axErr(C.gg_ax_focused_set_value(s.h, v))
}

// FindPID resolves a running application by name, bundle id or numeric pid
// string. 0 means no such application.
func FindPID(query string) int {
	if query == "" {
		return 0
	}
	q := cstr(query)
	defer C.free(unsafe.Pointer(q))
	return int(C.gg_find_pid(q))
}

// GrabWindow captures one window of a process without raising it: the
// compositor renders an occluded window (a minimized one has no pixels). The
// title and the frame (points) identify the window when the process has
// several; max_edge bounds the long edge. The pixels are RGBA with stride
// w*4. Needs Screen Recording. The returned rect is the frame the capture
// used (points, top-left origin): the given one, else the window's own bounds
// when the walk reported none, else empty.
func GrabWindow(pid int, title string, frame screen.Rect, maxEdge int) (pix []byte, w, h, stride int, used screen.Rect, err error) {
	if !CapturePathSafe() {
		return nil, 0, 0, 0, screen.Rect{}, ErrCapturePathUnsafe
	}
	if !Permissions().ScreenCapture {
		return nil, 0, 0, 0, screen.Rect{}, fmt.Errorf("%w: Screen Recording (System Settings > Privacy & Security > Screen Recording)", ErrPermission)
	}
	if pid <= 0 {
		return nil, 0, 0, 0, screen.Rect{}, errors.New("screen/mac: window capture needs a process")
	}
	t := cstr(title)
	defer C.free(unsafe.Pointer(t))
	var cerr *C.char
	var cf [4]C.double
	buf := C.gg_capture_window(C.int(pid), t, C.double(frame.X), C.double(frame.Y), C.double(frame.W), C.double(frame.H),
		C.int(maxEdge), 0, (*C.int)(unsafe.Pointer(&w)), (*C.int)(unsafe.Pointer(&h)), (*C.int)(unsafe.Pointer(&stride)), &cf[0], &cerr)
	if buf == nil {
		msg := "screen/mac: window capture failed"
		if cerr != nil {
			msg = C.GoString(cerr)
			C.gg_free_string(cerr)
		}
		return nil, 0, 0, 0, screen.Rect{}, errors.New(msg)
	}
	used = screen.Rect{X: int(cf[0]), Y: int(cf[1]), W: int(cf[2]), H: int(cf[3])}
	n := stride * h
	src := unsafe.Slice((*byte)(unsafe.Pointer(buf)), n)
	pix = make([]byte, n)
	copy(pix, src)
	C.gg_free_buffer(unsafe.Pointer(buf))
	return pix, w, h, stride, used, nil
}
