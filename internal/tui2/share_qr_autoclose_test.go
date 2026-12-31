package tui2

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// S4#41 remainder: once the phone joined, the share QR closes on its own. The
// host's ShareConfig.OnConnected calls CloseShareQR from the relay read
// goroutine; the shell marshals the close onto the UI thread. Only the share
// dialog is closed - an IM or etunnel QR opened instead stays - and no dialog
// at all is a no-op.
func TestCloseShareQRClosesTheShareDialogOnly(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	invite := ShareInvite{URL: "https://share.example/#token=join", QRCode: "QR-LINE-1\nQR-LINE-2"}
	var starts atomic.Int32
	sh := New(Options{
		App: app, SessionName: "share-qr-autoclose", Backend: &fakeBackend{},
		OnShareStart: func() (ShareInvite, error) {
			starts.Add(1)
			return invite, nil
		},
		OnShareStop: func() error { return nil },
		OnShareStatus: func() string {
			if starts.Load() > 0 {
				return invite.URL
			}
			return ""
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// Nothing open: a no-op, not a panic.
	sh.CloseShareQR()

	typeAndEnter(sim, "/share")
	waitForUI(t, app, "share QR open", func() bool { return sh.qrDlg != nil && sh.qrShare })
	waitText(t, app, sim, invite.URL)

	// The phone joins: the host calls CloseShareQR from its relay goroutine.
	done := make(chan struct{})
	go func() {
		defer close(done)
		sh.CloseShareQR()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("CloseShareQR did not return")
	}
	waitForUI(t, app, "share QR closed", func() bool { return sh.qrDlg == nil })
	// The status line keeps naming the share URL ("Sharing: ..."); the code
	// itself is gone from the screen.
	waitNoText(t, app, sim, "QR-LINE-1")
	if !sh.ShareActive() {
		t.Fatal("closing the QR dialog must not stop the share")
	}

	// A QR dialog of another kind is not the share's: it stays open.
	uiEval(t, app, func() bool {
		return sh.OpenQRDialog("etunnel QR", "https://public.example/", "ET-LINE-1", "Scan to open the public WebUI")
	})
	waitForUI(t, app, "etunnel QR open", func() bool { return sh.qrDlg != nil && !sh.qrShare })
	waitText(t, app, sim, "ET-LINE-1")
	sh.CloseShareQR()
	waitText(t, app, sim, "ET-LINE-1")
	if open := uiEval(t, app, func() bool { return sh.qrDlg != nil }); !open {
		t.Fatal("CloseShareQR closed a QR dialog that is not the share invite")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "etunnel QR closed", func() bool { return sh.qrDlg == nil })

	// The share stays live after the QR went: /share stop still reaches it.
	typeAndEnter(sim, "/share stop")
	waitForUI(t, app, "share stopped", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "Share tunnel stopped")
	})
}
