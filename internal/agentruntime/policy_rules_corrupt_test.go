package agentruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/permission"
)

// A corrupt permission_rules.json used to degrade to "no rules". Persisted
// deny rules and ask pins are mode-independent, so in bypass mode that meant
// auto-running exactly the commands the user had forbidden. The policy must
// fail closed instead: supervised (ask) for the session plus a clear log line.
func TestBuildInteractivePermissionPolicy_CorruptRulesFileFailsClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rulesPath := permission.RulesFilePath(config.ConfigDir())
	if err := os.MkdirAll(filepath.Dir(rulesPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rulesPath, []byte(`{"tool_overrides":{"write_file":"deny"},"command_deny_patterns":["rm -rf*"`), 0644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var lines []string
	debug.SetLiveSink(func(_ string, msg string) {
		mu.Lock()
		lines = append(lines, msg)
		mu.Unlock()
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })

	cfg := config.DefaultConfig()
	cfg.AllowedDirs = []string{"."}
	cfg.ToolPerms = map[string]config.ToolPermission{"read_file": "allow"}
	wd := t.TempDir()

	policy := BuildInteractivePermissionPolicy(cfg, wd, true /* bypass */)
	if policy == nil {
		t.Fatal("expected policy")
	}
	if got := policy.Mode(); got != permission.SupervisedMode {
		t.Fatalf("corrupt rules file must fail closed to supervised mode, got %v", got)
	}
	// The agent derives its mode from policy.Mode() (Agent.currentMode), so the
	// supervised permission prompts apply to this session instead of bypass
	// auto-running what the lost deny rules used to forbid.
	if policy.Mode().IsCruiseMode() {
		t.Fatal("policy must not remain in a cruise (bypass) mode with a corrupt rules file")
	}
	if cfg.DefaultMode != "" && cfg.DefaultMode != "supervised" {
		t.Fatalf("test fixture must not pin a mode: %q", cfg.DefaultMode)
	}

	mu.Lock()
	joined := strings.Join(lines, "\n")
	mu.Unlock()
	if !strings.Contains(joined, "rules file") || !strings.Contains(joined, rulesPath) {
		t.Fatalf("expected an explicit unusable-rules-file log naming %s, got %q", rulesPath, joined)
	}
}

func TestBuildInteractivePermissionPolicy_ValidRulesKeepBypassAndDenies(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rulesPath := permission.RulesFilePath(config.ConfigDir())
	if err := permission.SaveRules(rulesPath, permissionRulesFileWithDeny()); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.AllowedDirs = []string{"."}
	wd := t.TempDir()
	policy := BuildInteractivePermissionPolicy(cfg, wd, true)
	if got := policy.Mode(); got != permission.BypassMode {
		t.Fatalf("valid rules file must not change the mode, got %v", got)
	}
	input, _ := json.Marshal(map[string]any{"command": "rm -rf ./build"})
	if d, _ := policy.Check("run_command", input); d != permission.Deny {
		t.Fatalf("persisted deny rule must still deny in bypass mode, got %v", d)
	}
}

func permissionRulesFileWithDeny() *permission.PermissionRulesFile {
	return &permission.PermissionRulesFile{
		ToolOverrides:        map[string]string{"write_file": "deny"},
		CommandAllowPatterns: []string{},
		CommandDenyPatterns:  []string{"rm -rf*"},
	}
}
