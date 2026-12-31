package tui2

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// updateHintRowTexts returns the texts of the dashboard's Update row, or nil
// when the row is absent.
func updateHintRowTexts(sh *Shell) []string {
	for _, row := range sh.sidebarDashboardRows() {
		if len(row.Segments) == 0 || row.Segments[0].Text != sh.trUI("Update") {
			continue
		}
		var texts []string
		for _, sd := range row.Segments {
			texts = append(texts, sd.Text)
		}
		return texts
	}
	return nil
}

// hintOf reads the shell's update hint on the UI thread as "current -> latest".
func hintOf(t *testing.T, app *opentui.App, sh *Shell) [2]string {
	t.Helper()
	return uiEval(t, app, func() [2]string {
		cur, latest := sh.UpdateHint()
		return [2]string{cur, latest}
	})
}

// S6#60: a release the startup check found stays in the sidebar dashboard until
// /update reviews or applies it. The row opens the review; a review that finds
// nothing, a prepared update (the /update apply path and the review's Confirm)
// all clear it.
func TestSidebarUpdateHintRowSetRenderedAndCleared(t *testing.T) {
	sim := newSim(t, 100, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var findsUpdate atomic.Bool
	var applies atomic.Int32
	sh := New(Options{
		App: app, SessionName: "update-hint", Backend: &fakeBackend{},
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.3.311", LatestVersion: "v1.3.312", HasUpdate: findsUpdate.Load()}, nil
		},
		OnUpdateApply: func() (string, error) {
			applies.Add(1)
			return "Update prepared for v1.3.312: restarting", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	if hint := hintOf(t, app, sh); hint[1] != "" {
		t.Fatalf("no check yet, hint = %q -> %q", hint[0], hint[1])
	}
	if row := uiEval(t, app, func() []string { return updateHintRowTexts(sh) }); row != nil {
		t.Fatalf("Update row before any finding: %q", row)
	}

	// The startup check lands its finding from its own goroutine.
	done := make(chan struct{})
	go func() {
		defer close(done)
		sh.SetUpdateHint("v1.3.311", " v1.3.312 ")
	}()
	<-done
	waitForUI(t, app, "hint set", func() bool { _, l := sh.UpdateHint(); return l == "v1.3.312" })
	if hint := hintOf(t, app, sh); hint != [2]string{"v1.3.311", "v1.3.312"} {
		t.Fatalf("hint = %q -> %q, want v1.3.311 -> v1.3.312", hint[0], hint[1])
	}
	screen := waitText(t, app, sim, "v1.3.312")
	if row := uiEval(t, app, func() []string { return updateHintRowTexts(sh) }); len(row) != 2 || row[0] != "Update" || row[1] != " v1.3.312" {
		t.Fatalf("Update row = %q, want [Update, v1.3.312]", row)
	}
	if !strings.Contains(screen, "Update") || rowContaining(screen, "Update") != rowContaining(screen, "v1.3.312") {
		t.Fatalf("the Update row and its version must share a screen row; screen:\n%s", screen)
	}

	// Clicking the row opens the review for that release, without a new check.
	row := settledRowContaining(t, app, sim, "v1.3.312")
	line := strings.Split(uiText(t, app, sim), "\n")[row]
	clickCell(t, sim, strings.Index(line, "Update")+1, row)
	waitText(t, app, sim, "Update Review")
	waitText(t, app, sim, "v1.3.312")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "review closed", func() bool { return sh.updatePanel == nil })
	if hint := hintOf(t, app, sh); hint[1] != "v1.3.312" {
		t.Fatalf("closing the review keeps the hint, got %q -> %q", hint[0], hint[1])
	}

	// /update whose review finds nothing clears the row.
	findsUpdate.Store(false)
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "hint cleared by an empty review", func() bool { return hintOfRaw(sh) == "" })
	waitForUI(t, app, "review open", func() bool { return sh.updatePanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "v1.3.312")
	if row := uiEval(t, app, func() []string { return updateHintRowTexts(sh) }); row != nil {
		t.Fatalf("Update row survived an empty review: %q", row)
	}

	// A review with a finding refreshes the row; its Confirm applies and clears.
	findsUpdate.Store(true)
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "hint back", func() bool { return hintOfRaw(sh) == "v1.3.312" })
	waitText(t, app, sim, "Update Review")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "hint cleared by the applied update", func() bool {
		return applies.Load() == 1 && sh.updatePanel == nil && hintOfRaw(sh) == ""
	})

	// The direct apply path (/update apply) clears it as well.
	sh.SetUpdateHint("v1.3.311", "v1.3.312")
	waitForUI(t, app, "hint set again", func() bool { return hintOfRaw(sh) == "v1.3.312" })
	typeAndEnter(sim, "/update apply")
	waitForUI(t, app, "hint cleared by /update apply", func() bool {
		return applies.Load() == 2 && hintOfRaw(sh) == ""
	})
	if row := uiEval(t, app, func() []string { return updateHintRowTexts(sh) }); row != nil {
		t.Fatalf("Update row survived /update apply: %q", row)
	}
	// An empty latest clears even when a current version rides along.
	sh.SetUpdateHint("v1.3.311", "")
	if hint := hintOf(t, app, sh); hint != [2]string{"", ""} {
		t.Fatalf("an empty latest must clear the whole hint, got %q -> %q", hint[0], hint[1])
	}
}

// hintOfRaw is the hint's latest version, read on the UI thread by waitForUI
// predicates (which already run there).
func hintOfRaw(sh *Shell) string {
	_, latest := sh.UpdateHint()
	return latest
}

// The row label is chrome: a zh shell reads it from the catalog.
func TestSidebarUpdateHintLabelLocalized(t *testing.T) {
	sim := newSim(t, 100, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "update-hint-zh", Backend: &fakeBackend{}, Language: "zh"})
	startRun(t, app)
	waitForUI(t, app, "zh shell ready", func() bool { return sh.composer != nil && sh.composer.Placeholder != "" })
	sh.SetUpdateHint("v1.3.311", "v1.3.312")
	waitForUI(t, app, "hint set", func() bool { return hintOfRaw(sh) == "v1.3.312" })
	row := uiEval(t, app, func() []string { return updateHintRowTexts(sh) })
	if len(row) != 2 || row[0] != "更新" || row[1] != " v1.3.312" {
		t.Fatalf("zh Update row = %q, want [更新, v1.3.312]", row)
	}
}
