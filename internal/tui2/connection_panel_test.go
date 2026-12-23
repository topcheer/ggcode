package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestWebUIPanelOpensLocalAndPublicURLsInBrowser(t *testing.T) {
	sim := newSim(t, 100, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	const (
		localURL  = "http://127.0.0.1:7777#token=local"
		publicURL = "https://public.example/#token=pub"
	)
	var mu sync.Mutex
	var opened []string
	sh := New(Options{
		App: app, SessionName: "webui-browser", Backend: &fakeBackend{},
		OnWebUIURL: func() string { return localURL },
		OnETunnelStatus: func() ETunnelStatus {
			return ETunnelStatus{Active: true, URL: publicURL, Plan: "paid"}
		},
		OnOpenURL: func(target string) error {
			mu.Lock()
			opened = append(opened, target)
			mu.Unlock()
			return nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/webui")
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	screen := waitText(t, app, sim, "Public etunnel")
	if !strings.Contains(screen, localURL) || !strings.Contains(screen, publicURL) {
		t.Fatalf("unified WebUI panel should show local and public URLs; screen:\n%s", screen)
	}

	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "local URL opened in browser", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(opened) == 1 && opened[0] == localURL
	})
	sim.InjectKey(tcell.KeyRune, 'p', 0)
	waitForUI(t, app, "public URL opened in browser", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(opened) == 2 && opened[1] == publicURL
	})
	screen = waitText(t, app, sim, "Opened public WebUI in browser.")
	if !strings.Contains(screen, "Open local in browser [o]") || !strings.Contains(screen, "Open public in browser [p]") {
		t.Fatalf("unified panel should expose one-key browser actions; screen:\n%s", screen)
	}

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "webui panel closed", func() bool { return sh.webuiPanel == nil })
}

func TestWebUIInlineQREscReturnsToPanelAfterMouseAction(t *testing.T) {
	sim := newSim(t, 100, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "webui-qr-focus", Backend: &fakeBackend{},
		OnETunnelStatus: func() ETunnelStatus { return ETunnelStatus{Active: false} },
		OnETunnelStart: func() (ETunnelInvite, error) {
			return ETunnelInvite{URL: "https://public.example/#token=qr", QRCode: "QR-LINE"}, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/et")
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	clickText(t, sim, app, "Start tunnel [s]")
	waitForUI(t, app, "inline QR opened", func() bool {
		return sh.webuiPanel != nil && sh.webuiPanel.qrActive
	})
	waitForUI(t, app, "QR view owns focus", func() bool {
		return app.Focused() == sh.webuiPanel.dlg.Root
	})

	// The click leaves focus on the action button; Esc must still mean
	// "back to the panel", not "close the whole overlay".
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "QR closed back to panel", func() bool {
		return sh.webuiPanel != nil && !sh.webuiPanel.qrActive
	})
	waitText(t, app, sim, "Start tunnel [s]")

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "webui panel closed", func() bool { return sh.webuiPanel == nil })
}

func TestETunnelSlashOpensUnifiedWebUIPanelWithoutLocalServer(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "et-unified", Backend: &fakeBackend{},
		OnETunnelStatus: func() ETunnelStatus {
			return ETunnelStatus{Active: false, Plan: "free"}
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/et")
	waitForUI(t, app, "unified webui panel from /et", func() bool { return sh.webuiPanel != nil })
	screen := waitText(t, app, sim, "Public etunnel")
	if !strings.Contains(screen, "Local WebUI") || !strings.Contains(screen, "not running") {
		t.Fatalf("unified panel should show local WebUI as not running; screen:\n%s", screen)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "unified panel closed", func() bool { return sh.webuiPanel == nil })
}

// zh: the panel's footer caption goes through the catalog (#6235 review: it
// was a bare "esc close" literal next to the cataloged "Actions").
func TestWebUIPanelCaptionLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "webui-caption-zh", Backend: &fakeBackend{}, Language: "zh",
		OnWebUIURL: func() string { return "http://127.0.0.1:1/" },
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "问")
	typeAndEnter(sim, "/webui")
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	if got := uiEval(t, app, func() string {
		if sh.webuiPanel.caption == nil {
			return "<no caption>"
		}
		return sh.webuiPanel.caption.Value
	}); got != zhUIStrings["esc close"] {
		t.Fatalf("zh caption = %q, want %q", got, zhUIStrings["esc close"])
	}
}
