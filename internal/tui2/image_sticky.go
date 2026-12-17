package tui2

import (
	"sync"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/imageproto"
)

// stickyImageScreen keeps native inline images alive across tcell redraws.
//
// opentui writes native images after screen.Show() and wraps the write with
// LockRegion(true) / LockRegion(false). tcell's UnlockCell marks every cell
// dirty, so on the next Show those cells are redrawn and erase inline image
// protocols (iTerm2/Sixel) that live in the cell grid — the image flashes once
// and disappears. This wrapper keeps the image node region locked until the
// image moves or disappears, then unlocks it just before Show so the old
// pixels get repainted.
type stickyImageScreen struct {
	tcell.Screen

	mu      sync.Mutex
	locked  map[imageRectKey]struct{}
	active  []core.Rect
	rectsFn func() []core.Rect
}

type imageRectKey struct {
	x, y, w, h int
}

func newStickyImageScreen(screen tcell.Screen) *stickyImageScreen {
	if screen == nil {
		return nil
	}
	return &stickyImageScreen{
		Screen: screen,
		locked: make(map[imageRectKey]struct{}),
	}
}

// newStickyAppScreen creates the production tcell screen for protocols whose
// images are erased by ordinary cell redraws. Other protocols keep the raw
// screen path (Kitty placements persist independently of cells).
func newStickyAppScreen(protocol imageproto.Protocol) (tcell.Screen, *stickyImageScreen) {
	if protocol != imageproto.ITerm2 && protocol != imageproto.Sixel {
		return nil, nil
	}
	raw, err := tcell.NewScreen()
	if err != nil {
		return nil, nil
	}
	sticky := newStickyImageScreen(raw)
	return sticky, sticky
}

// LockRegion intercepts opentui's lock/unlock pair. Locks are widened to the
// whole image node rect (opentui locks only the fitted pixel rect) and
// persist; unlocks are deferred until the next Show() no longer needs that
// node rect. A repeat lock for an already-locked rect means the image payload
// is being rewritten (zoom/rotate/switch): unlock and repaint the old pixels
// before locking again.
func (s *stickyImageScreen) LockRegion(x, y, w, h int, lock bool) {
	if s == nil || s.Screen == nil || w <= 0 || h <= 0 {
		return
	}
	if !lock {
		return
	}
	s.mu.Lock()
	target := imageRectKey{x: x, y: y, w: w, h: h}
	bestArea := 0
	for _, r := range s.active {
		if x < r.X || y < r.Y || x+w > r.X+r.W || y+h > r.Y+r.H {
			continue
		}
		if area := r.W * r.H; bestArea == 0 || area < bestArea {
			bestArea = area
			target = imageRectKey{x: r.X, y: r.Y, w: r.W, h: r.H}
		}
	}
	_, rewrite := s.locked[target]
	if rewrite {
		s.Screen.LockRegion(target.x, target.y, target.w, target.h, false)
		delete(s.locked, target)
		s.mu.Unlock()
		// Repaint the unlocked cells to clear the old inline image before
		// the new payload is written by the caller.
		s.Screen.Show()
		s.mu.Lock()
	}
	s.Screen.LockRegion(target.x, target.y, target.w, target.h, true)
	s.locked[target] = struct{}{}
	s.mu.Unlock()
}

// Show releases locks for images that are gone or moved, then redraws. The
// cells that were locked only for the old image become dirty on unlock, so
// the underlying Show repaints them with the current UI content.
func (s *stickyImageScreen) Show() {
	if s == nil || s.Screen == nil {
		return
	}
	var desired []core.Rect
	if s.rectsFn != nil {
		desired = s.rectsFn()
	}
	keep := make(map[imageRectKey]struct{}, len(desired))
	for _, r := range desired {
		if r.W > 0 && r.H > 0 {
			keep[imageRectKey{x: r.X, y: r.Y, w: r.W, h: r.H}] = struct{}{}
		}
	}
	s.mu.Lock()
	s.active = append(s.active[:0], desired...)
	for key := range s.locked {
		if _, ok := keep[key]; ok {
			continue
		}
		s.Screen.LockRegion(key.x, key.y, key.w, key.h, false)
		delete(s.locked, key)
	}
	s.mu.Unlock()
	s.Screen.Show()
}

func (s *stickyImageScreen) lockedCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.locked)
}
