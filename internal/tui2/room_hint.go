package tui2

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
)

// roomHintFlashTTL is how long the hint's key stays lit after the human used
// it (a var so tests can shorten it).
var roomHintFlashTTL = 600 * time.Millisecond

// roomHintRun is one piece of a key hint: a key name ("Tab", "Alt+B",
// "Shift+Enter") or the muted words between the keys.
type roomHintRun struct {
	Text string
	Key  bool
}

// roomHintKeyRE matches the key at the start of a hint segment: an ASCII token
// with optional Ctrl+/Alt+/Shift/ prefixes, ended by a space or the end. Every
// language's hint segment starts with its key ("Tab 选 agent", "x schließen");
// a segment that starts with other words simply gets no key run.
var roomHintKeyRE = regexp.MustCompile(`^((?:(?:Ctrl|Alt|Shift)\+)*[A-Za-z0-9+]+)(?:\s|$)`)

// roomHintRuns splits a hint ("Tab agent · enter open · Alt+B board") into key
// runs and label runs; the runs concatenate back to the hint.
func roomHintRuns(hint string) []roomHintRun {
	var runs []roomHintRun
	rest := hint
	for rest != "" {
		if m := roomHintKeyRE.FindStringSubmatch(rest); len(m) > 1 {
			runs = append(runs, roomHintRun{Text: m[1], Key: true})
			rest = rest[len(m[1]):]
		}
		// The label runs up to the next segment: the words, the separator and
		// the spaces after it.
		i := strings.Index(rest, "·")
		if i < 0 {
			if rest != "" {
				runs = append(runs, roomHintRun{Text: rest})
			}
			break
		}
		i += utf8.RuneLen('·')
		i += len(rest[i:]) - len(strings.TrimLeft(rest[i:], " "))
		if rest[:i] != "" {
			runs = append(runs, roomHintRun{Text: rest[:i]})
		}
		rest = rest[i:]
	}
	return runs
}

// roomHintFit narrows a hint to room cells by dropping whole trailing
// segments ("· Shift+Enter newline" goes before "· Ctrl+P commands"); "" when
// not even the first segment fits.
func roomHintFit(hint string, room int) string {
	if textutil.Width(hint) <= room {
		return hint
	}
	kept := ""
	for _, seg := range strings.Split(hint, "·") {
		cand := seg
		if kept != "" {
			cand = kept + "·" + seg
		}
		if textutil.Width(cand) > room {
			break
		}
		kept = cand
	}
	return strings.TrimRight(kept, " ")
}

// drawHint paints a key hint right-aligned to right: the keys in the accent
// colour, the words between them muted and dim. The key the human just used
// (flashHint) is bold on the hover background for a moment, so the hint shows
// which action the key just took even when the effect is elsewhere.
func (v *RoomView) drawHint(ctx *core.DrawContext, right, y int, hint string) {
	th := v.theme
	x := right - textutil.Width(hint)
	flashing := v.flashKey != "" && time.Now().Before(v.flashUntil)
	for _, r := range roomHintRuns(hint) {
		st := core.Style{Fg: th.Muted, Dim: true, Bg: th.Panel}
		if r.Key {
			st = core.Style{Fg: th.Accent, Bg: th.Panel}
			if flashing && strings.EqualFold(r.Text, v.flashKey) {
				st = core.Style{Fg: th.Accent, Bold: true, Bg: th.Hover}
			}
		}
		x = ctx.Text(x, y, r.Text, st, "")
	}
}

// flashHint lights key up in every hint on the screen until it expires and
// asks for the redraw that clears it.
func (v *RoomView) flashHint(key string) {
	v.flashKey, v.flashUntil = key, time.Now().Add(roomHintFlashTTL)
	if v.app == nil {
		return
	}
	v.app.RequestRender()
	if v.flashTimer != nil {
		v.flashTimer.Stop()
	}
	v.flashTimer = time.AfterFunc(roomHintFlashTTL, func() {
		v.app.Post(func() {
			v.flashKey = ""
			v.app.RequestRender()
		})
	})
}
