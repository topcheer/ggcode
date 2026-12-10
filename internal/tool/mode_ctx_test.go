package tool

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
)

// testModeSwitcher is the session a host publishes on a context.
type testModeSwitcher struct {
	mode permission.PermissionMode
}

func (s *testModeSwitcher) Mode() permission.PermissionMode { return s.mode }

func (s *testModeSwitcher) SetMode(mode permission.PermissionMode) { s.mode = mode }

// testFullSwitcher also satisfies the plan-mode part of ModeSwitcher, so it
// can be the switcher a tool was wired with at startup.
type testFullSwitcher struct {
	testModeSwitcher
}

func (s *testFullSwitcher) RememberMode(mode permission.PermissionMode) permission.PermissionMode {
	s.mode = mode
	return mode
}

func (s *testFullSwitcher) RestoreMode(permission.PermissionMode) permission.PermissionMode {
	return s.mode
}

func TestContextModeIsOnlyThereWhenTheHostPublishedOne(t *testing.T) {
	if mode, ok := ContextMode(context.Background()); ok {
		t.Errorf("no session was published, got mode %v", mode)
	}

	bypass := WithModeSwitcher(context.Background(), &testModeSwitcher{mode: permission.BypassMode})
	if mode, ok := ContextMode(bypass); !ok || mode != permission.BypassMode {
		t.Errorf("ContextMode = (%v, %v), want (bypass, true)", mode, ok)
	}

	// The innermost session wins, as for any context value.
	inner := WithModeSwitcher(bypass, &testModeSwitcher{mode: permission.SupervisedMode})
	if mode, ok := ContextMode(inner); !ok || mode != permission.SupervisedMode {
		t.Errorf("ContextMode = (%v, %v), want (supervised, true)", mode, ok)
	}
}

func TestCommandGateFollowsTheSessionModeOnTheContext(t *testing.T) {
	// A registry shared between sessions builds its tools with one policy; the
	// session that issued the call is the one that must decide.
	toolPolicy := permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode)
	rc := RunCommand{Policy: toolPolicy}
	gate := NewCommandGate()
	const asks = "echo xxx | base64 -d | sh"
	if r := gate.Check(asks); !r.NeedsConfirmation() {
		t.Fatalf("the sample command must ask, got %v", r.Behavior)
	}

	session := &testModeSwitcher{mode: permission.SupervisedMode}
	ctx := WithModeSwitcher(context.Background(), session)
	if _, _, blocked := rc.applyCommandGateCtx(ctx, gate, asks); blocked == "" {
		t.Fatal("a supervised session must meet the confirmation gate although the tool's own policy is bypass")
	}

	// The legacy alias is a cruise mode, as everywhere else.
	session.SetMode(permission.AutopilotMode)
	if _, _, blocked := rc.applyCommandGateCtx(ctx, gate, asks); blocked != "" {
		t.Fatalf("an autopilot session must not be gated, got %q", blocked)
	}

	// Without a session on the context the tool's own policy decides.
	if _, _, blocked := rc.applyCommandGateCtx(context.Background(), gate, asks); blocked != "" {
		t.Fatalf("bypass tool policy must not be gated, got %q", blocked)
	}
	supervised := RunCommand{Policy: permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)}
	if _, _, blocked := supervised.applyCommandGateCtx(context.Background(), gate, asks); blocked == "" {
		t.Fatal("a supervised tool policy must be gated")
	}
}

func TestSwitchModeToolActsOnTheSessionFromTheContext(t *testing.T) {
	// One registry, two sessions: the tool was wired with session A's
	// switcher; a call made under session B's context must switch B only.
	a := &testFullSwitcher{testModeSwitcher{mode: permission.SupervisedMode}}
	b := &testModeSwitcher{mode: permission.SupervisedMode}

	switchTool := NewSwitchModeTool(nil)
	switchTool.SetSwitcher(a)

	args, err := json.Marshal(map[string]string{"mode": "bypass", "description": "test"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := switchTool.Execute(WithModeSwitcher(context.Background(), b), args)
	if err != nil {
		t.Fatalf("switch_mode: %v", err)
	}
	if result.IsError {
		t.Fatalf("switch_mode failed: %s", result.Content)
	}
	if b.mode != permission.BypassMode {
		t.Errorf("the session that made the call is in %v, want bypass", b.mode)
	}
	if a.mode != permission.SupervisedMode {
		t.Errorf("the other session was switched to %v, want it left in supervised", a.mode)
	}

	// Without a session on the context the wired switcher is used, as before.
	if _, err := switchTool.Execute(context.Background(), args); err != nil || a.mode != permission.BypassMode {
		t.Errorf("the wired switcher must still be used without a context session: err=%v mode=%v", err, a.mode)
	}
}
