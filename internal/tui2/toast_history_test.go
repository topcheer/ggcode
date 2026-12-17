package tui2

import (
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestToastHistoryRecordsNewestFirstAndCaps(t *testing.T) {
	sh := newPaletteHintShell(t)
	for i := 0; i < toastHistoryLimit+7; i++ {
		sh.toast(fmt.Sprintf("toast %d", i), sh.theme.Success)
	}
	got := sh.toastHistorySnapshot()
	if len(got) != toastHistoryLimit {
		t.Fatalf("history length = %d, want %d", len(got), toastHistoryLimit)
	}
	if got[0].Message != fmt.Sprintf("toast %d", toastHistoryLimit+6) {
		t.Fatalf("newest = %q, want toast %d", got[0].Message, toastHistoryLimit+6)
	}
	if got[len(got)-1].Message != "toast 7" {
		t.Fatalf("oldest retained = %q, want toast 7", got[len(got)-1].Message)
	}
}

func TestToastHistoryOpensNewestFirstPanel(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.toast("first", sh.theme.Success)
	sh.toast("second", sh.theme.Warning)
	sh.OpenToastHistory()
	if sh.toastPanel == nil {
		t.Fatal("toast panel did not open")
	}
	items := sh.toastPanel.sel.Items
	if len(items) != 2 {
		t.Fatalf("panel items = %d, want 2", len(items))
	}
	if items[0].Label != "second" || items[1].Label != "first" {
		t.Fatalf("panel order = %q, %q; want second, first", items[0].Label, items[1].Label)
	}
}

func TestToastHistorySlashAndAltT(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "toast-history", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool {
		sh.toast("saved notification", sh.theme.Success)
		return true
	})

	typeAndEnter(sim, "/toasts")
	waitText(t, app, sim, "Notification history")
	waitText(t, app, sim, "saved notification")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Notification history")

	sim.InjectKey(tcell.KeyRune, 't', tcell.ModAlt)
	waitText(t, app, sim, "Notification history")
	if sh.toastPanel == nil {
		t.Fatal("alt+t did not open toast history")
	}
}
