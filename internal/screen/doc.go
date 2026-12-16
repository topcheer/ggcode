// Package screen holds the platform-independent core of ggcode's screen
// control stack: change-gated capture, the timestamped frame ring, screenshot
// pixel to logical point mapping, command-to-input-event planning and the
// change-driven settle that verifies an action.
//
// The design follows freefall (github.com/walidboulanouar/freefall, MIT):
// a dense luma grid decides whether a frame changed, frames live in a small
// ring with sequence numbers and timestamps, pointer coordinates are mapped
// to logical points rather than backing pixels, and commands become OS events
// through pure functions so dry-run and tests see exactly what live input
// would post.
//
// See docs/design/screen-control-go.md for the full design.
//
// This package is pure Go and has no OS dependencies. Platform input and
// capture live behind the InputBackend and Grabber interfaces
// (internal/screen/mac is the macOS backend); the CLI backends in
// internal/tool remain the fallback.
package screen
