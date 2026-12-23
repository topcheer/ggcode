package tui2

import (
	"errors"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/widgets"
)

// Guards of the WeChat login's lifetime that an adversarial pre-review found
// unpinned (PR #6221): a poll result that lands after the login ended, `a`
// while a run is in progress, and a login dropped while its QR request was in
// flight must all leave the shell alone.

// A poll result that arrives after the login ended (Esc, then the in-flight
// request returns "confirmed") must neither re-arm, close anything, nor hand
// a token to the host.
func TestIMWechatLoginIgnoresPollResultAfterEnd(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "dialog open", func() bool { return sh.qrDlg != nil })
	login := uiEval(t, app, func() *imWechatLoginState { return sh.imWechatLogin })
	if login == nil {
		t.Fatal("no login state while the dialog is up")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "login ended", func() bool { return sh.qrDlg == nil && sh.imWechatLogin == nil })
	_, polls, confirms := st.snapshot()

	// The poll that was already in flight reports a confirmation.
	st.mu.Lock()
	st.statuses = []string{"confirmed"}
	st.mu.Unlock()
	uiEval(t, app, func() bool { sh.handleIMWechatPoll(login, "confirmed", "bot-token-1", nil); return true })
	time.Sleep(3 * imWechatPollInterval)
	if _, pollsAfter, confirmsAfter := st.snapshot(); len(pollsAfter) != len(polls) || len(confirmsAfter) != len(confirms) {
		t.Fatalf("polls/confirms after the login ended: %d/%d -> %d/%d; a late result must be ignored", len(polls), len(confirms), len(pollsAfter), len(confirmsAfter))
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil }) {
		t.Fatal("a late poll result must not reopen a dialog")
	}
}

// `a` while a run is in progress is refused with the running-guard toast and
// never reaches the host.
func TestIMWechatLoginRefusedWhileRunning(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	uiEval(t, app, func() bool { sh.running = true; return true })
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "guard toast", func() bool { return imBulkLastToast(sh) == "Run in progress · IM actions are read-only while running" })
	if qrCalls, polls, _ := st.snapshot(); len(qrCalls) != 0 || len(polls) != 0 {
		t.Fatalf("host calls while running: qr=%v poll=%v", qrCalls, polls)
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil || sh.imWechatLogin != nil }) {
		t.Fatal("no dialog and no login state may exist after the guard")
	}
}

// A login that is dropped while its QR request is in flight opens no dialog
// and arms no poll when the request finally returns.
func TestIMWechatLoginEndedBeforeRequestReturns(t *testing.T) {
	shortIMWechatPoll(t)
	release := make(chan struct{})
	requested := make(chan string, 1)
	polls := make(chan string, 1)
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-wechat", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			return []IMAdapterInfo{{Name: "wx-main", Platform: "wechat", Enabled: true, Status: "waiting_for_auth"}}
		},
		IMConfigProvider: func() []IMAdapterConfigInfo {
			return []IMAdapterConfigInfo{{Name: "wx-main", Platform: "wechat", Enabled: true}}
		},
		OnIMWechatQR: func(name string) (string, string, error) {
			requested <- name
			<-release
			return "https://weixin.qq.com/x/login-qr", "qr-token-1", nil
		},
		OnIMWechatPoll: func(name, token string) (string, string, error) {
			polls <- name + ":" + token
			return "wait", "", nil
		},
		OnIMWechatConfirm: func(name, botToken string) (string, error) { return "wechat", nil },
	})
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-wechat")
	typeAndEnter(sim, "/wechat")
	waitForUI(t, app, "wechat panel open", func() bool { return sh.imPanel != nil && sh.imPanel.sel != nil })
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	select {
	case name := <-requested:
		if name != "wx-main" {
			t.Fatalf("QR requested for %q, want wx-main", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the QR request never started")
	}
	// The login is dropped while the request is in flight (what a teardown or
	// a refused dialog does); then the request returns.
	uiEval(t, app, func() bool { sh.endIMWechatLogin(sh.imWechatLogin); return true })
	close(release)
	time.Sleep(3 * imWechatPollInterval)
	if uiEval(t, app, func() bool { return sh.qrDlg != nil || sh.imWechatLogin != nil }) {
		t.Fatal("a dropped login must not open a dialog when its request returns")
	}
	select {
	case p := <-polls:
		t.Fatalf("a dropped login polled: %v", p)
	case <-time.After(100 * time.Millisecond):
	}
}

// The host may have persisted a Nostr key and only failed to start the
// adapter: the one-time nsec is still shown (dialog + toast) before the error,
// because the keygen button disappears once a key exists.
func TestIMNostrKeygenShowsNsecWhenStartFails(t *testing.T) {
	sh, _, app, st := imNostrTestShell(t, "")
	uiEval(t, app, func() bool {
		sh.imForm.dlg.Close()
		sh.OpenIM()
		app.Focus(sh.imPanel.sel.Node)
		st.keygenErr = errors.New("saved, but adapter failed to start: dial: refused")
		return true
	})
	waitForUI(t, app, "unified panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.panel" })
	uiEval(t, app, func() bool {
		n := sh.imPanel.buttons[0].Node
		n.EventFunc(n, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	waitForUI(t, app, "nsec shown despite the error", func() bool {
		_, keygens := st.snapshot()
		return len(keygens) == 1 && sh.qrDlg != nil
	})
	if got := qrDialogSubtitle(t, app, sh); got != "Generated key for nostr-bot — save this nsec: nsec1testsecret" {
		t.Fatalf("subtitle = %q, want the one-time nsec notice", got)
	}
	if got := imBulkLastToast(sh); got != "Nostr key generation failed: saved, but adapter failed to start: dial: refused" {
		t.Fatalf("toast = %q, want the start failure reported after the notice", got)
	}
}

// Same for the form save: the key is on disk, so the nsec is shown before the
// form reports the start failure.
func TestIMNostrSaveShowsNsecWhenStartFails(t *testing.T) {
	sh, sim, app, st := imNostrTestShell(t, "")
	uiEval(t, app, func() bool { st.saveErr = errors.New("saved, but adapter failed to start: dial: refused"); return true })
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "save answered", func() bool {
		saved, _ := st.snapshot()
		return len(saved) == 1
	})
	waitForUI(t, app, "nsec shown despite the error", func() bool { return sh.qrDlg != nil })
	if got := qrDialogSubtitle(t, app, sh); got != "Generated key for nostr-bot — save this nsec: nsec1testsecret" {
		t.Fatalf("subtitle = %q, want the one-time nsec notice", got)
	}
	waitForUI(t, app, "form reports the error", func() bool { return sh.imForm != nil && sh.imForm.errText.Value != "" })
}

// closeQRDialog pops only when the QR dialog is the top route: a questionnaire
// pushed above it during a login stays (closing it would auto-deny) and the
// QR dialog is closed directly.
func TestCloseQRDialogKeepsRouteAbove(t *testing.T) {
	sh, _, app, _ := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	uiEval(t, app, func() bool { sh.OpenQRDialog("qr test", "", "QR-LINE", ""); return true })
	waitForUI(t, app, "qr dialog open", func() bool { return sh.qrDlg != nil })
	uiEval(t, app, func() bool {
		above := widgets.NewDialog(widgets.DialogOptions{ID: "ask", Title: "Question", Width: 40})
		r := route.Route{Kind: route.Dialog, ID: "ask.1"}
		sh.nav.Bind(r, opentui.ViewBinding{Node: above.Root, Focus: above.Root, Modal: true, Close: above.Close})
		sh.nav.Push(r)
		return true
	})
	uiEval(t, app, func() bool { sh.closeQRDialog(); return true })
	topID := uiEval(t, app, func() string {
		if r, ok := sh.nav.Top(); ok {
			return r.ID
		}
		return ""
	})
	if topID != "ask.1" {
		t.Fatalf("top route after closeQRDialog = %q, want the questionnaire kept", topID)
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil }) {
		t.Fatal("the QR dialog must be closed directly when it is not the top route")
	}
}
