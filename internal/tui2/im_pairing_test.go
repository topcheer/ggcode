package tui2

import (
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestIMPairingCodeRendersAndAutoCloses(t *testing.T) {
	sim := newSim(t, 90, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var pending *IMPairingInfo
	rejected := false
	sh := New(Options{
		App: app, SessionName: "im-pairing", Backend: &fakeBackend{},
		IMPairingProvider: func() *IMPairingInfo {
			mu.Lock()
			defer mu.Unlock()
			return pending
		},
		OnIMPairingReject: func() error {
			mu.Lock()
			defer mu.Unlock()
			rejected = true
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMPairingWait("slack", "Slack", false); return true })
	waitText(t, app, sim, "Waiting for pairing request")

	uiEval(t, app, func() bool {
		sh.HandleIMPairing(&IMPairingInfo{
			Kind: "bind", Adapter: "slack", Platform: "Slack", ChannelID: "C123", Code: "4821",
		})
		return true
	})
	waitText(t, app, sim, "4   8   2   1")
	waitText(t, app, sim, "Correct code completes binding automatically")

	uiEval(t, app, func() bool { sh.HandleIMPairing(nil); return true })
	waitForUI(t, app, "pairing dialog auto-closed", func() bool { return sh.imPairing == nil })
	if rejected {
		t.Fatal("resolving a pairing must not reject it")
	}
}

func TestIMPairingEscapeRejectsPendingChallenge(t *testing.T) {
	sim := newSim(t, 90, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	pending := &IMPairingInfo{Kind: "bind", Adapter: "tg", Platform: "Telegram", ChannelID: "chat", Code: "9031"}
	rejected := false
	sh := New(Options{
		App: app, SessionName: "im-pairing-reject", Backend: &fakeBackend{},
		IMPairingProvider: func() *IMPairingInfo {
			mu.Lock()
			defer mu.Unlock()
			return pending
		},
		OnIMPairingReject: func() error {
			mu.Lock()
			defer mu.Unlock()
			rejected = true
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMPairingWait("tg", "Telegram", false); return true })
	waitText(t, app, sim, "Waiting for pairing request")
	uiEval(t, app, func() bool {
		sh.HandleIMPairing(&IMPairingInfo{Kind: "bind", Adapter: "tg", Platform: "Telegram", ChannelID: "chat", Code: "9031"})
		return true
	})
	waitText(t, app, sim, "9   0   3   1")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "pairing dialog closed", func() bool { return sh.imPairing == nil })
	mu.Lock()
	got := rejected
	mu.Unlock()
	if !got {
		t.Fatal("Esc on a pending pairing challenge should reject it")
	}
}

func TestIMPanelShowsPairingCodeAndUnifiedActions(t *testing.T) {
	sim := newSim(t, 104, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	configs := []IMAdapterConfigInfo{{Name: "slack-team", Platform: "slack", Enabled: true, Workspace: "/ws"}}
	var bindNames []string
	sh := New(Options{
		App: app, SessionName: "im-unified", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			mu.Lock()
			defer mu.Unlock()
			return []IMAdapterInfo{{Name: "slack-team", Platform: "slack", Enabled: true, Bound: true, ChannelID: "C1", Workspace: "/ws"}}
		},
		IMConfigProvider: func() []IMAdapterConfigInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]IMAdapterConfigInfo(nil), configs...)
		},
		IMPairingProvider: func() *IMPairingInfo {
			return &IMPairingInfo{Kind: "rebind", Adapter: "slack-team", Platform: "slack", ChannelID: "C2", Code: "7788"}
		},
		OnIMRebind: func(name string) error {
			mu.Lock()
			defer mu.Unlock()
			bindNames = append(bindNames, name)
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/im")
	waitText(t, app, sim, "IM adapters")
	waitText(t, app, sim, "slack-team")
	// The pending pairing modal must surface automatically, not require a click.
	waitText(t, app, sim, "7   7   8   8")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "pairing dialog closed", func() bool { return sh.imPairing == nil })
	waitText(t, app, sim, "Pairing code: 7788")

	// Rebind action must use the dedicated rebind callback.
	clickText(t, sim, app, "Rebind workspace")
	waitForUI(t, app, "rebind callback", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(bindNames) == 1 && bindNames[0] == "slack-team"
	})
	waitText(t, app, sim, "Rebind started")
}
