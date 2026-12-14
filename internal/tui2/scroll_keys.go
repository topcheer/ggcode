package tui2

import (
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// bindDialogScrollKeys lets a ScrollBody dialog scroll from the keyboard
// (↑/↓, j/k, PgUp/PgDn, Space, Home/End, g/G) while preserving the dialog's
// original key handler (Esc/close).
func bindDialogScrollKeys(dlg *widgets.Dialog) {
	if dlg == nil || dlg.Scroll == nil {
		return
	}
	orig := dlg.Root.KeyFunc
	page := func() int {
		h := dlg.Scroll.Node.Bounds.H - 1
		if h < 1 {
			h = 5
		}
		return h
	}
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if dlg.Scroll.MaxOffset() <= 0 {
			if orig != nil {
				return orig(n, ev)
			}
			return false
		}
		switch ev.Key {
		case core.KeyDown:
			dlg.Scroll.ScrollBy(1)
			return true
		case core.KeyUp:
			dlg.Scroll.ScrollBy(-1)
			return true
		case core.KeyPgDn:
			dlg.Scroll.ScrollBy(page())
			return true
		case core.KeyPgUp:
			dlg.Scroll.ScrollBy(-page())
			return true
		case core.KeyHome:
			dlg.Scroll.ScrollToTop()
			return true
		case core.KeyEnd:
			dlg.Scroll.ScrollToBottom()
			return true
		case core.KeySpace:
			dlg.Scroll.ScrollBy(page())
			return true
		case core.KeyRune:
			if ev.Mods == 0 {
				switch ev.Rune {
				case 'j':
					dlg.Scroll.ScrollBy(1)
					return true
				case 'k':
					dlg.Scroll.ScrollBy(-1)
					return true
				case ' ':
					dlg.Scroll.ScrollBy(page())
					return true
				case 'g':
					dlg.Scroll.ScrollToTop()
					return true
				case 'G':
					dlg.Scroll.ScrollToBottom()
					return true
				}
			}
		}
		if orig != nil {
			return orig(n, ev)
		}
		return false
	}
}
