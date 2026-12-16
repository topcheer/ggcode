//go:build !(linux && cgo)

package x11

import (
	"context"
	"image"

	"github.com/topcheer/ggcode/internal/screen"
)

// Stub build (non-Linux, or CGO_ENABLED=0): every native call reports
// ErrUnsupported so callers fall back to their CLI capture/input paths.

// Permissions reports no granted capabilities without the bridge.
func Permissions() Perms { return Perms{} }

// Displays is unavailable without the bridge.
func Displays() ([]screen.DisplayGeometry, error) { return nil, ErrUnsupported }

// MainDisplay is unavailable without the bridge.
func MainDisplay() (screen.DisplayGeometry, error) { return screen.DisplayGeometry{}, ErrUnsupported }

// CursorPosition is unavailable without the bridge.
func CursorPosition() (float64, float64, error) { return 0, 0, ErrUnsupported }

// Input is the stub input backend.
type Input struct{}

// NewInput returns the stub input backend.
func NewInput() *Input { return &Input{} }

// Name implements screen.InputBackend.
func (*Input) Name() string { return "x11-unavailable" }

// Post implements screen.InputBackend and always fails with ErrUnsupported.
func (*Input) Post(screen.Event) error { return ErrUnsupported }

// Grabber is the stub capture backend.
type Grabber struct {
	HideCursor bool
}

// Name implements screen.Grabber.
func (*Grabber) Name() string { return "x11-unavailable" }

// Grab implements screen.Grabber and always fails with ErrUnsupported.
func (*Grabber) Grab(context.Context, screen.DisplayGeometry, int) (image.Image, error) {
	return nil, ErrUnsupported
}
