package tui2

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// imWechatLoginTestState records the WeChat QR login callbacks (S4#12):
// statuses is what each poll answers in order (the last one repeats), pollErr
// makes every poll fail, confirms lists "name:botToken" handed to the host.
type imWechatLoginTestState struct {
	mu         sync.Mutex
	qrCalls    []string
	pollCalls  []string
	statuses   []string
	pollErr    error
	confirms   []string
	confirmErr error
}

func (st *imWechatLoginTestState) qr(name string) (string, string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.qrCalls = append(st.qrCalls, name)
	return "https://weixin.qq.com/x/login-qr", "qr-token-1", nil
}

func (st *imWechatLoginTestState) poll(name, token string) (string, string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pollCalls = append(st.pollCalls, name+":"+token)
	if st.pollErr != nil {
		return "", "", st.pollErr
	}
	i := len(st.pollCalls) - 1
	if i >= len(st.statuses) {
		i = len(st.statuses) - 1
	}
	status := st.statuses[i]
	if status == "confirmed" {
		return status, "bot-token-1", nil
	}
	return status, "", nil
}

func (st *imWechatLoginTestState) confirm(name, botToken string) (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.confirms = append(st.confirms, name+":"+botToken)
	if name == "" {
		name = "wechat"
	}
	return name, st.confirmErr
}

func (st *imWechatLoginTestState) snapshot() (qrCalls, pollCalls, confirms []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.qrCalls...), append([]string(nil), st.pollCalls...), append([]string(nil), st.confirms...)
}

// shortIMWechatPoll makes the login poll every few milliseconds so the tests
// do not wait on the 1.5 s user-facing interval.
func shortIMWechatPoll(t *testing.T) {
	t.Helper()
	old := imWechatPollInterval
	imWechatPollInterval = 50 * time.Millisecond
	t.Cleanup(func() { imWechatPollInterval = old })
}

// imWechatLoginTestShell opens /wechat with the given wechat adapters
// configured and the list focused, so single keys reach the panel.
func imWechatLoginTestShell(t *testing.T, language string, configs ...IMAdapterConfigInfo) (*Shell, tcell.SimulationScreen, *opentui.App, *imWechatLoginTestState) {
	t.Helper()
	shortIMWechatPoll(t)
	st := &imWechatLoginTestState{}
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-wechat", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			out := make([]IMAdapterInfo, 0, len(configs))
			for _, c := range configs {
				out = append(out, IMAdapterInfo{Name: c.Name, Platform: c.Platform, Enabled: c.Enabled, Status: "waiting_for_auth"})
			}
			return out
		},
		IMConfigProvider:  func() []IMAdapterConfigInfo { return append([]IMAdapterConfigInfo(nil), configs...) },
		OnIMWechatQR:      st.qr,
		OnIMWechatPoll:    st.poll,
		OnIMWechatConfirm: st.confirm,
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-wechat")
	typeAndEnter(sim, "/wechat")
	waitForUI(t, app, "wechat panel open", func() bool { return sh.imPanel != nil && sh.imPanel.sel != nil })
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })
	return sh, sim, app, st
}

// qrSubtitleValue reads the open QR dialog's status line; call it on the UI
// goroutine (inside a uiEval/waitForUI callback).
func qrSubtitleValue(sh *Shell) string {
	if sh.qrSubtitle == nil {
		return ""
	}
	return sh.qrSubtitle.Value
}

func qrDialogSubtitle(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string { return qrSubtitleValue(sh) })
}

// `a` on /wechat requests the login QR through OnIMWechatQR for the selected
// adapter and opens the QR dialog; the poll re-arms on wait, shows "scanned"
// in place, and a confirmed status closes the dialog, hands the token to
// OnIMWechatConfirm and toasts the legacy success text (S4#12).
func TestIMWechatLoginKeyScansConfirmsAndToasts(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	st.mu.Lock()
	st.statuses = []string{"wait", "scanned", "confirmed"}
	st.mu.Unlock()

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "login QR dialog open", func() bool {
		qrCalls, _, _ := st.snapshot()
		return sh.qrDlg != nil && len(qrCalls) == 1
	})
	qrCalls, _, _ := st.snapshot()
	if qrCalls[0] != "wx-main" {
		t.Fatalf("OnIMWechatQR called for %q, want the selected adapter", qrCalls[0])
	}
	if got := qrDialogSubtitle(t, app, sh); got != "Scan QR Code with WeChat" {
		t.Fatalf("subtitle = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); got != "WeChat - login QR" {
		t.Fatalf("title = %q", got)
	}
	// /wechat scopes the unified panel to wechat, so its hint advertises `a`.
	if got := uiEval(t, app, func() string { return sh.imPanel.hint.Value }); !strings.Contains(got, "a scan QR to log in") {
		t.Fatalf("hint = %q, want it to advertise `a`", got)
	}

	waitForUI(t, app, "scanned shown in place", func() bool { return qrSubtitleValue(sh) == "Scanned! Waiting for confirmation..." })
	if sh.qrDlg == nil {
		t.Fatal("scanned must keep the dialog open")
	}
	waitForUI(t, app, "confirmed closes the dialog and confirms", func() bool {
		_, _, confirms := st.snapshot()
		return sh.qrDlg == nil && len(confirms) == 1
	})
	_, pollCalls, confirms := st.snapshot()
	if confirms[0] != "wx-main:bot-token-1" {
		t.Fatalf("OnIMWechatConfirm got %q, want wx-main:bot-token-1", confirms[0])
	}
	if len(pollCalls) < 3 || pollCalls[0] != "wx-main:qr-token-1" {
		t.Fatalf("polls = %v, want at least three for wx-main:qr-token-1", pollCalls)
	}
	if got := imBulkLastToast(sh); got != "WeChat Bot authorized successfully! (wx-main)" {
		t.Fatalf("toast = %q", got)
	}
	// Terminal: no poll is armed after the confirm.
	time.Sleep(150 * time.Millisecond)
	if _, after, _ := st.snapshot(); len(after) != len(pollCalls) {
		t.Fatalf("polls continued after confirm: %d -> %d", len(pollCalls), len(after))
	}
}

// With no wechat adapter configured yet `a` still works: the request goes out
// with an empty name and the host's confirm decides the adapter ("wechat"),
// which the toast names.
func TestIMWechatLoginNoAdapterCreatesOne(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "")
	st.mu.Lock()
	st.statuses = []string{"confirmed"}
	st.mu.Unlock()

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "created and confirmed", func() bool {
		_, _, confirms := st.snapshot()
		return sh.qrDlg == nil && len(confirms) == 1
	})
	qrCalls, _, confirms := st.snapshot()
	if qrCalls[0] != "" || confirms[0] != ":bot-token-1" {
		t.Fatalf("qr calls %v, confirms %v; want the empty name both times", qrCalls, confirms)
	}
	if got := imBulkLastToast(sh); got != "WeChat Bot authorized successfully! (wechat)" {
		t.Fatalf("toast = %q", got)
	}
}

// Any status other than wait/scanned/confirmed ended the login: the dialog
// closes, nothing is persisted and the legacy restart hint names the status.
func TestIMWechatLoginEndedStatusToastsRestart(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	st.mu.Lock()
	st.statuses = []string{"wait", "expired"}
	st.mu.Unlock()

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	// At a 50 ms interval the dialog opens and closes again quickly, so the end
	// state (closed dialog + restart toast) is what the test waits for.
	waitForUI(t, app, "ended closes the dialog", func() bool {
		return sh.qrDlg == nil && strings.HasPrefix(imBulkLastToast(sh), "QR auth ended")
	})
	if got := imBulkLastToast(sh); got != "QR auth ended (expired). Press 'a' to restart." {
		t.Fatalf("toast = %q", got)
	}
	if _, _, confirms := st.snapshot(); len(confirms) != 0 {
		t.Fatalf("an ended login must not persist anything: %v", confirms)
	}
	_, polls, _ := st.snapshot()
	time.Sleep(150 * time.Millisecond)
	if _, after, _ := st.snapshot(); len(after) != len(polls) {
		t.Fatalf("polls continued after the end: %d -> %d", len(polls), len(after))
	}
}

// Eight consecutive poll errors stop the login with the legacy message in the
// status line; the dialog stays open so the user can read it.
func TestIMWechatLoginStopsAfterPollErrors(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	st.mu.Lock()
	st.pollErr = errors.New("boom")
	st.mu.Unlock()

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "eight failed polls", func() bool {
		_, polls, _ := st.snapshot()
		return len(polls) >= imWechatPollMaxFailures
	})
	time.Sleep(150 * time.Millisecond)
	if _, polls, _ := st.snapshot(); len(polls) != imWechatPollMaxFailures {
		t.Fatalf("polls = %d, want exactly %d", len(polls), imWechatPollMaxFailures)
	}
	if got := qrDialogSubtitle(t, app, sh); got != "Poll failed 8 times, stopped: boom" {
		t.Fatalf("subtitle = %q", got)
	}
	if uiEval(t, app, func() bool { return sh.qrDlg == nil }) {
		t.Fatal("poll errors keep the dialog open (legacy); only confirm/end close it")
	}
}

// Closing the dialog (Esc) ends the login: a deliberate improvement over the
// legacy overlay, which kept polling after it closed.
func TestIMWechatLoginStopsWhenDialogCloses(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	st.mu.Lock()
	st.statuses = []string{"wait"}
	st.mu.Unlock()

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "dialog open and polled", func() bool {
		_, polls, _ := st.snapshot()
		return sh.qrDlg != nil && len(polls) >= 2
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "dialog closed", func() bool { return sh.qrDlg == nil && sh.imWechatLogin == nil })
	_, polls, confirms := st.snapshot()
	st.mu.Lock()
	st.statuses = []string{"confirmed"}
	st.mu.Unlock()
	time.Sleep(150 * time.Millisecond)
	if _, after, confirmsAfter := st.snapshot(); len(after) != len(polls) || len(confirmsAfter) != len(confirms) {
		t.Fatalf("polls/confirms after Esc: %d/%d -> %d/%d; closing the dialog must stop the login", len(polls), len(confirms), len(after), len(confirmsAfter))
	}
}

// The platform panel (where a form opened from it returns to) binds `a` and
// carries the footer button too, and only for wechat.
func TestIMWechatLoginPlatformPanelKeyAndAction(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	st.mu.Lock()
	st.statuses = []string{"wait"}
	st.mu.Unlock()
	uiEval(t, app, func() bool {
		sh.imPanel.close()
		sh.OpenIMPlatformPanel("wechat")
		app.Focus(sh.imPanel.sel.Node)
		return true
	})
	waitForUI(t, app, "platform panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.platform.wechat" })
	spec, _ := imPlatformByID("wechat")
	if got := len(sh.imPlatformExtraActions(spec)); got != 1 {
		t.Fatalf("wechat panel extra actions = %d, want 1", got)
	}
	slack, _ := imPlatformByID("slack")
	if got := len(sh.imPlatformExtraActions(slack)); got != 0 {
		t.Fatalf("slack panel extra actions = %d, want 0", got)
	}
	if !uiEval(t, app, func() bool {
		return sh.imPanel.cfg.OnKey(sh.imPanel, &core.KeyEvent{Key: core.KeyRune, Rune: 'a'})
	}) {
		t.Fatal("`a` on the wechat platform panel must start the login")
	}
	waitForUI(t, app, "key opened the login", func() bool {
		qrCalls, _, _ := st.snapshot()
		return sh.qrDlg != nil && len(qrCalls) == 1 && qrCalls[0] == "wx-main"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "dialog closed", func() bool { return sh.qrDlg == nil })
	uiEval(t, app, func() bool { sh.imPlatformExtraActions(spec)[0].OnClick(sh.imPanel); return true })
	waitForUI(t, app, "footer action opened the login again", func() bool {
		qrCalls, _, _ := st.snapshot()
		return sh.qrDlg != nil && len(qrCalls) == 2
	})
}

// On the unfiltered /im panel `a` is bound only while a wechat adapter is
// selected; another platform's row leaves the key alone (it types into the
// filter), and the hint does not advertise it.
func TestIMWechatLoginKeyOnlyForWechatSelection(t *testing.T) {
	sh, _, app, _ := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "slack-team", Platform: "slack", Enabled: true})
	uiEval(t, app, func() bool {
		sh.imPanel.close()
		sh.OpenIM()
		app.Focus(sh.imPanel.sel.Node)
		return true
	})
	waitForUI(t, app, "unified panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.panel" })
	if uiEval(t, app, func() bool {
		return sh.imPanel.cfg.OnKey(sh.imPanel, &core.KeyEvent{Key: core.KeyRune, Rune: 'a'})
	}) {
		t.Fatal("`a` must not start a WeChat login for a slack adapter")
	}
	if got := uiEval(t, app, func() string { return sh.imPanel.hint.Value }); strings.Contains(got, "scan QR") {
		t.Fatalf("hint = %q must not advertise the WeChat login", got)
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil || sh.imWechatLogin != nil }) {
		t.Fatal("no login may have started")
	}
}

// zh users get the legacy Chinese strings for the subtitle, the scanned
// status, the success toast and the restart hint.
func TestIMWechatLoginZh(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "zh", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	st.mu.Lock()
	st.statuses = []string{"scanned", "confirmed"}
	st.mu.Unlock()

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "login QR dialog open", func() bool { return sh.qrDlg != nil })
	if got := qrDialogSubtitle(t, app, sh); got != "请用微信扫描二维码" {
		t.Fatalf("zh subtitle = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); !strings.Contains(got, "登录二维码") {
		t.Fatalf("zh title = %q", got)
	}
	waitForUI(t, app, "zh scanned", func() bool { return qrSubtitleValue(sh) == "已扫码！等待确认中..." })
	waitForUI(t, app, "confirmed", func() bool {
		_, _, confirms := st.snapshot()
		return sh.qrDlg == nil && len(confirms) == 1
	})
	if got := imBulkLastToast(sh); got != "微信机器人授权成功！（wx-main）" {
		t.Fatalf("zh toast = %q", got)
	}
	for key, want := range map[string]string{
		"QR auth ended (%s). Press 'a' to restart.": "扫码授权已结束（%s）。按 'a' 重新开始。",
		"Scan QR to log in":                         "扫码登录",
		"a scan QR to log in":                       "a 扫码登录",
		"Poll failed %d times, stopped: %v":         "轮询失败 %d 次，已停止：%v",
	} {
		if got := sh.trUI(key); got != want {
			t.Fatalf("zh for %q = %q, want %q", key, got, want)
		}
	}
}
