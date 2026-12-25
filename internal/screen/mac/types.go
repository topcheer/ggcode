// Package mac is the macOS backend of ggcode's screen-control stack: CGEvent
// input posting, ScreenCaptureKit capture, and the Accessibility tree walk,
// behind the interfaces of internal/screen.
//
// The cgo implementation lives in bridge.go/bridge_darwin.m (build tag darwin && cgo).
// A stub with the same API keeps every other build (including darwin without
// cgo) compiling; its calls return ErrUnsupported and callers fall back to the
// CLI tools.
package mac

import (
	"errors"
	"time"
)

// ErrUnsupported is returned by the stub build (CGO_ENABLED=0) for every call.
var ErrUnsupported = errors.New("screen/mac: native bridge unavailable (built without cgo)")

// ErrPermission is returned when macOS has not granted the permission a call
// needs (Screen Recording for capture, Accessibility for input and AX).
var ErrPermission = errors.New("screen/mac: permission not granted")

// ErrCapturePathUnsafe is returned by every ScreenCaptureKit call when the
// executable sits outside the boot disk (see CapturePathSafe); callers stay
// on the screencapture CLI fallback.
var ErrCapturePathUnsafe = errors.New("screen/mac: in-process ScreenCaptureKit is off for an executable outside the boot disk (GGCODE_SCREEN_SCK=1 forces it on)")

// Perms reports the two macOS permissions this stack needs.
type Perms struct {
	ScreenCapture bool
	Accessibility bool
}

// AXOptions bounds an accessibility walk.
type AXOptions struct {
	MaxDepth int           // default 8
	MaxNodes int           // default 700
	ChildCap int           // default 80
	Budget   time.Duration // default 2500ms
}

// AXElement is one element of the frontmost app's accessibility tree. The JSON
// tags match what the JXA walker emits (internal/tool desktopElement), so the
// observation code can swap the walker for the native bridge unchanged.
type AXElement struct {
	Role        string  `json:"role"`
	Label       string  `json:"label"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	W           float64 `json:"w"`
	H           float64 `json:"h"`
	Depth       int     `json:"depth,omitempty"`
	Enabled     bool    `json:"enabled"`
	Path        string  `json:"path,omitempty"`
	Interactive bool    `json:"interactive,omitempty"`
	Secure      bool    `json:"secure,omitempty"`
	// Actions are the accessibility action names the element supports
	// (AXPress, AXConfirm, AXScrollToVisible, ...): what a background action
	// can do with it. Filled for interactive elements only.
	Actions []string `json:"actions,omitempty"`
}

// AXTreeResult is one frontmost-app accessibility walk.
type AXTreeResult struct {
	Error     string `json:"error,omitempty"`
	App       string `json:"app"`
	Bundle    string `json:"bundle,omitempty"`
	PID       int    `json:"pid"`
	Window    string `json:"window"`
	Truncated bool   `json:"truncated"`
	// TruncatedReason names the bound that stopped the walk (depth, nodes,
	// time, child_cap) so an observation can say why elements are missing.
	TruncatedReason string      `json:"truncated_reason,omitempty"`
	Elements        []AXElement `json:"elements"`
}

// FocusedAppInfo identifies the frontmost application.
type FocusedAppInfo struct {
	Error  string `json:"error,omitempty"`
	Name   string `json:"name"`
	Bundle string `json:"bundle"`
	PID    int    `json:"pid"`
}
