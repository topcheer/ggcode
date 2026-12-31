package im

import (
	"errors"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

func newVisionTurnBridge(t *testing.T, agentVision bool, userModel string) (*DaemonBridge, *[]string) {
	t.Helper()
	mgr := NewManager()
	emitter := NewIMEmitter(mgr, "en", t.TempDir())
	prov := &daemonBridgeMetricsProvider{}
	registry := tool.NewRegistry()
	ag := agent.NewAgent(prov, registry, "vision-turn-test", 1)
	ag.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, []string{t.TempDir()}, permission.SupervisedMode))
	ag.SetSupportsVision(agentVision)

	var ses *session.Session
	if userModel != "" {
		ses = &session.Session{ID: "vision-turn", Model: userModel}
	}
	bridge := NewDaemonBridge(mgr, ag, emitter, nil, ses)

	calls := &[]string{}
	bridge.SetVisionTurnHook(
		func() string { return "vision-model" },
		func(model string) error {
			*calls = append(*calls, model)
			return nil
		})
	return bridge, calls
}

func TestBeginVisionTurn_SwitchAndRestore(t *testing.T) {
	bridge, calls := newVisionTurnBridge(t, false, "user-model")
	content := []provider.ContentBlock{
		{Type: "text", Text: "hello"},
		{Type: "image", ImageMIME: "image/png"},
	}

	restore, switched := bridge.beginVisionTurn(content)
	if !switched {
		t.Fatal("expected switched=true when a vision model is available")
	}
	if len(*calls) != 1 || (*calls)[0] != "vision-model" {
		t.Fatalf("expected switch to vision-model, got %v", *calls)
	}
	restore()
	restore()
	if len(*calls) != 2 || (*calls)[1] != "user-model" {
		t.Fatalf("expected restore to user-model, got %v", *calls)
	}
}

func TestBeginVisionTurn_NoImageNoSwitch(t *testing.T) {
	bridge, calls := newVisionTurnBridge(t, false, "user-model")
	restore, switched := bridge.beginVisionTurn([]provider.ContentBlock{{Type: "text", Text: "plain"}})
	if switched {
		t.Fatal("expected switched=false for text-only content")
	}
	restore()
	if len(*calls) != 0 {
		t.Fatalf("expected no switch for text-only content, got %v", *calls)
	}
}

func TestBeginVisionTurn_VisionAgentNoSwitch(t *testing.T) {
	bridge, calls := newVisionTurnBridge(t, true, "user-model")
	restore, switched := bridge.beginVisionTurn([]provider.ContentBlock{{Type: "image", ImageMIME: "image/png"}})
	if switched {
		t.Fatal("expected switched=false when agent already has vision")
	}
	restore()
	if len(*calls) != 0 {
		t.Fatalf("expected no switch when agent already has vision, got %v", *calls)
	}
}

func TestBeginVisionTurn_NoSessionKeepsSwitchUntilNoop(t *testing.T) {

	bridge, calls := newVisionTurnBridge(t, false, "")
	restore, switched := bridge.beginVisionTurn([]provider.ContentBlock{{Type: "image", ImageMIME: "image/png"}})
	if !switched {
		t.Fatal("expected switched=true for image content without session model")
	}
	if len(*calls) != 1 {
		t.Fatalf("expected turn switch, got %v", *calls)
	}
	restore()
	if len(*calls) != 1 {
		t.Fatalf("restore must be a no-op without a session model, got %v", *calls)
	}
}

// The shared helper's degrade branches - the tui2 IM bridge runs the same
// code through VisionTurnHooks: without a usable vision model, or when the
// switch fails, the turn is not switched, the restore never switches, and
// the caller strips the images (text-only).
func TestVisionTurnHooksDegradeToTextOnly(t *testing.T) {
	newAgent := func(vision bool) *agent.Agent {
		ag := agent.NewAgent(&daemonBridgeMetricsProvider{}, tool.NewRegistry(), "vision-turn-hooks", 1)
		ag.SetSupportsVision(vision)
		return ag
	}
	image := []provider.ContentBlock{{Type: "image", ImageMIME: "image/png"}}
	cases := []struct {
		name  string
		agent *agent.Agent
		hooks VisionTurnHooks
	}{
		{name: "hooks not installed", agent: newAgent(false), hooks: VisionTurnHooks{}},
		{name: "select only", agent: newAgent(false), hooks: VisionTurnHooks{Select: func() string { return "vision-model" }}},
		{name: "no comparable vision model", agent: newAgent(false), hooks: VisionTurnHooks{Select: func() string { return "" }, Switch: func(string) error { return errors.New("must not switch") }}},
		{name: "vision model is the user model", agent: newAgent(false), hooks: VisionTurnHooks{Select: func() string { return "user-model" }, Switch: func(string) error { return errors.New("must not switch") }}},
		{name: "switch fails", agent: newAgent(false), hooks: VisionTurnHooks{Select: func() string { return "vision-model" }, Switch: func(string) error { return errors.New("endpoint down") }}},
		{name: "agent already sees images", agent: newAgent(true), hooks: VisionTurnHooks{Select: func() string { return "vision-model" }, Switch: func(string) error { return errors.New("must not switch") }}},
		{name: "no agent", agent: nil, hooks: VisionTurnHooks{Select: func() string { return "vision-model" }, Switch: func(string) error { return errors.New("must not switch") }}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restore, switched := tc.hooks.BeginVisionTurn(tc.agent, "user-model", image)
			if switched {
				t.Fatal("expected switched=false on the text-only path")
			}
			restore()
		})
	}
	// Text-only content never switches, hooks or not.
	hooks := VisionTurnHooks{Select: func() string { return "vision-model" }, Switch: func(string) error { return errors.New("must not switch") }}
	if restore, switched := hooks.BeginVisionTurn(newAgent(false), "user-model", []provider.ContentBlock{{Type: "text", Text: "plain"}}); switched {
		t.Fatal("expected switched=false for text-only content")
	} else {
		restore()
	}
}
