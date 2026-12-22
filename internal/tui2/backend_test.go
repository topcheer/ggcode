package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/session"
)

func TestAgentBackendPolicyModeAndAllowAlways(t *testing.T) {
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.PlanMode)
	backend := NewAgentBackend(nil, policy)
	if got := backend.Info().Mode; got != "plan" {
		t.Fatalf("Info().Mode = %q want plan", got)
	}
	if got := policy.GetDecision("bash"); got != permission.Ask {
		t.Fatalf("initial decision = %v want ask", got)
	}
	t.Setenv("HOME", t.TempDir()) // AllowToolAlways persists to permission_rules.json
	if rule := backend.AllowToolAlways("bash", ""); rule != "bash" {
		t.Fatalf("rule = %q want bash", rule)
	}
	if got := policy.GetDecision("bash"); got != permission.Allow {
		t.Fatalf("decision after AllowToolAlways = %v want allow", got)
	}
	backend.AllowToolAlways("   ", "")
	if got := policy.GetDecision("bash"); got != permission.Allow {
		t.Fatalf("blank AllowToolAlways changed decision to %v", got)
	}
}

func TestCompactTitle(t *testing.T) {
	if got := compactTitle("  hello\n  world\tagain  ", 48); got != "hello world again" {
		t.Fatalf("compactTitle = %q", got)
	}
	long := "abcdefghij"
	if got := compactTitle(long, 4); got != "abcd\u2026" {
		t.Fatalf("compactTitle truncation = %q", got)
	}
}

func TestAgentBackendInfoPrefersAttachedSessionSelection(t *testing.T) {
	backend := NewAgentBackend(nil, nil)
	backend.AttachSession(nil, &session.Session{
		Vendor:   "deepseek-vendor",
		Endpoint: "api",
		Model:    "deepseek-flash",
	})
	info := backend.Info()
	if info.Vendor != "deepseek-vendor" || info.Endpoint != "api" || info.Model != "deepseek-flash" {
		t.Fatalf("Info selection = %+v", info)
	}
}

func TestAgentBackendExplicitModeAndEffortValidation(t *testing.T) {
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	backend := NewAgentBackend(nil, policy)
	mode, err := backend.SetPermissionMode("autopilot")
	if err != nil || mode != "bypass" || policy.Mode() != permission.BypassMode {
		t.Fatalf("SetPermissionMode autopilot = %q err=%v policy=%v", mode, err, policy.Mode())
	}
	if _, err := backend.SetPermissionMode("plan"); err == nil {
		t.Fatal("SetPermissionMode plan should be rejected")
	}
	if _, err := backend.SetPermissionMode("nonsense"); err == nil || !strings.Contains(err.Error(), "invalid mode") {
		t.Fatalf("SetPermissionMode nonsense err = %v", err)
	}
	if _, ok := backend.SetReasoningEffort("high"); ok {
		t.Fatal("SetReasoningEffort without agent should report unsupported")
	}
}
