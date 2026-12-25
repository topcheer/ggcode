//go:build !(darwin && cgo)

package mac

import (
	"context"
	"image"
	"os"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

// Stub build (CGO_ENABLED=0): every native call reports ErrUnsupported so
// callers fall back to the CLI capture/input paths.

// Permissions reports no granted permissions without the native bridge.
func Permissions() Perms { return Perms{} }

// RequestScreenCapture cannot prompt without the native bridge.
func RequestScreenCapture() bool { return false }

// CapturePathSafe is false without the native bridge: there is no in-process
// ScreenCaptureKit to keep safe.
func CapturePathSafe() bool { return false }

// SCKForcedOff honours GGCODE_SCREEN_SCK=0 even without the native bridge.
func SCKForcedOff() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GGCODE_SCREEN_SCK"))) {
	case "0", "false", "off":
		return true
	}
	return false
}

// BootDiskPath is false without the native bridge: the volume rule needs
// statfs on the boot disk, which the stub does not provide.
func BootDiskPath(string) bool { return false }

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

// StreamGrabber is the stub continuous-capture backend.
type StreamGrabber struct {
	HideCursor bool
	FPS        float64
}

// Name implements screen.Grabber.
func (*StreamGrabber) Name() string { return "mac-unavailable" }

// Grab implements screen.Grabber and always fails with ErrUnsupported.
func (*StreamGrabber) Grab(context.Context, screen.DisplayGeometry, int) (image.Image, error) {
	return nil, ErrUnsupported
}

// LastFrameTime reports no frame time without the native bridge.
func (*StreamGrabber) LastFrameTime() time.Time { return time.Time{} }

// Close is a no-op without the native bridge.
func (*StreamGrabber) Close() {}

// StreamsRunning reports no streams without the native bridge.
func StreamsRunning() int { return 0 }
