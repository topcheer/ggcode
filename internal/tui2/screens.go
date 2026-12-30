package tui2

import (
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// Screens shows one frame at a time under the App root. A frame is a node
// subtree built by its owner: a Shell mounted with Options.FrameHost, or the
// Room view. Several frames can coexist (one per agent, plus the Room) while
// exactly one is attached to the root; the others keep their state (and keep
// running turns in the background) but are detached from the tree, so they
// are neither laid out nor drawn.
type Screens struct {
	app     *opentui.App
	frames  []*core.Node
	current *core.Node
}

// NewScreens returns a screen switcher for the app.
func NewScreens(app *opentui.App) *Screens {
	return &Screens{app: app}
}

// Register remembers a frame without showing it. It is idempotent.
func (sc *Screens) Register(frame *core.Node) {
	if frame == nil {
		return
	}
	for _, f := range sc.frames {
		if f == frame {
			return
		}
	}
	sc.frames = append(sc.frames, frame)
}

// Show makes frame the only frame under the root and requests a render.
func (sc *Screens) Show(frame *core.Node) {
	sc.Register(frame)
	root := sc.app.Root()
	for _, f := range sc.frames {
		if f != frame && f.ParentNode == root {
			root.RemoveChild(f)
		}
	}
	if frame.ParentNode != root {
		root.AddChild(frame)
	}
	sc.current = frame
	sc.app.RequestRender()
}

// Current returns the shown frame (nil when none).
func (sc *Screens) Current() *core.Node { return sc.current }

// IsCurrent reports whether frame is the shown one.
func (sc *Screens) IsCurrent(frame *core.Node) bool { return sc.current == frame }

// Remove forgets a frame and detaches it from the root. When it was the
// current one the caller chooses the next screen with Show.
func (sc *Screens) Remove(frame *core.Node) {
	for i, f := range sc.frames {
		if f != frame {
			continue
		}
		sc.frames = append(sc.frames[:i], sc.frames[i+1:]...)
		break
	}
	root := sc.app.Root()
	if frame.ParentNode == root {
		root.RemoveChild(frame)
	}
	if sc.current == frame {
		sc.current = nil
	}
	sc.app.RequestRender()
}
