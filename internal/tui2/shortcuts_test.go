package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestCycleReasoningEffortShortcutAndPalette(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	New(Options{App: app, SessionName: "effort", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	sim.InjectKey(tcell.KeyCtrlG, 0, 0)
	waitForUI(t, app, "ctrl+g sets low effort", func() bool { return backend.effort == "low" })
	waitText(t, app, sim, "Reasoning effort: low")

	sim.InjectKey(tcell.KeyCtrlG, 0, 0)
	waitForUI(t, app, "second ctrl+g sets medium effort", func() bool { return backend.effort == "medium" })
	waitText(t, app, sim, "Reasoning effort: medium")

	openPaletteCommand(t, sim, app, "cycle reasoning effort")
	waitForUI(t, app, "palette cycles effort to high", func() bool { return backend.effort == "high" })
	waitText(t, app, sim, "Reasoning effort: high")

	// One more cycle wraps back to auto (empty string).
	sim.InjectKey(tcell.KeyCtrlG, 0, 0)
	waitForUI(t, app, "effort wraps to auto", func() bool { return backend.effort == "" })
	waitText(t, app, sim, "Reasoning effort: auto (adaptive)")
}

func TestAltArrowCyclesSessionsAndModalGuard(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "One", Backend: &fakeBackend{},
		Sessions: []SessionSummary{
			{ID: "s1", Title: "One", Detail: "demo"},
			{ID: "s2", Title: "Two", Detail: "demo"},
			{ID: "s3", Title: "Three", Detail: "demo"},
		},
		ActiveSessionID: "s1",
	})
	startRun(t, app)
	waitText(t, app, sim, "One")

	sim.InjectKey(tcell.KeyDown, 0, tcell.ModAlt)
	waitForUI(t, app, "alt+down moves to second session", func() bool { return sh.activeSess == "s2" })
	waitText(t, app, sim, "Switched to Two")

	sim.InjectKey(tcell.KeyDown, 0, tcell.ModAlt)
	waitForUI(t, app, "alt+down moves to third session", func() bool { return sh.activeSess == "s3" })

	sim.InjectKey(tcell.KeyDown, 0, tcell.ModAlt)
	waitForUI(t, app, "alt+down wraps to first session", func() bool { return sh.activeSess == "s1" })

	sim.InjectKey(tcell.KeyUp, 0, tcell.ModAlt)
	waitForUI(t, app, "alt+up wraps to last session", func() bool { return sh.activeSess == "s3" })

	// Global keymap shortcuts must not switch sessions behind a modal.
	sim.InjectKey(tcell.KeyCtrlP, 0, 0)
	waitText(t, app, sim, "Commands")
	sim.InjectKey(tcell.KeyDown, 0, tcell.ModAlt)
	time.Sleep(40 * time.Millisecond)
	if got := uiEval(t, app, func() string { return sh.activeSess }); got != "s3" {
		t.Fatalf("alt+down switched sessions behind palette: %s", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Commands")
}

func TestAltETogglesNewestExpandableRow(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "expand", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{
			Kind: EntryTool,
			Tool: ToolState{Name: "read_file", Args: `{"path":"README.md"}`, Result: "hello"},
		}, true)
		return true
	})
	waitText(t, app, sim, "TOOL · read_file")

	sim.InjectKey(tcell.KeyRune, 'e', tcell.ModAlt)
	waitForUI(t, app, "alt+e expands latest tool row", func() bool {
		return len(sh.entries) == 1 && sh.entries[0].Tool.Expanded
	})
	text := waitText(t, app, sim, "args")
	if !strings.Contains(text, "hello") {
		t.Fatalf("expanded tool row missing result:\n%s", text)
	}
	waitText(t, app, sim, "Expanded read_file row")

	sim.InjectKey(tcell.KeyRune, 'e', tcell.ModAlt)
	waitForUI(t, app, "second alt+e collapses tool row", func() bool {
		return len(sh.entries) == 1 && !sh.entries[0].Tool.Expanded
	})
	waitNoText(t, app, sim, "args")
	waitText(t, app, sim, "Collapsed read_file row")
}
