//go:build !(darwin && cgo)

package mac

import (
	"context"
	"image"

	"github.com/topcheer/ggcode/internal/screen"
)

// Stub build (CGO_ENABLED=0): every native call reports ErrUnsupported so
// callers fall back to the CLI capture/input paths.

// Permissions reports no granted permissions without the native bridge.
func Permissions() Perms { return Perms{} }

// RequestScreenCapture cannot prompt without the native bridge.
func RequestScreenCapture() bool { return false }

// Displays is unavailable without the native bridge.
func Displays() ([]screen.DisplayGeometry, error) { return nil, ErrUnsupported }

// MainDisplay is unavailable without the native bridge.
func MainDisplay() (screen.DisplayGeometry, error) { return screen.DisplayGeometry{}, ErrUnsupported }

// CursorPosition is unavailable without the native bridge.
func CursorPosition() (float64, float64, error) { return 0, 0, ErrUnsupported }

// AXTree is unavailable without the native bridge.
func AXTree(AXOptions) (AXTreeResult, error) { return AXTreeResult{}, ErrUnsupported }

// FocusedApp is unavailable without the native bridge.
func FocusedApp() (FocusedAppInfo, error) { return FocusedAppInfo{}, ErrUnsupported }

// Input is the stub input backend.
type Input struct{}

// NewInput returns the stub input backend.
func NewInput() *Input { return &Input{} }

// Name implements screen.InputBackend.
func (*Input) Name() string { return "mac-unavailable" }

// Post implements screen.InputBackend and always fails with ErrUnsupported.
func (*Input) Post(screen.Event) error { return ErrUnsupported }

// Grabber is the stub capture backend.
type Grabber struct {
	Backend    string
	HideCursor bool
}

// Name implements screen.Grabber.
func (*Grabber) Name() string { return "mac-unavailable" }

// Grab implements screen.Grabber and always fails with ErrUnsupported.
func (*Grabber) Grab(context.Context, screen.DisplayGeometry, int) (image.Image, error) {
	return nil, ErrUnsupported
}
