package tui2

import (
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// scrollBoxKeyHandler returns a key handler that scrolls a ScrollBox from the
// keyboard: arrows/↑↓, j/k, PgUp/PgDn, Space, Home/End and g/G. It returns
// false for unrelated keys or when there is no overflow to scroll.
func scrollBoxKeyHandler(scroll *widgets.ScrollBox) func(ev *core.KeyEvent) bool {
	if scroll == nil {
		return nil
	}
	page := func() int {
		h := scroll.Node.Bounds.H - 1
		if h < 1 {
			h = 5
		}
		return h
	}
	return func(ev *core.KeyEvent) bool {
		if scroll.MaxOffset() <= 0 {
			return false
		}
		switch ev.Key {
		case core.KeyDown:
			scroll.ScrollBy(1)
			return true
		case core.KeyUp:
			scroll.ScrollBy(-1)
			return true
		case core.KeyPgDn:
			scroll.ScrollBy(page())
			return true
		case core.KeyPgUp:
			scroll.ScrollBy(-page())
			return true
		case core.KeyHome:
			scroll.ScrollToTop()
			return true
		case core.KeyEnd:
			scroll.ScrollToBottom()
			return true
		case core.KeySpace:
			scroll.ScrollBy(page())
			return true
		case core.KeyRune:
			if ev.Mods == 0 {
				switch ev.Rune {
				case 'j':
					scroll.ScrollBy(1)
					return true
				case 'k':
					scroll.ScrollBy(-1)
					return true
				case ' ':
					scroll.ScrollBy(page())
					return true
				case 'g':
					scroll.ScrollToTop()
					return true
				case 'G':
					scroll.ScrollToBottom()
					return true
				}
			}
		}
		return false
	}
}

// bindDialogScrollKeys lets a ScrollBody dialog scroll from the keyboard
// while preserving the dialog's original key handler (Esc/close).
func bindDialogScrollKeys(dlg *widgets.Dialog) {
	if dlg == nil || dlg.Scroll == nil {
		return
	}
	handle := scrollBoxKeyHandler(dlg.Scroll)
	orig := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if handle != nil && handle(ev) {
			return true
		}
		if orig != nil {
			return orig(n, ev)
		}
		return false
	}
}
