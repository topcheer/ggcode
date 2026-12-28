package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// TestRoomViewSlashCompletionStrip: the Room composer completes commands in
// the strip through the host's OnSlashSuggest - ▲▼ move, Tab applies the
// whole line (and the next word's suggestions follow), Esc closes the strip
// for that text, Enter submits the typed text as it is.
func TestRoomViewSlashCompletionStrip(t *testing.T) {
	cb := &roomCallbacks{}
	sim := newSim(t, roomTestW, roomTestH)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	// A stub with the shell's shape: the last word narrows the list.
	suggest := func(text string) []SlashSuggestion {
		narrow := func(list []SlashSuggestion) []SlashSuggestion {
			words := strings.Fields(text)
			partial := ""
			if !strings.HasSuffix(text, " ") && len(words) > 0 {
				partial = strings.ToLower(words[len(words)-1])
			}
			var out []SlashSuggestion
			for _, c := range list {
				w := strings.ToLower(strings.TrimSpace(c.Name))
				if i := strings.LastIndexAny(w, " \t"); i >= 0 {
					w = w[i+1:]
				}
				if strings.HasPrefix(w, partial) {
					out = append(out, c)
				}
			}
			return out
		}
		switch {
		case strings.HasPrefix(text, "/agent spawn"), strings.HasPrefix(text, "/agent close"):
			return nil
		case strings.HasPrefix(text, "/agent "):
			return narrow([]SlashSuggestion{{Name: "/agent spawn ", Desc: "new agent"}, {Name: "/agent close ", Desc: "close an agent"}})
		case strings.HasPrefix("/agent", strings.ToLower(text)):
			return narrow([]SlashSuggestion{{Name: "/agent ", Desc: "spawn an agent"}, {Name: "/agents ", Desc: "subagent panel"}})
		}
		return nil
	}
	v := NewRoomView(RoomViewOptions{
		App:            app,
		OnSay:          func(text string) { cb.record("say", text) },
		OnSlashSuggest: suggest,
	})
	v.Update(roomTestSnapshot())
	NewScreens(app).Show(v.Frame())
	roomRunAtSizeWH(t, app, sim, v.Frame(), roomTestW, roomTestH)
	v.Focus()
	sim.InjectKeyBytes([]byte("/ag"))
	waitForUI(t, app, "the strip shows the command candidates", func() bool {
		return v.slash.active && len(v.slash.matches) == 2 && v.slash.idx == 0 && v.stripH == 1
	})
	roomWaitText(t, app, sim, "/agent")
	// Down moves the highlight, Up back; Tab applies the whole line.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down moves the highlight", func() bool { return v.slash.idx == 1 })
	sim.InjectKey(tcell.KeyUp, 0, 0)
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab applies the line and the next words follow", func() bool {
		return v.composer.Value() == "/agent " && v.slash.active && len(v.slash.matches) == 2 && v.slash.matches[0].Name == "/agent spawn "
	})
	// Esc closes the strip for exactly this text; typing on reopens it.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "Esc closes the strip and keeps the text", func() bool {
		return !v.slash.active && v.stripH == 0 && v.composer.Value() == "/agent "
	})
	sim.InjectKeyBytes([]byte("s"))
	waitForUI(t, app, "a changed text reopens the strip, narrowed", func() bool {
		return v.slash.active && len(v.slash.matches) == 1 && v.composer.Value() == "/agent s"
	})
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab applies spawn; nothing follows, the strip closes", func() bool {
		return v.composer.Value() == "/agent spawn " && !v.slash.active && v.stripH == 0
	})
	// Enter submits the typed text (the host decides what a slash does).
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "Enter submits the typed text", func() bool {
		return cb.has("say", "/agent spawn") && v.composer.Value() == ""
	})
	// A text without suggestions shows no strip.
	sim.InjectKeyBytes([]byte("/nope "))
	waitForUI(t, app, "no suggestion, no strip", func() bool { return !v.slash.active && v.stripH == 0 })
}
