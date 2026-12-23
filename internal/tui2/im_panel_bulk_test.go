package tui2

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

// imBulkTestShell is a /im panel with two bound adapters and an OnIMAction
// recorder that reports every action as having changed two adapters.
func imBulkTestShell(t *testing.T, mu *sync.Mutex, actions *[]string, language string) (*Shell, tcell.SimulationScreen, *opentui.App) {
	t.Helper()
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	infos := []IMAdapterInfo{
		{Name: "tg-main", Platform: "telegram", Enabled: true, Healthy: true, Bound: true, ChannelID: "chat-1"},
		{Name: "slack-main", Platform: "slack", Enabled: true, Bound: true, ChannelID: "chat-2"},
	}
	sh := New(Options{
		App: app, SessionName: "im-bulk", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]IMAdapterInfo(nil), infos...)
		},
		OnIMAction: func(action, name string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			*actions = append(*actions, action+":"+name)
			if name == "" {
				return 2, nil
			}
			return 1, nil
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	// The session name is language independent (the welcome text is not).
	waitText(t, app, sim, "im-bulk")
	typeAndEnter(sim, "/im")
	waitForUI(t, app, "im panel listed", func() bool {
		return sh.imPanel != nil && sh.imPanel.sel != nil && sh.imPanel.sel.SelectedIndex() >= 0
	})
	// Single-key actions need the list focused, not the filter (clicking the
	// list or tabbing to it does this for the user).
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })
	return sh, sim, app
}

func imBulkRecorded(t *testing.T, mu *sync.Mutex, actions *[]string) []string {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), *actions...)
}

func imBulkLastToast(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

// The legacy TUI's batch keys are back in the /im panel: M and D ask before
// acting on every bound adapter (cancel is a no-op), U and E act at once as
// their undo, and the lowercase keys keep their per-adapter meaning.
func TestIMPanelBatchKeysConfirmMuteAllAndDisableAll(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	sh, sim, app := imBulkTestShell(t, &mu, &actions, "")

	// M opens the confirmation; Esc cancels without acting.
	sim.InjectKey(tcell.KeyRune, 'M', 0)
	waitForUI(t, app, "mute-all confirmation", func() bool { return sh.imConfirmDlg != nil })
	if screen := uiText(t, app, sim); !strings.Contains(screen, "Mute every bound adapter") || !strings.Contains(screen, "U unmutes all") {
		t.Fatalf("confirmation body missing: %s", screen)
	}
	if got := imBulkRecorded(t, &mu, &actions); len(got) != 0 {
		t.Fatalf("mute-all acted before confirmation: %v", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "mute-all confirmation cancelled", func() bool { return sh.imConfirmDlg == nil })
	if got := imBulkRecorded(t, &mu, &actions); len(got) != 0 {
		t.Fatalf("Esc on the mute-all confirmation acted: %v", got)
	}

	// M again, confirm: one mute-all action with no adapter name, and the
	// count from the action lands in the toast and the status.
	sim.InjectKey(tcell.KeyRune, 'M', 0)
	waitForUI(t, app, "mute-all confirmation reopened", func() bool { return sh.imConfirmDlg != nil })
	clickIMConfirm(t, app, sh.imConfirmDlg, "im.mute-all.confirm")
	waitForUI(t, app, "mute-all acted", func() bool {
		return sh.imConfirmDlg == nil && len(imBulkRecorded(t, &mu, &actions)) == 1
	})
	if got := imBulkRecorded(t, &mu, &actions); got[0] != "mute-all:" {
		t.Fatalf("actions = %v, want [mute-all:]", got)
	}
	if got := imBulkLastToast(sh); got != "Muted 2 adapters" {
		t.Fatalf("toast after mute-all = %q, want %q", got, "Muted 2 adapters")
	}
	if got := imBulkStatus(t, app, sh); !strings.Contains(got, "IM: all adapters muted") {
		t.Fatalf("status after mute-all = %q", got)
	}

	// U is the undo: no dialog, acts at once.
	sim.InjectKey(tcell.KeyRune, 'U', 0)
	waitForUI(t, app, "unmute-all acted", func() bool { return len(imBulkRecorded(t, &mu, &actions)) == 2 })
	if sh.imConfirmDlg != nil {
		t.Fatal("unmute-all opened a confirmation; it is the undo and must act at once")
	}
	if got := imBulkRecorded(t, &mu, &actions)[1]; got != "unmute-all:" {
		t.Fatalf("second action = %q, want unmute-all:", got)
	}
	if got := imBulkLastToast(sh); got != "Unmuted 2 adapters" {
		t.Fatalf("toast after unmute-all = %q", got)
	}

	// D asks too; Cancel is a no-op; confirming disables all.
	sim.InjectKey(tcell.KeyRune, 'D', 0)
	waitForUI(t, app, "disable-all confirmation", func() bool { return sh.imConfirmDlg != nil })
	if screen := uiText(t, app, sim); !strings.Contains(screen, "Disable every bound adapter") || !strings.Contains(screen, "E enables all") {
		t.Fatalf("disable-all body missing: %s", screen)
	}
	clickText(t, sim, app, "Cancel")
	waitForUI(t, app, "disable-all cancelled", func() bool {
		return sh.imConfirmDlg == nil && len(imBulkRecorded(t, &mu, &actions)) == 2
	})
	sim.InjectKey(tcell.KeyRune, 'D', 0)
	waitForUI(t, app, "disable-all confirmation reopened", func() bool { return sh.imConfirmDlg != nil })
	clickIMConfirm(t, app, sh.imConfirmDlg, "im.disable-all.confirm")
	waitForUI(t, app, "disable-all acted", func() bool { return len(imBulkRecorded(t, &mu, &actions)) == 3 })
	if got := imBulkRecorded(t, &mu, &actions)[2]; got != "disable-all:" {
		t.Fatalf("third action = %q, want disable-all:", got)
	}
	if got := imBulkLastToast(sh); got != "Disabled 2 adapters" {
		t.Fatalf("toast after disable-all = %q", got)
	}

	// E is the undo of D.
	sim.InjectKey(tcell.KeyRune, 'E', 0)
	waitForUI(t, app, "enable-all acted", func() bool { return len(imBulkRecorded(t, &mu, &actions)) == 4 })
	if sh.imConfirmDlg != nil {
		t.Fatal("enable-all opened a confirmation; it is the undo and must act at once")
	}
	if got := imBulkRecorded(t, &mu, &actions)[3]; got != "enable-all:" {
		t.Fatalf("fourth action = %q, want enable-all:", got)
	}
	if got := imBulkLastToast(sh); got != "Enabled 2 adapters" {
		t.Fatalf("toast after enable-all = %q", got)
	}

	// Lowercase m still mutes the selected adapter only.
	sim.InjectKey(tcell.KeyRune, 'm', 0)
	waitForUI(t, app, "per-adapter mute acted", func() bool { return len(imBulkRecorded(t, &mu, &actions)) == 5 })
	selected := sh.imPanel.sel.Items[sh.imPanel.sel.SelectedIndex()].ID
	if got := imBulkRecorded(t, &mu, &actions)[4]; got != "mute:"+selected {
		t.Fatalf("fifth action = %q, want mute:%s", got, selected)
	}
	if sh.imConfirmDlg != nil {
		t.Fatal("the per-adapter mute must not open the batch confirmation")
	}
}

// The footer hint advertises every batch key, and the batch table keeps the
// uppercase keys distinct from their lowercase per-adapter meanings.
func TestIMPanelHintListsBatchKeys(t *testing.T) {
	sh := &Shell{}
	hint := sh.imPanelHintText(2, 2)
	for _, kb := range imPanelBatchKeybinds {
		if !strings.Contains(hint, kb.hint) {
			t.Fatalf("hint %q missing batch binding %q", hint, kb.hint)
		}
		if got := imPanelBatchActionForKey(kb.key); got != kb.action {
			t.Fatalf("batch key %q dispatched %q, want %q", kb.key, got, kb.action)
		}
	}
	for key, want := range map[rune]string{'m': "", 'e': "", 'd': "", 'u': "", 'M': "mute-all", 'U': "unmute-all", 'D': "disable-all", 'E': "enable-all"} {
		if got := imPanelBatchActionForKey(key); got != want {
			t.Fatalf("imPanelBatchActionForKey(%q) = %q, want %q", key, got, want)
		}
	}
}

// A failed batch action reports the error and nothing else.
func TestIMPanelBatchActionErrorToastsFailure(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-bulk-error", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			return []IMAdapterInfo{{Name: "tg-main", Platform: "telegram", Enabled: true, Bound: true}}
		},
		OnIMAction: func(action, name string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			actions = append(actions, action)
			return 0, errIMBulkTest
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.imPanelBulkAction("unmute-all"); return true })
	if got := imBulkLastToast(sh); !strings.Contains(got, "unmute-all failed") || !strings.Contains(got, "boom") {
		t.Fatalf("toast = %q, want the action failure", got)
	}
	if got := imBulkStatus(t, app, sh); !strings.Contains(got, "unmute-all failed") {
		t.Fatalf("status = %q", got)
	}
}

var errIMBulkTest = errors.New("boom")

// The footer hint advertises the batch keys and zh users see the whole flow in
// Chinese: hints, dialog, confirm label, toast and status.
func TestIMPanelBatchKeysZh(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	sh, sim, app := imBulkTestShell(t, &mu, &actions, "zh")

	hint := sh.imPanelHintText(2, 2)
	for _, want := range []string{"M 全部静音", "U 全部取消静音", "D 全部禁用", "E 全部启用"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("zh hint %q missing %q", hint, want)
		}
	}
	sim.InjectKey(tcell.KeyRune, 'M', 0)
	waitForUI(t, app, "mute-all confirmation", func() bool { return sh.imConfirmDlg != nil })
	// The test screen renders CJK with spacing, so compare without spaces.
	screen := strings.ReplaceAll(uiText(t, app, sim), " ", "")
	for _, want := range []string{"将全部已绑定的适配器静音", "按U全部取消静音"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("zh confirmation missing %q: %s", want, screen)
		}
	}
	clickIMConfirm(t, app, sh.imConfirmDlg, "im.mute-all.confirm")
	waitForUI(t, app, "mute-all acted", func() bool { return len(imBulkRecorded(t, &mu, &actions)) == 1 })
	if got := imBulkRecorded(t, &mu, &actions)[0]; got != "mute-all:" {
		t.Fatalf("actions = %v", actions)
	}
	if got := imBulkLastToast(sh); got != "已静音 2 个适配器" {
		t.Fatalf("zh toast = %q", got)
	}
	if got := imBulkStatus(t, app, sh); !strings.Contains(got, "全部适配器已静音") {
		t.Fatalf("zh status = %q", got)
	}
}

// clickIMConfirm presses a confirmation dialog's button by node id: the
// dialog title contains the confirm label, so a text click would hit the
// title first.
func clickIMConfirm(t *testing.T, app *opentui.App, dlg *widgets.Dialog, id string) {
	t.Helper()
	if !uiEval(t, app, func() bool {
		if dlg == nil {
			return false
		}
		for _, n := range dlg.Footer.ChildNodes {
			if n.ID == id && n.EventFunc != nil {
				n.EventFunc(n, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
				return true
			}
		}
		return false
	}) {
		t.Fatalf("dialog button %q not found", id)
	}
}

// imBulkStatus reads the status bar text on the UI goroutine.
func imBulkStatus(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string { return sh.statusText.Value })
}
