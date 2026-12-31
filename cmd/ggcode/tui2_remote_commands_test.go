package main

import (
	"context"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/go-opentui/opentui"
)

// IM slash commands never reach the local dispatcher: the shared registry
// answers on the channel, keeps the im.remote_dangerous_commands gate on
// /mode and refuses TUI-only commands (a remote /quit must not exit the TUI).
func TestIMBridgeRemoteSlashCommandsGoThroughRegistry(t *testing.T) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	submitted := make(chan string, 4)
	sh := tui2.New(tui2.Options{
		App: app, SessionName: "remote-slash",
		OnSubmit:     func(text string) { submitted <- text },
		OnUserPrompt: func(string, string) {},
	})
	startTUI2App(t, app)

	sink := &recordingSink{}
	var switched []string
	bridge := &tui2IMBridge{shell: func() *tui2.Shell { return sh }, emitter: sink, lang: "en"}
	bridge.remote = newTUI2RemoteSlash(tui2RemoteSlashOptions{
		SwitchMode: func(mode string) error { switched = append(switched, mode); return nil },
	})
	inbound := func(text string) im.InboundMessage {
		return im.InboundMessage{Text: text, Envelope: im.Envelope{Adapter: "ggcode03"}}
	}
	last := func() string {
		if len(sink.texts) == 0 {
			return ""
		}
		return sink.texts[len(sink.texts)-1]
	}

	for _, c := range []struct{ text, want string }{
		// /quit is refused as a TUI-only command (it used to answer "Unknown
		// command: /quit" - audit follow-up 16).
		{"/quit", "interactive TUI command"},
		{"/mode bypass", "remote_dangerous_commands"},
		{"/mode autopilot", "remote_dangerous_commands"},
		{"/cost", "/cost"},
		{"/help", "/mode"},
		{"/status", "interactive TUI command"},
	} {
		if err := bridge.SubmitInboundMessage(context.Background(), inbound(c.text)); err != nil {
			t.Fatalf("%s: %v", c.text, err)
		}
		if got := last(); !strings.Contains(got, c.want) {
			t.Fatalf("%s receipt = %q, want it to contain %q", c.text, got, c.want)
		}
	}
	if len(switched) != 0 {
		t.Fatalf("a gated /mode must not switch, got %v", switched)
	}
	select {
	case got := <-submitted:
		t.Fatalf("slash command leaked into the local dispatcher: %q", got)
	default:
	}

	// With the opt-in the switch goes through the frontend's own path.
	allowed := true
	bridge.remote = newTUI2RemoteSlash(tui2RemoteSlashOptions{
		SwitchMode:      func(mode string) error { switched = append(switched, mode); return nil },
		RemoteDangerous: &allowed,
	})
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("/mode bypass")); err != nil {
		t.Fatal(err)
	}
	if len(switched) != 1 || switched[0] != "bypass" {
		t.Fatalf("opted-in /mode bypass should switch through the frontend, got %v", switched)
	}
	if got := last(); !strings.Contains(got, "bypass") {
		t.Fatalf("switch receipt = %q", got)
	}

	// Plain prompts are untouched by the registry.
	before := len(sink.texts)
	if err := bridge.SubmitInboundMessage(context.Background(), inbound("hello from IM")); err != nil {
		t.Fatal(err)
	}
	if len(sink.texts) != before {
		t.Fatalf("a plain prompt must not produce a command receipt: %q", sink.texts[before:])
	}
}

// Remote /provider, /model and /config keep the legacy semantics: no
// arguments summarize, a bare model keeps vendor and endpoint, a provider
// switch falls back to the endpoint's first model when needed.
func TestTUI2SwitchModelSemantics(t *testing.T) {
	cfg := &config.Config{
		Vendor: "openai", Endpoint: "default", Model: "gpt-a",
		Vendors: map[string]config.VendorConfig{
			"openai": {Endpoints: map[string]config.EndpointConfig{
				"default": {DisplayName: "OpenAI", BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-a", "gpt-b"}},
			}},
			"other": {Endpoints: map[string]config.EndpointConfig{
				"eu": {DisplayName: "Other EU", BaseURL: "https://eu.example.com/v1", Models: []string{"m1", "m2"}},
			}},
		},
	}
	var applied [][3]string
	apply := func(vendor, endpoint, model string) error {
		applied = append(applied, [3]string{vendor, endpoint, model})
		return nil
	}
	summary, err := tui2SwitchModel(cfg, apply, "", "", "")
	if err != nil || !strings.Contains(summary, "gpt-a") || len(applied) != 0 {
		t.Fatalf("summary = %q, %v, applied %v", summary, err, applied)
	}
	if _, err := tui2SwitchModel(cfg, apply, "", "", "gpt-b"); err != nil || applied[len(applied)-1] != [3]string{"openai", "default", "gpt-b"} {
		t.Fatalf("bare /model: %v applied %v", err, applied)
	}
	if _, err := tui2SwitchModel(cfg, apply, "other", "", ""); err != nil || applied[len(applied)-1] != [3]string{"other", "eu", "m1"} {
		t.Fatalf("/provider other must pick the first endpoint and model: %v applied %v", err, applied)
	}
	if _, err := tui2SwitchModel(cfg, apply, "missing", "", ""); err == nil {
		t.Fatal("unknown vendor must fail")
	}
	if cfg.Vendor != "other" || cfg.Endpoint != "eu" || cfg.Model != "m1" {
		t.Fatalf("active selection not updated: %s/%s/%s", cfg.Vendor, cfg.Endpoint, cfg.Model)
	}
}

// TestRestoreSessionPermissionMode covers audit S2#86: a session saved as
// supervised resumes supervised even when the process policy started in
// bypass; an empty saved mode leaves the policy alone.
func TestRestoreSessionPermissionMode(t *testing.T) {
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode)
	backend := tui2.NewAgentBackend(nil, policy)
	restoreSessionPermissionMode(backend, &session.Session{ID: "s1", PermissionMode: "supervised"})
	if got := policy.Mode(); got != permission.SupervisedMode {
		t.Fatalf("mode after restore = %v want supervised", got)
	}
	if got := backend.Info().Mode; got != "supervised" {
		t.Fatalf("Info().Mode = %q want supervised", got)
	}
	policy2 := permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode)
	backend2 := tui2.NewAgentBackend(nil, policy2)
	restoreSessionPermissionMode(backend2, &session.Session{ID: "s2"})
	if got := policy2.Mode(); got != permission.BypassMode {
		t.Fatalf("empty saved mode changed policy to %v", got)
	}
}
