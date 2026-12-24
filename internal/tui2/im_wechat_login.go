package tui2

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/qrcode"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/widgets"
)

// WeChat QR login (tui2-retirement S4#12). `a` on /wechat asks iLink for a
// login QR, the QR dialog polls its status every 1.5 s and a "confirmed"
// status hands the bot token to the host, which creates or updates the
// adapter and starts it. The legacy panel (internal/tui/wechat_panel.go) did
// the same from its own overlay; the HTTP lives in internal/im so this file
// only drives the dialog.

// imWechatPollInterval is how often the login QR's status is polled; a var
// so tests can shorten it.
var imWechatPollInterval = 1500 * time.Millisecond

// imWechatPollMaxFailures is how many consecutive poll errors end the login
// (the legacy wechatPollMaxFailures).
const imWechatPollMaxFailures = 8

// imWechatLoginState is one running QR login. Unlike the legacy overlay, which
// kept polling after it was closed, the login ends with its dialog: closing
// the dialog clears this state and a poll already armed by time.AfterFunc
// checks stopped before it requests anything.
type imWechatLoginState struct {
	name     string // adapter the token goes to; "" = the host creates one
	token    string
	failures int
	stopped  atomic.Bool
}

func (st *imWechatLoginState) stop() { st.stopped.Store(true) }

// endIMWechatLogin marks the login over and drops it from the shell.
func (s *Shell) endIMWechatLogin(st *imWechatLoginState) {
	st.stop()
	if s.imWechatLogin == st {
		s.imWechatLogin = nil
	}
}

// imWechatLoginTarget says whether `a` on the unified /im panel starts a WeChat
// login: for the selected adapter when it is a wechat one, or for a new adapter
// (name "") when the panel is scoped to wechat (/wechat) and nothing of that
// platform is selected.
func (s *Shell) imWechatLoginTarget(pl *listPanelState, selected bool, item widgets.SelectItem) (string, bool) {
	if selected {
		if info := s.imInfoByName(item.ID); info != nil && strings.EqualFold(strings.TrimSpace(info.Platform), "wechat") {
			return item.ID, true
		}
		return "", false
	}
	if pl != nil && pl.filter != nil && strings.EqualFold(strings.TrimSpace(pl.filter.Value()), "wechat") {
		return "", true
	}
	return "", false
}

// imWechatLoginHintKey is the footer hint for `a` when it would start a login
// on the open panel; the initial query stands in for the filter while the panel
// is being built (the hint is evaluated before the panel is assigned).
func (s *Shell) imWechatLoginHintKey(initialQuery string) string {
	if s.opts.OnIMWechatQR == nil {
		return ""
	}
	if s.imPanel != nil {
		item, ok := s.imPanel.selected()
		if ok && imIsSectionHeader(item.ID) {
			ok = false
		}
		if _, applies := s.imWechatLoginTarget(s.imPanel, ok, item); applies {
			return s.trUI("a scan QR to log in")
		}
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(initialQuery), "wechat") {
		return s.trUI("a scan QR to log in")
	}
	return ""
}

// startIMWechatLogin requests a login QR for the selected adapter ("" = none
// selected; the confirm then creates one) and opens the dialog that polls it.
func (s *Shell) startIMWechatLogin(name string) {
	if s.opts.OnIMWechatQR == nil || s.opts.OnIMWechatPoll == nil || s.opts.OnIMWechatConfirm == nil {
		s.toast(s.trUI("WeChat QR login is unavailable"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · IM actions are read-only while running"), s.theme.Warning)
		return
	}
	if s.qrDlg != nil || s.imWechatLogin != nil {
		return
	}
	st := &imWechatLoginState{name: name}
	s.imWechatLogin = st
	s.SetStatus(s.trUI("Requesting WeChat login QR..."))
	onQR := s.opts.OnIMWechatQR
	// The request is a network round trip, so it runs off the UI goroutine and
	// the dialog opens on it, like showIMQR.
	safego.Go("tui2-im-wechat-qr", func() {
		imgContent, token, err := onQR(name)
		s.ui(func() { s.showIMWechatLoginQR(st, imgContent, token, err) })
	})
}

// showIMWechatLoginQR opens the QR dialog for a requested login and arms the
// first poll; a failed request ends the login, and so does a login that was
// dropped while the request was in flight.
func (s *Shell) showIMWechatLoginQR(st *imWechatLoginState, imgContent, token string, err error) {
	if s.imWechatLogin != st {
		return
	}
	if err != nil {
		s.endIMWechatLogin(st)
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("WeChat QR request failed: %s"), err.Error())}, true)
		s.toast(s.trUI("WeChat QR request failed"), s.theme.Danger)
		return
	}
	qr, err := qrcode.RenderCompact(imgContent)
	if err != nil {
		s.endIMWechatLogin(st)
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("WeChat QR render failed: %s"), err.Error())}, true)
		s.toast(s.trUI("WeChat QR render failed"), s.theme.Danger)
		return
	}
	st.token = token
	title := s.imQRTitle(IMQRSource{Kind: IMQRLogin, Platform: imPlatformTitle("wechat")})
	// Another QR (etunnel / mobile share) may have opened while the request
	// was in flight: the login ends instead of writing its status line into
	// that dialog or closing it on "confirmed".
	if !s.OpenQRDialog(title, "", qr, s.trUI("Scan QR Code with WeChat")) {
		s.endIMWechatLogin(st)
		s.toast(s.trUI("WeChat QR login cancelled: another QR code is open"), s.theme.Warning)
		return
	}
	s.SetStatus(title)
	s.scheduleIMWechatPoll(st)
}

// scheduleIMWechatPoll runs one status request off the UI goroutine after the
// poll interval; the result hops back through s.ui. Re-arming happens per
// result, so a login that ended never polls again.
func (s *Shell) scheduleIMWechatPoll(st *imWechatLoginState) {
	poll := s.opts.OnIMWechatPoll
	time.AfterFunc(imWechatPollInterval, func() {
		if st.stopped.Load() {
			return
		}
		status, botToken, err := poll(st.name, st.token)
		s.ui(func() { s.handleIMWechatPoll(st, status, botToken, err) })
	})
}

// handleIMWechatPoll applies one poll result (legacy handleWechatQRPollMsg):
// wait/"" keep waiting, scanned only changes the status line, confirmed hands
// the token to the host, any other status ended the login. Eight consecutive
// poll errors stop it.
func (s *Shell) handleIMWechatPoll(st *imWechatLoginState, status, botToken string, err error) {
	if s.imWechatLogin != st {
		return
	}
	if err != nil {
		st.failures++
		if st.failures >= imWechatPollMaxFailures {
			s.endIMWechatLogin(st)
			s.setQRDialogSubtitle(fmt.Sprintf(s.trUI("Poll failed %d times, stopped: %v"), st.failures, err))
			return
		}
		s.setQRDialogSubtitle(fmt.Sprintf(s.trUI("Poll error: %s"), err.Error()))
		s.scheduleIMWechatPoll(st)
		return
	}
	st.failures = 0
	switch status {
	case "wait", "", "scanned":
		if status == "scanned" {
			s.setQRDialogSubtitle(s.trUI("Scanned! Waiting for confirmation..."))
		}
		s.scheduleIMWechatPoll(st)
	case "confirmed":
		s.endIMWechatLogin(st)
		s.closeQRDialog()
		s.confirmIMWechatLogin(st.name, botToken)
	default:
		s.endIMWechatLogin(st)
		s.closeQRDialog()
		s.toast(fmt.Sprintf(s.trUI("QR auth ended (%s). Press 'a' to restart."), status), s.theme.Warning)
	}
}

// confirmIMWechatLogin hands the confirmed bot token to the host (persist and
// start) and reports the adapter name it landed in.
func (s *Shell) confirmIMWechatLogin(name, botToken string) {
	adapterName, err := s.opts.OnIMWechatConfirm(name, botToken)
	s.imInfos = s.imWorkspaceInfos()
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("WeChat Bot authorized, but the adapter could not be saved or started: %s"), err.Error())}, true)
		s.toast(s.trUI("WeChat Bot authorized, but the adapter could not be saved or started"), s.theme.Danger)
		s.SetStatus(s.trUI("WeChat QR login failed"))
		return
	}
	s.toast(fmt.Sprintf(s.trUI("WeChat Bot authorized successfully! (%s)"), adapterName), s.theme.Success)
	s.SetStatus(s.trUI("WeChat Bot authorized"))
}
