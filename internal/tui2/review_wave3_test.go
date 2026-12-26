package tui2

import (
	"context"
	"testing"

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
	// The save callback writes on the UI goroutine: wait for it and read
	// the value there too (a poll from the test goroutine is a data race
	// under -race).
	waitForUI(t, app, "adapter saved", func() bool { return saved.Platform != "" })
	var got IMAdapterConfigInfo
	uiEval(t, app, func() bool { got = saved; return true })
	if got.Platform != "dummy" {
		t.Fatalf("saved platform = %q, want the adapter's own platform kept", got.Platform)
	}
	if got.Name != "lab-bot" {
		t.Fatalf("saved name = %q", got.Name)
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
	// OnETunnelSetup writes on the UI goroutine: wait for it and read the
	// values there (a poll from the test goroutine is a data race under
	// -race).
	waitForUI(t, app, "et setup delivered", func() bool { return gotToken != "" })
	var sub, token string
	uiEval(t, app, func() bool { sub, token = gotSub, gotToken; return true })
	if sub != "mysub.example" || token != "Et_ABCdef123" {
		t.Fatalf("OnETunnelSetup got subdomain=%q token=%q, want mysub.example / Et_ABCdef123 (subdomain is DNS, token is verbatim)", sub, token)
	}
}
