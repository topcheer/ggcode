//go:build !(darwin && cgo)

package mac

import (
	"errors"

	"github.com/topcheer/ggcode/internal/screen"
)

// ErrAXNoSnapshot is returned when an action is asked of a platform or a walk
// that kept no element handles.
var ErrAXNoSnapshot = errors.New("screen/mac: no accessibility snapshot")

// AXSnapshot is the retained-walk type without the native bridge: every
// action fails with ErrUnsupported, so callers compile on every platform.
type AXSnapshot struct {
	Result AXTreeResult
}

// AXTreeSnapshot always fails without the native bridge.
func AXTreeSnapshot(int, AXOptions) (*AXSnapshot, error) {
	return nil, ErrUnsupported
}

// Close is a no-op.
func (*AXSnapshot) Close() {}

// PID reports the walked process.
func (s *AXSnapshot) PID() int {
	if s == nil {
		return 0
	}
	return s.Result.PID
}

// Perform always fails without the native bridge.
func (*AXSnapshot) Perform(int, string) error { return ErrUnsupported }

// Press always fails without the native bridge.
func (*AXSnapshot) Press(int) error { return ErrUnsupported }

// ScrollToVisible always fails without the native bridge.
func (*AXSnapshot) ScrollToVisible(int) error { return ErrUnsupported }

// Confirm always fails without the native bridge.
func (*AXSnapshot) Confirm(int) error { return ErrUnsupported }

// SetValue always fails without the native bridge.
func (*AXSnapshot) SetValue(int, string) error { return ErrUnsupported }

// Value always fails without the native bridge.
func (*AXSnapshot) Value(int) (string, error) { return "", ErrUnsupported }

// InsertText always fails without the native bridge.
func (*AXSnapshot) InsertText(int, string) error { return ErrUnsupported }

// SetFocused always fails without the native bridge.
func (*AXSnapshot) SetFocused(int, bool) error { return ErrUnsupported }

// FocusedIndex reports nothing without the native bridge.
func (*AXSnapshot) FocusedIndex() int { return -1 }

// FocusedInsertText always fails without the native bridge.
func (*AXSnapshot) FocusedInsertText(string) error { return ErrUnsupported }

// FocusedSetValue always fails without the native bridge.
func (*AXSnapshot) FocusedSetValue(string) error { return ErrUnsupported }

// FindPID resolves nothing without the native bridge.
func FindPID(string) int { return 0 }

// GrabWindow always fails without the native bridge.
func GrabWindow(int, string, screen.Rect, int) ([]byte, int, int, int, screen.Rect, error) {
	return nil, 0, 0, 0, screen.Rect{}, ErrUnsupported
}
