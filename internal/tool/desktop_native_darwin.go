//go:build darwin

package tool

import (
	"time"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// Native desktop backends (internal/screen/mac, cgo). Each helper reports
// handled=false when the bridge is unavailable (CGO_ENABLED=0 stub) or the
// Accessibility permission is not granted, so the caller keeps its existing
// swift/osascript path as the fallback. The platform-independent planners
// (nativePostEvents, nativeCommand, nativeDesktopAction, ...) live in
// desktop_native_common.go.

// nativeInput returns the in-process CGEvent backend when usable.
func nativeInput() screen.InputBackend {
	if !mac.Permissions().Accessibility {
		return nil
	}
	return mac.NewInput()
}

// nativeMainDisplay returns the primary display geometry from the bridge.
func nativeMainDisplay() (screen.DisplayGeometry, bool) {
	d, err := mac.MainDisplay()
	if err != nil || d.WidthPt <= 0 || d.HeightPt <= 0 {
		return screen.DisplayGeometry{}, false
	}
	return d, true
}

// nativeDisplays keeps `display: N` (N > 1) on the screencapture CLI: the
// in-process per-display crop has only been verified on the single-display
// path here, so the list reports unavailable until a multi-display Mac run
// confirms it (X11 and Windows take the in-process route).
func nativeDisplays() ([]screen.DisplayGeometry, bool) { return nil, false }

// nativeKeyComboEvents plans a key chord in-process when every key name is
// known to the macOS key table. ok=false keeps the legacy AppleScript path
// (literal keystrokes, unknown-key error messages).
func nativeKeyComboEvents(parts []string) ([]screen.Event, bool) {
	if len(parts) == 0 {
		return nil, false
	}
	keys := make([]string, 0, len(parts))
	for _, p := range parts {
		k := screen.NormalizeKey(p)
		if k == "" {
			return nil, false
		}
		if _, ok := mac.KeyCode(k); !ok {
			return nil, false
		}
		keys = append(keys, k)
	}
	evs, err := screen.PlanEvents(screen.Command{Verb: "press", Keys: keys}, nil, &screen.HeldState{})
	if err != nil {
		return nil, false
	}
	return evs, true
}

// nativeMinDepth is the depth floor of the native accessibility walk.
// Electron apps nest their web content deeper than Chrome's: ZCode's settings
// page exposes its web area at 14 and its buttons at 22 (measured live; at
// the earlier floor of 14 the walk was cut at the web area and nothing was
// pressable), while the walk stays ~100 ms at that depth (the node and time
// caps bound it).
const nativeMinDepth = 24

// desktopWalkBudget is the native walk's time budget.
func desktopWalkBudget() time.Duration {
	return time.Duration(desktopWalkBudgetMs) * time.Millisecond
}

// desktopInfoFromAX converts a bridge walk into the tool's element list;
// element i keeps index i as its handle (AX) for background actions.
func desktopInfoFromAX(res mac.AXTreeResult) desktopFrontmostInfo {
	els := make([]desktopElement, 0, len(res.Elements))
	for i, el := range res.Elements {
		els = append(els, desktopElement{
			Role: el.Role, Label: el.Label,
			X: el.X, Y: el.Y, W: el.W, H: el.H,
			Depth: el.Depth, Enabled: el.Enabled, Path: el.Path, Interactive: el.Interactive,
			Actions: el.Actions, Secure: el.Secure, AX: i,
		})
	}
	return desktopFrontmostInfo{App: res.App, Window: res.Window, Elements: els, Truncated: res.Truncated, Truncation: res.TruncatedReason}
}

// desktopFrontmostElementsNative walks the frontmost app's accessibility tree
// through the native bridge, keeping the element handles for background
// actions. ok=false falls back to the JXA walker.
func desktopFrontmostElementsNative(maxDepth int) (desktopFrontmostInfo, bool) {
	if !mac.Permissions().Accessibility {
		return desktopFrontmostInfo{}, false
	}
	// Chromium and Electron nest their web content deep: the page of a Chrome
	// --app window has its AXWebArea at depth 9 and its buttons and fields at
	// depth 11, a dialog's buttons two levels deeper (measured live;
	// screen-eval saw the planner click blind with the default 8 and lose a
	// dialog's buttons at 12). The native walk is ~20-50 ms regardless of
	// depth (the node and time caps bound it), so the floor costs nothing,
	// while the JXA fallback keeps the caller's depth for its per-round-trip
	// cost.
	info, snap, ok := desktopAXWalkDarwin(0, maxDepth)
	if !ok {
		return desktopFrontmostInfo{}, false
	}
	setDesktopAXSnapshot(snap, info.App)
	return info, true
}
