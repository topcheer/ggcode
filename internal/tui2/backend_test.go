package tui2

import (
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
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
	backend.AllowToolAlways("bash")
	if got := policy.GetDecision("bash"); got != permission.Allow {
		t.Fatalf("decision after AllowToolAlways = %v want allow", got)
	}
	backend.AllowToolAlways("   ")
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
