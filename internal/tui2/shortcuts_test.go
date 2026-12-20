package tui2

import (
	"fmt"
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
			{ID: "s1", Title: "One", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "s2", Title: "Two", Detail: "demo", UpdatedAt: time.Now()},
			{ID: "s3", Title: "Three", Detail: "demo", UpdatedAt: time.Now()},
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
	// Tall enough that the expanded 20-line row stays fully on screen.
	sim := newSim(t, 100, 44)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "expand", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeAfterRun(t, app, sim, 100, 44)

	// The body exceeds the 12-line preview, so the tail ("line-20") is only
	// visible once the row is expanded.
	var body strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&body, "line-%02d\n", i)
	}
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{
			Kind: EntryTool,
			Tool: ToolState{Name: "read_file", Args: `{"path":"README.md"}`, Result: body.String()},
		}, true)
		return true
	})
	waitText(t, app, sim, "Read README.md")
	waitNoText(t, app, sim, "line-20")

	sim.InjectKey(tcell.KeyRune, 'e', tcell.ModAlt)
	waitForUI(t, app, "alt+e expands latest tool row", func() bool {
		return len(sh.entries) == 1 && sh.entries[0].Tool.Expanded
	})
	waitText(t, app, sim, "README.md \u00b7 20 lines")
	waitText(t, app, sim, "line-20")
	waitText(t, app, sim, "Expanded Read README.md row")

	sim.InjectKey(tcell.KeyRune, 'e', tcell.ModAlt)
	waitForUI(t, app, "second alt+e collapses tool row", func() bool {
		return len(sh.entries) == 1 && !sh.entries[0].Tool.Expanded
	})
	waitNoText(t, app, sim, "line-20")
	waitText(t, app, sim, "line-01")
	waitText(t, app, sim, "Collapsed Read README.md row")
}

func TestShiftTabInsideModalTraversesFocusInsteadOfCyclingMode(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	sh := New(Options{App: app, SessionName: "modal", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "SUPERVISED")

	// Open the delete confirmation modal: shift+tab must move focus between
	// its keyboard-focusable buttons instead of cycling the permission mode.
	openPaletteCommand(t, sim, app, "delete current session")
	waitForUI(t, app, "delete modal open with cancel focused", func() bool {
		return sh.deleteSess != nil && app.Focused() != nil && app.Focused().ID == "delete.cancel"
	})
	beforeFocusID := uiEval(t, app, func() string { return app.Focused().ID })
	sim.InjectKey(tcell.KeyBacktab, 0, 0)
	waitForUI(t, app, "shift+tab moved focus inside modal", func() bool {
		return app.Focused() != nil && app.Focused().ID != beforeFocusID && sh.deleteSess != nil
	})
	if got := uiEval(t, app, func() string { return sh.modeText.Value }); got != "SUPERVISED" {
		t.Fatalf("mode changed behind modal: %s", got)
	}
	if got := uiEval(t, app, func() string { return backend.info.Mode }); got != "supervised" {
		t.Fatalf("backend mode changed behind modal: %s", got)
	}
	// Esc still closes the modal and restores composer focus.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Delete session")
	waitForUI(t, app, "composer focus restored", func() bool {
		return app.Focused() == sh.composer.Node
	})
	// Outside a modal shift+tab still cycles the permission mode.
	sim.InjectKey(tcell.KeyBacktab, 0, 0)
	waitForUI(t, app, "shift+tab cycles mode outside modal", func() bool {
		return backend.info.Mode == "bypass" && sh.modeText.Value == "BYPASS"
	})
}

func TestKeyboardButtonActivationInDeleteDialog(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "keys", Backend: &fakeBackend{},
		Sessions:        []SessionSummary{{ID: "k1", Title: "Keys", Detail: "demo", UpdatedAt: time.Now()}},
		ActiveSessionID: "k1",
	})
	startRun(t, app)
	waitText(t, app, sim, "Keys")
	openPaletteCommand(t, sim, app, "delete current session")
	waitForUI(t, app, "delete dialog cancel button focused", func() bool {
		return sh.deleteSess != nil && app.Focused() != nil && app.Focused().ID == "delete.cancel"
	})
	// Tab one step at a time until the Delete button is focused.
	focusedID := ""
	for i := 0; i < 6; i++ {
		focusedID = uiEval(t, app, func() string {
			if app.Focused() == nil {
				return ""
			}
			return app.Focused().ID
		})
		if focusedID == "delete.confirm" {
			break
		}
		prev := focusedID
		sim.InjectKey(tcell.KeyTab, 0, 0)
		waitForUI(t, app, "tab moves focus between dialog controls", func() bool {
			return app.Focused() != nil && app.Focused().ID != prev
		})
	}
	if focusedID != "delete.confirm" {
		t.Fatalf("never focused Delete button, last %q", focusedID)
	}
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if uiEval(t, app, func() bool {
			return sh.deleteSess == nil && len(sh.sessions) == 1 && sh.sessions[0].Title == "New session"
		}) {
			break
		}
		if time.Now().After(deadline) {
			state := uiEval(t, app, func() string {
				fid := ""
				if app.Focused() != nil {
					fid = app.Focused().ID
				}
				return fmt.Sprintf("focus=%s deleteSess=%v sessions=%+v active=%s status=%s", fid, sh.deleteSess != nil, sh.sessions, sh.activeSess, sh.statusText.Value)
			})
			t.Fatalf("enter did not activate Delete button: %s", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAltHomeEndJumpsTranscript(t *testing.T) {
	msgs := make([]Message, 0, 40)
	for i := 0; i < 40; i++ {
		msgs = append(msgs, Message{
			Role: "assistant",
			Text: "row with enough words to wrap across several lines in the transcript viewport for scrolling tests " + string(rune('A'+i%26)),
		})
	}
	sim := newSim(t, 100, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "scroll", Backend: &fakeBackend{}, Messages: msgs})
	startRun(t, app)
	waitForUI(t, app, "starts scrolled to bottom", func() bool {
		return sh.list.Offset() > 0 && sh.list.Offset() == sh.list.MaxOffset()
	})
	sim.InjectKey(tcell.KeyHome, 0, tcell.ModAlt)
	waitForUI(t, app, "alt+home jumps to top", func() bool { return sh.list.Offset() == 0 })
	sim.InjectKey(tcell.KeyEnd, 0, tcell.ModAlt)
	waitForUI(t, app, "alt+end jumps to bottom", func() bool {
		return sh.list.Offset() == sh.list.MaxOffset() && sh.list.MaxOffset() > 0
	})
}
