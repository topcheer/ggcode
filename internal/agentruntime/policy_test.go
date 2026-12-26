package agentruntime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
)

// pipe mode used to build its policy from cfg.ToolPerms only; the persisted
// permission_rules.json (TUI "always allow" / deny / command patterns) was
// never layered on, so a TUI-saved `deny` ran silently under `ggcode -p`.
func TestApplyPersistedPermissionRulesAppliesDenyAndCommandPatterns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permission_rules.json")
	rules := `{"tool_overrides":{"write_file":"deny"},"command_allow_patterns":[],"command_deny_patterns":["git push*"]}`
	if err := os.WriteFile(path, []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	if d, _ := policy.Check("write_file", nil); d != permission.Allow {
		t.Fatalf("precondition: unruled write_file in supervised mode = %v, want allow", d)
	}
	ApplyPersistedPermissionRules(policy, path)
	if d, err := policy.Check("write_file", nil); err != nil || d != permission.Deny {
		t.Fatalf("write_file after applying persisted rules = %v (%v), want deny", d, err)
	}
	if d, err := policy.Check("run_command", []byte(`{"command":"git push origin main"}`)); err != nil || d != permission.Deny {
		t.Fatalf("persisted command deny pattern = %v (%v), want deny", d, err)
	}
}

// A corrupt rules file fails closed: no rules are taken from it and a cruise
// (bypass) policy drops to supervised so the forbidden commands cannot run.
func TestApplyPersistedPermissionRulesFailsClosedOnCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permission_rules.json")
	if err := os.WriteFile(path, []byte(`{"tool_overrides": `), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode)
	ApplyPersistedPermissionRules(policy, path)
	if got := policy.Mode(); got != permission.SupervisedMode {
		t.Fatalf("mode after a corrupt rules file = %v, want supervised (fail closed)", got)
	}
	// A missing file is "no rules yet": the mode is untouched.
	untouched := permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode)
	ApplyPersistedPermissionRules(untouched, filepath.Join(t.TempDir(), "missing.json"))
	if got := untouched.Mode(); got != permission.BypassMode {
		t.Fatalf("mode with no rules file = %v, want bypass (unchanged)", got)
	}
}
