package tui2

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// An adapter whose platform has no form recipe (dummy, synology, ...) is
// edited with the custom layout; saving used to rewrite its platform to
// "custom", which the factory never starts.
func TestIMFormKeepsRecipelessPlatform(t *testing.T) {
	sim := newSim(t, 110, 64)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{
		Name: "lab-bot", Platform: "dummy", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"workspace": "/tmp/ws"},
	}}
	var saved IMAdapterConfigInfo
	sh := New(Options{
		App: app, SessionName: "im-recipeless", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return configs },
		OnIMSave:         func(_ string, in IMAdapterConfigInfo) (IMSaveResult, error) { saved = in; return IMSaveResult{}, nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMForm("lab-bot"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil })
	clickText(t, sim, app, "Save & connect")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && saved.Platform == "" {
		time.Sleep(15 * time.Millisecond)
	}
	if saved.Platform != "dummy" {
		t.Fatalf("saved platform = %q, want the adapter's own platform kept", saved.Platform)
	}
	if saved.Name != "lab-bot" {
		t.Fatalf("saved name = %q", saved.Name)
	}
}

// /et setup lower-cased its whole argument line, so a token with uppercase
// characters was stored corrupted (server keys are lowercase hex today, but
// the GUI path passes the token verbatim and so must the slash path).
func TestETSetupTokenCasePreserved(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var gotSub, gotToken string
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "et done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	New(Options{
		App: app, SessionName: "et-case", Backend: backend,
		OnETunnelSetup:  func(sub, token string) error { gotSub, gotToken = sub, token; return nil },
		OnETunnelStatus: func() ETunnelStatus { return ETunnelStatus{} },
	})
	startRun(t, app)
	typeAndEnter(sim, "/et setup MySub.Example Et_ABCdef123")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && gotToken == "" {
		time.Sleep(15 * time.Millisecond)
	}
	if gotSub != "mysub.example" || gotToken != "Et_ABCdef123" {
		t.Fatalf("OnETunnelSetup got subdomain=%q token=%q, want mysub.example / Et_ABCdef123 (subdomain is DNS, token is verbatim)", gotSub, gotToken)
	}
}
