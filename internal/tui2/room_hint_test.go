package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/textutil"
)

// The hint's keys are found as the first token of every "·" segment, in the
// English hints and in the translations (the key stays first); the runs join
// back to the exact hint.
func TestRoomHintRunsSplitKeysFromWords(t *testing.T) {
	const hint = "Tab agent · enter open · x close · c catch up · Alt+B board · Ctrl+P commands · Shift+Enter newline"
	keys := hintKeys(hint)
	if got := strings.Join(keys, "|"); got != "Tab|enter|x|c|Alt+B|Ctrl+P|Shift+Enter" {
		t.Fatalf("keys = %s", got)
	}
	for _, tr := range []string{
		"Tab 选 agent · enter 打开 · x 关闭 · c 进度 · Alt+B board · Ctrl+P 命令 · Shift+Enter 换行",
		"Tab 切换 · Enter 补全 · Esc 关闭",
		"Tab Agent · enter öffnen · x schließen · c Stand · Alt+B Board · Ctrl+P Befehle · Shift+Enter neue Zeile",
	} {
		var joined strings.Builder
		var keys []string
		for _, r := range roomHintRuns(tr) {
			joined.WriteString(r.Text)
			if r.Key {
				keys = append(keys, r.Text)
			}
		}
		if joined.String() != tr {
			t.Fatalf("runs do not join back: %q", joined.String())
		}
		if len(keys) == 0 || keys[0] != "Tab" {
			t.Fatalf("%q: keys = %v", tr, keys)
		}
	}
	// A segment that does not start with a key keeps its words as one run.
	if runs := roomHintRuns("回车 打开"); len(runs) != 1 || runs[0].Key || runs[0].Text != "回车 打开" {
		t.Fatalf("non-key segment: %+v", runs)
	}
}

func hintKeys(hint string) []string {
	var keys []string
	for _, r := range roomHintRuns(hint) {
		if r.Key {
			keys = append(keys, r.Text)
		}
	}
	return keys
}

// A narrow status bar drops whole trailing segments, never half a segment.
func TestRoomHintFitDropsWholeTrailingSegments(t *testing.T) {
	const hint = "Tab agent · enter open · Alt+B board"
	if got := roomHintFit(hint, 200); got != hint {
		t.Fatalf("wide enough: %q", got)
	}
	two := "Tab agent · enter open "
	if got := roomHintFit(hint, textutil.Width(two)); got != "Tab agent · enter open" {
		t.Fatalf("room for two segments: %q", got)
	}
	if got := roomHintFit(hint, 4); got != "" {
		t.Fatalf("room for nothing: %q", got)
	}
}

// Tab into the AGENTS list lights the first block at once and lights "Tab" in
// the hints; the keyboard highlight is the mouse hover's (same background).
func TestRoomViewTabLightsTheListAndTheHint(t *testing.T) {
	old := roomHintFlashTTL
	roomHintFlashTTL = 300 * time.Millisecond
	t.Cleanup(func() { roomHintFlashTTL = old })
	v, app, sim, _ := newRoomView(t, roomTestSnapshot())
	text := waitText(t, app, sim, "AGENTS")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab focuses the list, first block selected, hint lit", func() bool {
		return app.Focused() == v.agents && v.SelectedAgent() == "room" && v.flashKey == "tab"
	})

	// The keys of the status hint are in the accent colour, the words between
	// them muted: "Tab" is lit, "选" (zh hint) is not.
	row := roomRowContaining(text, "Tab 选 agent")
	if row < 0 {
		t.Fatalf("status hint not rendered:\n%s", text)
	}
	line := strings.Split(text, "\n")[row]
	tabX, wordX := roomCol(line, "Tab"), roomCol(line, "选")
	if tabX < 0 || wordX < 0 {
		t.Fatalf("hint cells not found on %q", line)
	}
	tabFg := roomCellFg(sim, tabX, row)
	wordFg := roomCellFg(sim, wordX, row)
	if tabFg != tcell.PaletteColor(75) || tabFg == wordFg {
		t.Fatalf("hint keys must be accent and the words muted: Tab=%v 选=%v\n%s", tabFg, wordFg, line)
	}
	// While lit, the key is bold on the hover background (the frame that
	// paints it follows the key event); after the flash it settles back on
	// the panel like the words.
	deadline := time.Now().Add(2 * time.Second)
	var tabBg, wordBg tcell.Color
	for time.Now().Before(deadline) {
		_, tabBg = roomCellColorBg(sim, tabX, row)
		_, wordBg = roomCellColorBg(sim, wordX, row)
		if tabBg != wordBg {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tabBg == wordBg {
		t.Fatalf("the lit key must carry the hover background: bg=%v (panel %v)", tabBg, wordBg)
	}
	waitForUI(t, app, "the flash expires", func() bool { return v.flashKey == "" })
	deadline = time.Now().Add(2 * time.Second)
	var tabBgAfter tcell.Color
	for time.Now().Before(deadline) {
		_, tabBgAfter = roomCellColorBg(sim, tabX, row)
		if tabBgAfter == wordBg {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tabBgAfter != wordBg {
		t.Fatalf("after the flash the key is back on the panel: bg=%v want %v", tabBgAfter, wordBg)
	}

	// Keyboard selection and mouse hover paint the same block background.
	// The alpha block's first row in the sidebar (the stream also mentions
	// @alpha): the line with the sidebar border and the name.
	lines := strings.Split(text, "\n")
	alphaY, x := -1, -1
	for i, line := range lines {
		if strings.Contains(line, "▌") && strings.Contains(line, "alpha") {
			alphaY, x = i, roomCol(line, "▌")+2
			break
		}
	}
	if alphaY < 0 || x < 2 {
		t.Fatalf("alpha block not rendered:\n%s", text)
	}
	setState := func(hover, sel int) {
		uiEval(t, app, func() bool { v.hover, v.sel = hover, sel; v.agents.MarkDirty(); app.RequestRender(); return true })
		time.Sleep(60 * time.Millisecond)
	}
	setState(1, 2)
	_, hoverBg := roomCellColorBg(sim, x, alphaY)
	setState(2, 1)
	_, selBg := roomCellColorBg(sim, x, alphaY)
	if hoverBg == tcell.ColorDefault || hoverBg != selBg {
		t.Fatalf("hover bg %v != keyboard-selected bg %v", hoverBg, selBg)
	}
}

// The second x closes the agent and the strip says which one, then clears.
func TestRoomViewCloseSaysWhichAgentWasClosed(t *testing.T) {
	old := roomCloseDoneTTL
	roomCloseDoneTTL = 300 * time.Millisecond
	t.Cleanup(func() { roomCloseDoneTTL = old })
	v, app, sim, cb := newRoomView(t, roomTestSnapshot())
	waitText(t, app, sim, "AGENTS")
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "list focused", func() bool { return app.Focused() == v.agents })
	sim.InjectKeyBytes([]byte("x"))
	roomWaitText(t, app, sim, "再按 x 关闭 room")
	sim.InjectKeyBytes([]byte("x"))
	waitForUI(t, app, "the second x closes room and lights x", func() bool {
		return cb.has("close", "room") && v.closedName == "room" && v.flashKey == "x"
	})
	roomWaitText(t, app, sim, "已关闭 room")
	roomWaitNoText(t, app, sim, "再按")
	waitForUI(t, app, "the closed notice expires", func() bool { return v.closedName == "" })
}

func roomCellFg(sim tcell.SimulationScreen, x, y int) tcell.Color {
	_, fg := roomCellColor(sim, x, y)
	return fg
}

func roomCellColorBg(sim tcell.SimulationScreen, x, y int) (rune, tcell.Color) {
	r, _, style, _ := sim.GetContent(x, y)
	_, bg, _ := style.Decompose()
	return r, bg
}

// roomCol is the screen column of sub in a screenText line (one char per
// column, wide glyphs padded), or -1; a byte index would miscount CJK.
func roomCol(line, sub string) int {
	runes, want := []rune(line), []rune(sub)
	for i := 0; i+len(want) <= len(runes); i++ {
		if string(runes[i:i+len(want)]) == sub {
			return i
		}
	}
	return -1
}
