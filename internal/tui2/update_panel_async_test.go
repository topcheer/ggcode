package tui2

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

// clickPanelAction runs a list panel action on the UI thread and reports how
// long the handler kept the UI loop busy.
func clickPanelAction(t *testing.T, app *opentui.App, pl *listPanelState, label string) (bool, time.Duration) {
	t.Helper()
	type outcome struct {
		found bool
		took  time.Duration
	}
	res := uiEval(t, app, func() outcome {
		for _, a := range pl.actions {
			if a.Label == nil || a.OnClick == nil || a.Label(pl) != label {
				continue
			}
			start := time.Now()
			a.OnClick(pl)
			return outcome{found: true, took: time.Since(start)}
		}
		return outcome{}
	})
	return res.found, res.took
}

func lastEntryIs(sh *Shell, kind EntryKind, text string) bool {
	if len(sh.entries) == 0 {
		return false
	}
	last := sh.entries[len(sh.entries)-1]
	return last.Kind == kind && strings.Contains(last.Text, text)
}

func TestUpdateConfirmRunsApplyOffUIThread(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	begun := make(chan struct{}, 4)
	release := make(chan struct{})
	var applies atomic.Int32
	sh := New(Options{
		App: app, SessionName: "update-async", Backend: &fakeBackend{},
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true}, nil
		},
		// Stands in for the multi-minute binary download.
		OnUpdateApply: func() (string, error) {
			applies.Add(1)
			begun <- struct{}{}
			<-release
			return "updated to v1.1.0", nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })

	// Confirm hands the download to the background: the click handler returns
	// while OnUpdateApply is still blocked.
	found, took := clickPanelAction(t, app, sh.updatePanel, "Confirm")
	if !found {
		t.Fatal("update panel has no Confirm action")
	}
	if took > 200*time.Millisecond {
		t.Fatalf("Confirm kept the UI thread for %v while OnUpdateApply was blocked", took)
	}
	select {
	case <-begun:
	case <-time.After(2 * time.Second):
		t.Fatal("OnUpdateApply was not started")
	}
	waitForUI(t, app, "panel closed and status shows the download", func() bool {
		return sh.updatePanel == nil && sh.statusRaw == "Downloading update…"
	})

	// A second Confirm while the download is in flight must be refused rather
	// than start a parallel download.
	focusComposer(t, app, sim, sh)
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update panel reopened", func() bool { return sh.updatePanel != nil })
	clickPanelAction(t, app, sh.updatePanel, "Confirm")
	waitForUI(t, app, "in-flight confirm refused", func() bool {
		for _, rec := range sh.toastHistorySnapshot() {
			if rec.Message == "Update download already in progress" {
				return true
			}
		}
		return false
	})
	if got := applies.Load(); got != 1 {
		t.Fatalf("OnUpdateApply started %d times, want 1", got)
	}

	close(release)
	waitForUI(t, app, "success row after download", func() bool {
		return lastEntryIs(sh, EntrySystem, "updated to v1.1.0") && sh.statusRaw == "Update prepared"
	})
	if got := applies.Load(); got != 1 {
		t.Fatalf("OnUpdateApply started %d times after release, want 1", got)
	}
}

func TestUpdateConfirmReportsFailureOffUIThread(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "update-fail", Backend: &fakeBackend{},
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true}, nil
		},
		OnUpdateApply: func() (string, error) { return "", context.DeadlineExceeded },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })
	if found, _ := clickPanelAction(t, app, sh.updatePanel, "Confirm"); !found {
		t.Fatal("update panel has no Confirm action")
	}
	waitForUI(t, app, "failure row after download", func() bool {
		return sh.updatePanel == nil && lastEntryIs(sh, EntryError, "Update failed: context deadline exceeded") &&
			sh.statusRaw == "Update failed"
	})
	// The in-flight guard is released on failure so a retry is possible.
	if !updateApplyInflight.CompareAndSwap(false, true) {
		t.Fatal("in-flight guard still held after a failed apply")
	}
	updateApplyInflight.Store(false)
}
