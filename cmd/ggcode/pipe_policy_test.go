package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
)

// RunPipe builds its policy through pipePolicy; the persisted
// permission_rules.json (TUI "always allow" / deny / command patterns) must be
// layered on top of cfg.ToolPerms, with the explicit --allow flags winning over
// both - a TUI-saved `deny` used to run silently under `ggcode -p`.
func TestPipePolicyAppliesPersistedRulesUnderAllowFlags(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rules := `{"tool_overrides":{"write_file":"deny","edit_file":"deny"},"command_allow_patterns":[],"command_deny_patterns":["git push*"]}`
	if err := os.WriteFile(filepath.Join(cfgDir, "permission_rules.json"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{ToolPerms: map[string]config.ToolPermission{"read_file": "deny"}}

	policy := pipePolicy(cfg, nil, nil, []string{"edit_file"}, false)
	if d, err := policy.Check("write_file", nil); err != nil || d != permission.Deny {
		t.Fatalf("write_file with a persisted deny = %v (%v), want deny", d, err)
	}
	if d, err := policy.Check("run_command", []byte(`{"command":"git push origin main"}`)); err != nil || d != permission.Deny {
		t.Fatalf("persisted command deny pattern = %v (%v), want deny", d, err)
	}
	if d, err := policy.Check("read_file", nil); err != nil || d != permission.Deny {
		t.Fatalf("cfg tool perm deny = %v (%v), want deny", d, err)
	}
	if d, err := policy.Check("edit_file", nil); err != nil || d != permission.Allow {
		t.Fatalf("--allow edit_file over a persisted deny = %v (%v), want allow", d, err)
	}
	if got := policy.Mode(); got != permission.AutoMode {
		t.Fatalf("mode without --bypass and the supervised default = %v, want auto", got)
	}
}
