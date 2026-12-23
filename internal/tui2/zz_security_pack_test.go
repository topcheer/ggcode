package tui2

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
)

// "Always allow" is a persisted rule, not a session-only override
// (tui2-retirement audit F5): a shell command yields its prefix pattern,
// another tool a per-tool override, and both land in permission_rules.json.
func TestAgentBackendAllowAlwaysPersistsPrefixRule(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	backend := NewAgentBackend(nil, policy)

	if rule := backend.AllowToolAlways("run_command", `{"command":"npm test -run x"}`); rule != "npm test*" {
		t.Fatalf("rule = %q, want npm test*", rule)
	}
	if d, err := policy.Check("run_command", json.RawMessage(`{"command":"npm test -run y"}`)); err != nil || d != permission.Allow {
		t.Fatalf("sibling command decision = %v, %v; want allow without asking", d, err)
	}
	if rule := backend.AllowToolAlways("write_file", `{"path":"a.txt","content":"x"}`); rule != "write_file" {
		t.Fatalf("rule = %q, want write_file", rule)
	}
	if got := policy.GetDecision("write_file"); got != permission.Allow {
		t.Fatalf("decision after always-allow = %v want allow", got)
	}
	loaded := permission.LoadRules(permission.RulesFilePath(config.ConfigDir()))
	if loaded == nil || loaded.ToolOverrides["write_file"] != "allow" {
		t.Fatalf("tool override not persisted: %+v", loaded)
	}
	if !containsString(loaded.CommandAllowPatterns, "npm test*") {
		t.Fatalf("command pattern not persisted: %+v", loaded.CommandAllowPatterns)
	}
	if rule := backend.AllowToolAlways("   ", ""); rule != "" {
		t.Fatalf("blank tool name recorded %q", rule)
	}
}

func TestAlwaysAllowToastNamesTheRule(t *testing.T) {
	var sh *Shell // nil Shell: trUI passes English through
	if got := sh.alwaysAllowToast("run_command", "npm test*"); !strings.Contains(got, "npm test*") || !strings.Contains(got, "saved") {
		t.Fatalf("toast = %q", got)
	}
	if got := sh.alwaysAllowToast("write_file", "write_file"); strings.Contains(got, "*") || !strings.Contains(got, "saved") {
		t.Fatalf("tool-only toast should name the tool and say it is saved: %q", got)
	}
}

// Turn failures go through the friendly, language-aware mapping whose raw
// fallback masks key-shaped secrets (audit S1#69): a key echoed back by a
// gateway never reaches the transcript.
func TestUserFacingErrorIsFriendlyAndRedacted(t *testing.T) {
	sh := &Shell{language: "zh"}
	if got := sh.userFacingError(errors.New("upstream rejected key sk-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx for tenant")); strings.Contains(got, "sk-abcdef") {
		t.Fatalf("api key not masked: %q", got)
	}
	if got := sh.userFacingError(errors.New("context length exceeded")); !strings.Contains(got, "过长") {
		t.Fatalf("zh mapping missing: %q", got)
	}
	en := &Shell{language: "en"}
	if got := en.userFacingError(errors.New("context length exceeded")); !strings.Contains(got, "exceeds model context") {
		t.Fatalf("en mapping missing: %q", got)
	}
	if got := (&Shell{language: "en"}).userFacingError(nil); got != "" {
		t.Fatalf("nil error rendered as %q", got)
	}
}
