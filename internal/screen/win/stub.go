//go:build !windows

package win

import (
	"context"
	"image"

	"github.com/topcheer/ggcode/internal/screen"
)

// Stub build (non-Windows): every native call reports ErrUnsupported so
// callers fall back to their CLI capture/input paths.

// Permissions reports no granted capabilities off Windows.
func Permissions() Perms { return Perms{} }

// Interactive is never true off Windows.
func Interactive() bool { return false }

// Displays is unavailable off Windows.
func Displays() ([]screen.DisplayGeometry, error) { return nil, ErrUnsupported }

// MainDisplay is unavailable off Windows.
func MainDisplay() (screen.DisplayGeometry, error) {
	return screen.DisplayGeometry{}, ErrUnsupported
}

// VirtualScreen is unavailable off Windows.
func VirtualScreen() (x, y, w, h int) { return 0, 0, 0, 0 }

// CursorPosition is unavailable off Windows.
func CursorPosition() (float64, float64, error) { return 0, 0, ErrUnsupported }

// Input is the stub input backend.
type Input struct{}

// NewInput returns the stub input backend.
func NewInput() *Input { return &Input{} }

// Name implements screen.InputBackend.
func (*Input) Name() string { return "win-unavailable" }

// Post implements screen.InputBackend and always fails with ErrUnsupported.
func (*Input) Post(screen.Event) error { return ErrUnsupported }

// Grabber is the stub capture backend.
type Grabber struct {
	HideCursor bool
}

// Name implements screen.Grabber.
func (*Grabber) Name() string { return "win-unavailable" }

// Grab implements screen.Grabber and always fails with ErrUnsupported.
func (*Grabber) Grab(context.Context, screen.DisplayGeometry, int) (image.Image, error) {
	return nil, ErrUnsupported
}
