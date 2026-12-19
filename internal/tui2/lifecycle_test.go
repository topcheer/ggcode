package tui2

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestLifecycleSlashCommandsWireRuntimeCallbacks(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var started, stopped, restarted, debugRestart bool
	var updateResult string
	var updateApplied bool
	// The runtime callbacks run on goroutines separate from waitForUI.
	var cbMu sync.Mutex
	sh := New(Options{
		App: app, SessionName: "lifecycle", Backend: &fakeBackend{},
		OnWebUIURL: func() string { return "http://127.0.0.1:9999#token=tok" },
		OnShareStart: func() (ShareInvite, error) {
			cbMu.Lock()
			started = true
			cbMu.Unlock()
			return ShareInvite{URL: "https://share.example/#token=tok", QRCode: "QR-LINE-1\nQR-LINE-2"}, nil
		},
		OnShareStop: func() error { cbMu.Lock(); stopped = true; cbMu.Unlock(); return nil },
		OnShareStatus: func() string {
			cbMu.Lock()
			defer cbMu.Unlock()
			if started && !stopped {
				return "https://share.example/#token=tok"
			}
			return ""
		},
		OnRestart: func(debug bool) {
			cbMu.Lock()
			restarted, debugRestart = true, debug
			cbMu.Unlock()
		},
		OnUpdateCheck: func() (string, error) {
			cbMu.Lock()
			updateResult = "ggcode is up to date (dev)"
			result := updateResult
			cbMu.Unlock()
			return result, nil
		},
		OnUpdateApply: func() (string, error) {
			cbMu.Lock()
			updateApplied = true
			cbMu.Unlock()
			return "Update v1.2.3 prepared; restarting ggcode…", nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/webui")
	waitForUI(t, app, "webui reported", func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "WebUI: http://127.0.0.1:9999#token=tok")
	})
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "webui panel closed", func() bool { return sh.webuiPanel == nil })

	typeAndEnter(sim, "/share")
	waitForUI(t, app, "share started", func() bool {
		cbMu.Lock()
		ok := started
		cbMu.Unlock()
		return ok && strings.Contains(strings.Join(entriesText(sh), "\n"), "Share URL: https://share.example/#token=tok") && sh.qrDlg != nil
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "share QR closed", func() bool { return sh.qrDlg == nil })

	typeAndEnter(sim, "/share status")
	waitForUI(t, app, "share status", func() bool {
		return sh.sharePanel != nil
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "share panel closed", func() bool { return sh.sharePanel == nil })

	typeAndEnter(sim, "/unshare")
	waitForUI(t, app, "share stopped", func() bool {
		cbMu.Lock()
		ok := stopped
		cbMu.Unlock()
		return ok && strings.Contains(strings.Join(entriesText(sh), "\n"), "Share tunnel stopped")
	})

	typeAndEnter(sim, "/restart debug")
	waitForUI(t, app, "restart callback", func() bool {
		cbMu.Lock()
		ok := restarted && debugRestart
		cbMu.Unlock()
		return ok && strings.Contains(strings.Join(entriesText(sh), "\n"), "Restarting ggcode... (debug mode enabled)")
	})

	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update apply callback", func() bool {
		cbMu.Lock()
		ok := updateApplied
		cbMu.Unlock()
		return ok && strings.Contains(strings.Join(entriesText(sh), "\n"), "Update v1.2.3 prepared")
	})
	typeAndEnter(sim, "/update check")
	waitForUI(t, app, "update check callback", func() bool {
		cbMu.Lock()
		result := updateResult
		cbMu.Unlock()
		return result != "" && strings.Contains(strings.Join(entriesText(sh), "\n"), "ggcode is up to date (dev)")
	})
}

func entriesText(sh *Shell) []string {
	out := make([]string, 0, len(sh.entries))
	for _, e := range sh.entries {
		out = append(out, e.Text)
	}
	return out
}

func TestShareBridgeHooksForwardPromptsAndStreamEvents(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "mobile reply"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	var mu sync.Mutex
	var prompts []string
	var eventText []string
	sh := New(Options{
		App: app, SessionName: "share-hooks", Backend: backend,
		OnUserPrompt: func(text, _ string) { mu.Lock(); prompts = append(prompts, text); mu.Unlock() },
		OnStreamEvent: func(ev provider.StreamEvent) {
			if ev.Text == "" {
				return
			}
			mu.Lock()
			eventText = append(eventText, ev.Text)
			mu.Unlock()
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello from mobile")
	waitForUI(t, app, "share bridge hooks", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 1 && prompts[0] == "hello from mobile" && len(eventText) == 1 && eventText[0] == "mobile reply" && !sh.Running()
	})
}

func TestETunnelSlashIsSeparateFromShare(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	shareStarted, etStarted := false, false
	sh := New(Options{
		App: app, SessionName: "etunnel", Backend: &fakeBackend{},
		OnShareStart: func() (ShareInvite, error) {
			mu.Lock()
			shareStarted = true
			mu.Unlock()
			return ShareInvite{URL: "https://share.example"}, nil
		},
		OnETunnelStart: func() (ETunnelInvite, error) {
			mu.Lock()
			etStarted = true
			mu.Unlock()
			return ETunnelInvite{URL: "https://public.example", QRCode: "QR"}, nil
		},
		OnETunnelStatus: func() ETunnelStatus {
			mu.Lock()
			defer mu.Unlock()
			return ETunnelStatus{Active: etStarted, URL: "https://public.example"}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/et")
	waitForUI(t, app, "et panel", func() bool { return sh.webuiPanel != nil })
	mu.Lock()
	share, et := shareStarted, etStarted
	mu.Unlock()
	if share || et {
		t.Fatalf("bare /et should only open the panel: share=%v et=%v", share, et)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "et panel closed", func() bool { return sh.webuiPanel == nil })

	typeAndEnter(sim, "/et on")
	waitForUI(t, app, "etunnel started with inline QR", func() bool {
		mu.Lock()
		et := etStarted
		mu.Unlock()
		return et && !shareStarted && sh.webuiPanel != nil && sh.webuiPanel.qrActive && sh.qrDlg == nil
	})
	waitText(t, app, sim, "Scan to open the public WebUI")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "et initial panel restored", func() bool {
		return sh.webuiPanel != nil && !sh.webuiPanel.qrActive && sh.qrDlg == nil
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "et panel closed to chat", func() bool {
		return sh.webuiPanel == nil && sh.qrDlg == nil && sh.liveTopLayer() == nil
	})
}

func TestETunnelPanelStartShowsInlineQR(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	started := false
	sh := New(Options{
		App: app, SessionName: "etunnel-inline", Backend: &fakeBackend{},
		OnETunnelStart: func() (ETunnelInvite, error) {
			mu.Lock()
			started = true
			mu.Unlock()
			return ETunnelInvite{URL: "https://public.example/#token=tok", QRCode: "QR-LINE-1\nQR-LINE-2"}, nil
		},
		OnETunnelStatus: func() ETunnelStatus {
			mu.Lock()
			defer mu.Unlock()
			return ETunnelStatus{Active: started, URL: "https://public.example/#token=tok"}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/et")
	waitForUI(t, app, "et panel", func() bool { return sh.webuiPanel != nil })
	sim.InjectKey(tcell.KeyRune, 's', 0)
	waitForUI(t, app, "etunnel panel inline QR", func() bool {
		mu.Lock()
		ok := started
		mu.Unlock()
		return ok && sh.webuiPanel != nil && sh.webuiPanel.qrActive && sh.qrDlg == nil
	})
	screen := waitText(t, app, sim, "Scan to open the public WebUI")
	if !strings.Contains(screen, "QR-LINE-1") || strings.Contains(screen, "etunnel QR") {
		t.Fatalf("expected one etunnel overlay with inline QR; screen:\n%s", screen)
	}
	if top := sh.liveTopLayer(); top == nil || top.Node == nil || top.Node.ID != "webui.panel.root" {
		t.Fatalf("expected only the etunnel panel layer, got %+v", top)
	}

	// First Esc returns to the initial status/actions overlay.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "initial etunnel overlay restored", func() bool {
		return sh.webuiPanel != nil && !sh.webuiPanel.qrActive && sh.qrDlg == nil
	})
	waitText(t, app, sim, "Start tunnel [s]")

	// Show QR uses the same overlay as well.
	sim.InjectKey(tcell.KeyRune, 'q', 0)
	waitForUI(t, app, "show QR inline", func() bool {
		return sh.webuiPanel != nil && sh.webuiPanel.qrActive && sh.qrDlg == nil
	})

	// Esc restores the panel again, then a second Esc returns to main chat.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "initial etunnel overlay restored again", func() bool {
		return sh.webuiPanel != nil && !sh.webuiPanel.qrActive
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "etunnel overlay closed to chat", func() bool {
		return sh.webuiPanel == nil && sh.liveTopLayer() == nil
	})
}

func TestSharePanelWorksWithoutStatusCallback(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "share-no-status", Backend: &fakeBackend{},
		OnShareStart: func() (ShareInvite, error) {
			return ShareInvite{URL: "https://share.example/#token=only-start"}, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenSharePanel(); return true })
	waitForUI(t, app, "share panel", func() bool { return sh.sharePanel != nil })
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['s'].run(sh.sharePanel)
		return true
	})
	waitForUI(t, app, "share active without status callback", func() bool {
		return sh.lastShareInvite.URL == "https://share.example/#token=only-start"
	})
	waitText(t, app, sim, "Share active.")
}

func TestSharePanelStartShowsQRAutomatically(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	started := false
	sh := New(Options{
		App: app, SessionName: "share-qr", Backend: &fakeBackend{},
		OnShareStart: func() (ShareInvite, error) {
			mu.Lock()
			started = true
			mu.Unlock()
			return ShareInvite{URL: "https://share.example/#token=tok", QRCode: "QR-LINE-1\nQR-LINE-2"}, nil
		},
		OnShareStatus: func() string {
			mu.Lock()
			defer mu.Unlock()
			if started {
				return "https://share.example/#token=tok"
			}
			return ""
		},
	})
	stop := startRun(t, app)
	defer stop()
	uiEval(t, app, func() bool { sh.OpenSharePanel(); return true })
	waitForUI(t, app, "share panel", func() bool { return sh.sharePanel != nil })
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['s'].run(sh.sharePanel)
		return true
	})
	waitForUI(t, app, "share QR auto-open", func() bool { return sh.qrDlg != nil })
}
