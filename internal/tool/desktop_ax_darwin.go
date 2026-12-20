//go:build darwin

package tool

import (
	stdimage "image"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

// desktopStaticTextValueCap bounds the walk size for which unnamed static
// texts get their value read (read-only displays such as a result field).
const desktopStaticTextValueCap = 80

func init() {
	registerDesktopAXHooks(desktopAXHooks{
		Walk:       desktopAXWalkDarwin,
		FindPID:    mac.FindPID,
		GrabWindow: desktopGrabWindowDarwin,
	})
}

// desktopAXWalkDarwin walks a process through the native bridge and keeps the
// element handles (the snapshot) for background actions. pid 0 = frontmost.
// ok=false falls back to the JXA walker.
func desktopAXWalkDarwin(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool) {
	if !mac.Permissions().Accessibility {
		desktopAXSetLastError("Accessibility permission not granted")
		return desktopFrontmostInfo{}, nil, false
	}
	// Chromium and Electron nest their web content deep: the page of a Chrome
	// --app window has its AXWebArea at depth 9 and its buttons and fields at
	// depth 11, a dialog's buttons two levels deeper (measured live;
	// screen-eval saw the planner click blind with the default 8 and lose a
	// dialog's buttons at 12). The native walk is ~20-50 ms regardless of
	// depth (the node and time caps bound it), so the floor costs nothing,
	// while the JXA fallback keeps the caller's depth for its per-round-trip
	// cost.
	if maxDepth < nativeMinDepth {
		maxDepth = nativeMinDepth
	}
	opts := mac.AXOptions{
		MaxDepth: maxDepth,
		MaxNodes: desktopWalkMaxNodes,
		ChildCap: desktopWalkChildCap,
		Budget:   desktopWalkBudget(),
	}
	snap, err := mac.AXTreeSnapshot(pid, opts)
	if err != nil {
		desktopAXSetLastError(err.Error())
		debug.Log("screen", "native accessibility walk (pid %d) unavailable: %v", pid, err)
		return desktopFrontmostInfo{}, nil, false
	}
	info := desktopInfoFromAX(snap.Result)
	// Text fields carry their content (a few attribute reads, never for
	// secure fields) so the list shows what a field holds; so does an unnamed
	// static text (a read-only display) while the walk stays small.
	for i := range info.Elements {
		e := &info.Elements[i]
		if e.Secure {
			continue
		}
		if !desktopIsTextRole(e.Role) && !(e.Role == "AXStaticText" && e.Label == "" && len(info.Elements) <= desktopStaticTextValueCap) {
			continue
		}
		if v, verr := snap.Value(i); verr == nil {
			e.Value = v
			// The bridge falls back to the value for a label; a text area's
			// content is not its name.
			if desktopIsTextRole(e.Role) && e.Label != "" && (v == e.Label || strings.HasPrefix(v, strings.TrimSuffix(e.Label, "\u2026"))) {
				e.Label = ""
			}
		}
	}
	if d, ok := nativeMainDisplay(); ok {
		cacheDesktopPrimarySize(int(d.WidthPt), int(d.HeightPt), d.Scale)
	}
	return info, snap, true
}

// desktopGrabWindowDarwin captures one window of a process through
// ScreenCaptureKit's window filter: the compositor renders an occluded
// window and nothing is raised. The frame the capture used comes back with
// the picture (the walk's, else the window's own bounds).
func desktopGrabWindowDarwin(pid int, title string, r screen.Rect, maxEdge int) (stdimage.Image, screen.Rect, error) {
	pix, w, h, stride, used, err := mac.GrabWindow(pid, title, r, maxEdge)
	if err != nil {
		return nil, screen.Rect{}, err
	}
	img := stdimage.NewNRGBA(stdimage.Rect(0, 0, w, h))
	copy(img.Pix, pix[:w*h*4])
	if stride != w*4 {
		// Stride-padded buffer: repack row by row.
		for y := 0; y < h; y++ {
			copy(img.Pix[y*w*4:(y+1)*w*4], pix[y*stride:y*stride+w*4])
		}
	}
	return img, used, nil
}
