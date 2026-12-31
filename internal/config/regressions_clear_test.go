// clear regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/hooks"
)

// ---- from zz_hooks_clear_repro_test.go ----

func TestInstanceHooksClearToEmptySilentlyLost(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	globalPath := filepath.Join(tmpDir, "ggcode.yaml")

	if err := os.WriteFile(globalPath, []byte("language: en\n"), 0644); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	instPath := filepath.Join(InstanceDir(workspace), "ggcode.yaml")

	cfg, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}
	cfg.Hooks.PreToolUse = []hooks.Hook{{Match: "*", Command: "echo A"}}
	if err := cfg.SaveInstance(workspace); err != nil {
		t.Fatalf("SaveInstance(set): %v", err)
	}
	instData, err := os.ReadFile(instPath)
	if err != nil || !strings.Contains(string(instData), "echo A") {
		t.Fatalf("precondition: instance file should carry hook A; err=%v data=%s", err, instData)
	}

	cfg2, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(cfg2.Hooks.PreToolUse) == 0 {
		t.Fatal("precondition: reloaded merged config should carry hook A from instance file")
	}
	cfg2.Hooks.PreToolUse = nil
	cfg2.Hooks.PostToolUse = nil
	if err := cfg2.SaveInstance(workspace); err != nil {
		t.Fatalf("SaveInstance(clear): %v", err)
	}

	instData, err = os.ReadFile(instPath)
	if err == nil {
		if strings.Contains(string(instData), "echo A") {
			t.Errorf("#4315 regression (write side): cleared hooks still on disk after SaveInstance")
		}
	} else if !os.IsNotExist(err) {
		t.Fatalf("read instance file after clear: %v", err)
	}

	cfg3, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload after clear: %v", err)
	}
	if len(cfg3.Hooks.PreToolUse) != 0 || len(cfg3.Hooks.PostToolUse) != 0 {
		t.Errorf("#4315 regression (read side): cleared hooks resurrected on reload: pre=%d post=%d", len(cfg3.Hooks.PreToolUse), len(cfg3.Hooks.PostToolUse))
	}
}

// ---- from zz_issue1519_test.go ----

func TestIssue1519C_ClearToDefaultReachesDelta(t *testing.T) {
	var c Config
	delta := map[string]interface{}{}
	c.diffInt("max_iterations", 0, 80, delta)
	if v, ok := delta["max_iterations"]; !ok || v != 0 {
		t.Fatalf("reset-to-0 must be recorded, got %v %v", delta, ok)
	}
	c.diffScalar("system_prompt", "", "old prompt", delta)
	if v, ok := delta["system_prompt"]; !ok || v != "" {
		t.Fatalf("clear-to-empty must be recorded, got %v %v", delta, ok)
	}

	quiet := map[string]interface{}{}
	c.diffInt("max_iterations", 80, 80, quiet)
	if _, ok := quiet["max_iterations"]; ok {
		t.Fatalf("unchanged value must not enter delta: %v", quiet)
	}
}

func TestIssue1519B_MigrationRemovesLegacy(t *testing.T) {
	ws := t.TempDir()
	legacyDir := filepath.Join(ws, ".ggcode")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(legacyDir, "a2a.yaml")
	if err := os.WriteFile(legacy, []byte("port: 7777\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", ws)
	if !MigrateA2AYaml(ws) {
		t.Fatal("migration must succeed")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy file must be removed after migration, stat err=%v", err)
	}
	if !HasInstanceConfig(ws) {
		t.Fatal("instance config must exist after migration")
	}
}

// ---- from zz_issue2936_test.go ----

func TestIssue2936NestedZeroResetOverwritesStaleDiskValue(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	globalPath := writeGlobalConfig(t, tmpDir)
	workspace := t.TempDir()

	cfg, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	cfg.Swarm.MaxTeammatesPerTeam = 30
	cfg.Swarm.PollInterval = 45 * time.Second
	if err := cfg.SaveInstanceScoped(workspace); err != nil {
		t.Fatalf("SaveInstanceScoped (override): %v", err)
	}
	instPath := filepath.Join(InstanceDir(workspace), "ggcode.yaml")
	instData, err := os.ReadFile(instPath)
	if err != nil {
		t.Fatalf("reading instance config: %v", err)
	}
	if !strings.Contains(string(instData), "max_teammates_per_team: 30") {
		t.Fatalf("override not persisted; got:\n%s", instData)
	}

	cfg2, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if cfg2.Swarm.MaxTeammatesPerTeam != 30 {
		t.Fatalf("precondition: expected stale 30 to resurrect pre-fix, got %d", cfg2.Swarm.MaxTeammatesPerTeam)
	}
	cfg2.Swarm.MaxTeammatesPerTeam = 0
	cfg2.Swarm.PollInterval = 0
	if err := cfg2.SaveInstanceScoped(workspace); err != nil {
		t.Fatalf("SaveInstanceScoped (reset): %v", err)
	}

	cfg3, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload after reset: %v", err)
	}
	if cfg3.Swarm.MaxTeammatesPerTeam != 0 {
		t.Errorf("swarm.max_teammates_per_team resurrected as %d; reset was dropped by zero-value suppression", cfg3.Swarm.MaxTeammatesPerTeam)
	}
	if cfg3.Swarm.PollInterval != 0 {
		t.Errorf("swarm.poll_interval resurrected as %v", cfg3.Swarm.PollInterval)
	}
}

func TestIssue2936NestedResetAllAffectedFields(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	globalPath := writeGlobalConfig(t, tmpDir)
	workspace := t.TempDir()

	cfg, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	cfg.SubAgents.MaxConcurrent = 5
	cfg.SubAgents.Timeout = 2 * time.Minute
	cfg.Swarm.MaxTeammatesPerTeam = 30
	cfg.Swarm.TeammateTimeout = 90 * time.Second
	cfg.Swarm.InboxSize = 64
	cfg.Swarm.PollInterval = 45 * time.Second
	if err := cfg.SaveInstanceScoped(workspace); err != nil {
		t.Fatalf("SaveInstanceScoped: %v", err)
	}

	cfg2, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	cfg2.SubAgents.MaxConcurrent = 0
	cfg2.SubAgents.Timeout = 0
	cfg2.Swarm.MaxTeammatesPerTeam = 0
	cfg2.Swarm.TeammateTimeout = 0
	cfg2.Swarm.InboxSize = 0
	cfg2.Swarm.PollInterval = 0
	if err := cfg2.SaveInstanceScoped(workspace); err != nil {
		t.Fatalf("SaveInstanceScoped (reset): %v", err)
	}

	cfg3, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload after reset: %v", err)
	}
	if cfg3.SubAgents.MaxConcurrent != 0 {
		t.Errorf("subagents.max_concurrent resurrected as %d", cfg3.SubAgents.MaxConcurrent)
	}
	if cfg3.SubAgents.Timeout != 0 {
		t.Errorf("subagents.timeout resurrected as %v", cfg3.SubAgents.Timeout)
	}
	if cfg3.Swarm.MaxTeammatesPerTeam != 0 {
		t.Errorf("swarm.max_teammates_per_team resurrected as %d", cfg3.Swarm.MaxTeammatesPerTeam)
	}
	if cfg3.Swarm.TeammateTimeout != 0 {
		t.Errorf("swarm.teammate_timeout resurrected as %v", cfg3.Swarm.TeammateTimeout)
	}
	if cfg3.Swarm.InboxSize != 0 {
		t.Errorf("swarm.inbox_size resurrected as %d", cfg3.Swarm.InboxSize)
	}
	if cfg3.Swarm.PollInterval != 0 {
		t.Errorf("swarm.poll_interval resurrected as %v", cfg3.Swarm.PollInterval)
	}
}

func TestIssue2936ImpersonationHeaderSwapAndClear(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	globalPath := writeGlobalConfig(t, tmpDir)
	workspace := t.TempDir()

	cfg, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	cfg.Impersonation.CustomHeaders = map[string]string{"x-a": "1"}
	if err := cfg.SaveInstanceScoped(workspace); err != nil {
		t.Fatalf("SaveInstanceScoped: %v", err)
	}

	cfg2, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if cfg2.Impersonation.CustomHeaders["x-a"] != "1" {
		instData2, _ := os.ReadFile(filepath.Join(InstanceDir(workspace), "ggcode.yaml"))
		t.Fatalf("precondition: initial header not persisted: %#v; instance file:\n%s", cfg2.Impersonation.CustomHeaders, instData2)
	}
	cfg2.Impersonation.CustomHeaders = map[string]string{"x-b": "2"}
	delta := cfg2.marshalInstanceDelta()
	imp, _ := delta["impersonation"].(map[string]interface{})
	if imp == nil {
		t.Fatal("same-length header swap produced no impersonation delta (length-only compare)")
	}
	hdrs, _ := imp["custom_headers"].(map[string]string)
	if hdrs == nil || hdrs["x-b"] != "2" {
		t.Errorf("custom_headers not snapshotted in delta; got: %#v", imp["custom_headers"])
	}

	cfg2.Impersonation.CustomHeaders = map[string]string{}
	delta2 := cfg2.marshalInstanceDelta()
	imp2, _ := delta2["impersonation"].(map[string]interface{})
	if imp2 == nil {
		t.Fatal("clearing headers produced no impersonation delta")
	}
	hdrs2, ok := imp2["custom_headers"].(map[string]string)
	if !ok || len(hdrs2) != 0 {
		t.Errorf("cleared custom_headers must be an explicit empty map; got %#v", imp2["custom_headers"])
	}

	if err := cfg2.SaveInstanceScoped(workspace); err != nil {
		t.Fatalf("SaveInstanceScoped (clear): %v", err)
	}
	cfg3, err := LoadWithInstance(globalPath, workspace)
	if err != nil {
		t.Fatalf("reload after clear: %v", err)
	}
	if got := cfg3.Impersonation.CustomHeaders["x-a"]; got != "" {
		t.Errorf("stale header x-a resurrected with value %q after clear", got)
	}
}

// ---- from zz_issue3531_test.go ----

func TestIssue3531_ClearPlusOtherAuthKeepsClear(t *testing.T) {
	global := &A2AConfig{Auth: A2AAuthConfig{APIKey: "old-key"}}
	current := &A2AConfig{Auth: A2AAuthConfig{

		APIKey:  "",
		APIKeys: []string{"peer-a"},
	}}

	delta := map[string]interface{}{}
	(&Config{}).diffA2A(current, global, delta)

	auth, ok := delta["a2a"].(map[string]any)["auth"].(map[string]any)
	if !ok {
		t.Fatalf("auth delta missing: %+v", delta["a2a"])
	}

	if v, ok := auth["api_key"]; !ok || v != "" {
		t.Fatalf("explicit api_key clear lost from delta: %+v", auth)
	}
	if _, ok := auth["api_keys"]; !ok {
		t.Fatalf("api_keys addition lost: %+v", auth)
	}
}

func TestIssue3531_ClearOnlyStillInDelta(t *testing.T) {
	global := &A2AConfig{Auth: A2AAuthConfig{APIKey: "old-key"}}
	current := &A2AConfig{Auth: A2AAuthConfig{APIKey: ""}}

	delta := map[string]interface{}{}
	(&Config{}).diffA2A(current, global, delta)

	auth, ok := delta["a2a"].(map[string]any)["auth"].(map[string]any)
	if !ok {
		t.Fatalf("auth delta missing for a pure clear: %+v", delta)
	}
	if v, ok := auth["api_key"]; !ok || v != "" {
		t.Fatalf("pure clear must stay in delta: %+v", auth)
	}
}

func TestIssue3531_SetAndUnchanged(t *testing.T) {

	global := &A2AConfig{Auth: A2AAuthConfig{APIKey: "a"}}
	current := &A2AConfig{Auth: A2AAuthConfig{APIKey: "b"}}
	delta := map[string]interface{}{}
	(&Config{}).diffA2A(current, global, delta)
	auth := delta["a2a"].(map[string]any)["auth"].(map[string]any)
	if auth["api_key"] != "b" {
		t.Fatalf("plain set lost: %+v", auth)
	}

	delta2 := map[string]interface{}{}
	(&Config{}).diffA2A(current, current, delta2)
	if a2a, ok := delta2["a2a"]; !ok {
		_ = a2a
	} else {
		if _, has := a2a.(map[string]any)["auth"]; has {
			t.Fatalf("unchanged auth must not appear in delta: %+v", a2a)
		}
	}
}

// ---- from zz_issue4386_test.go ----

func TestIssue4386_CommandClearSentinel(t *testing.T) {
	base := MCPServerConfig{Name: "s", Type: "stdio", Command: "npx", URL: "https://old"}

	merged := patchMCPServerConfig(base, MCPServerConfig{CommandClear: true})
	if merged.Command != "" {
		t.Fatalf("CommandClear must clear command, got %q (#4386)", merged.Command)
	}
	if merged.URL != "https://old" {
		t.Fatalf("CommandClear must not touch the other side, url = %q", merged.URL)
	}
}

func TestIssue4386_URLClearSentinel(t *testing.T) {
	base := MCPServerConfig{Name: "s", Type: "http", Command: "npx", URL: "https://old"}

	merged := patchMCPServerConfig(base, MCPServerConfig{URLClear: true})
	if merged.URL != "" {
		t.Fatalf("URLClear must clear url, got %q (#4386)", merged.URL)
	}
	if merged.Command != "npx" {
		t.Fatalf("URLClear must not touch command, got %q", merged.Command)
	}
}

func TestIssue4386_PlainPatchUnchanged(t *testing.T) {
	base := MCPServerConfig{Name: "s", Type: "http", URL: "https://old"}

	merged := patchMCPServerConfig(base, MCPServerConfig{URL: "https://new"})
	if merged.URL != "https://new" {
		t.Fatalf("plain url patch must still override, got %q", merged.URL)
	}

	kept := patchMCPServerConfig(base, MCPServerConfig{Name: "s"})
	if kept.URL != "https://old" {
		t.Fatalf("empty patch must still keep the old value, got %q", kept.URL)
	}
}

func TestIssue4386_UpsertMCPServerClearRoundTrip(t *testing.T) {
	c := &Config{MCPServers: []MCPServerConfig{{Name: "s", Type: "http", URL: "https://old"}}}
	c.UpsertMCPServer(MCPServerConfig{Name: "s", Type: "http", URLClear: true})

	for _, s := range c.MCPServers {
		if s.Name != "s" {
			continue
		}
		if s.URL != "" {
			t.Fatalf("upsert with URLClear must persist an empty url, got %q (#4386)", s.URL)
		}
		return
	}
	t.Fatalf("server s vanished from the list")
}

// ---- from zz_issue606_test.go ----

func TestIssue606PatchExplicitClearVsAbsent(t *testing.T) {
	base := MCPServerConfig{
		Name:    "s",
		Type:    "stdio",
		Command: "npx",
		Args:    []string{"-y", "some-mcp"},
		Env:     map[string]string{"API_KEY": "x"},
		Headers: map[string]string{"Authorization": "Bearer t"},
	}

	keep := &Config{MCPServers: []MCPServerConfig{base}}
	keep.UpsertMCPServer(MCPServerConfig{Name: "s", Type: "stdio", Command: "node"})
	got := keep.MCPServers[0]
	if len(got.Args) != 2 {
		t.Fatalf("absent Args must be preserved, got %v", got.Args)
	}
	if got.Env["API_KEY"] != "x" || len(got.Env) != 1 {
		t.Fatalf("absent Env must be preserved, got %v", got.Env)
	}
	if got.Headers["Authorization"] != "Bearer t" || len(got.Headers) != 1 {
		t.Fatalf("absent Headers must be preserved, got %v", got.Headers)
	}

	clear := &Config{MCPServers: []MCPServerConfig{base}}
	clear.UpsertMCPServer(MCPServerConfig{
		Name:    "s",
		Type:    "stdio",
		Command: "node",
		Args:    []string{},
		Env:     map[string]string{},
		Headers: map[string]string{},
	})
	got = clear.MCPServers[0]
	if len(got.Args) != 0 {
		t.Fatalf("explicit clear of Args not applied, got %v", got.Args)
	}
	if len(got.Env) != 0 {
		t.Fatalf("explicit clear of Env not applied, got %v", got.Env)
	}
	if len(got.Headers) != 0 {
		t.Fatalf("explicit clear of Headers not applied, got %v", got.Headers)
	}

	if got.Command != "node" {
		t.Fatalf("Command patch lost, got %q", got.Command)
	}
}

func TestIssue606PatchPreservesStringFields(t *testing.T) {
	base := MCPServerConfig{
		Name:    "s",
		Type:    "http",
		Command: "old",
		URL:     "https://example.test/mcp",
	}
	cfg := &Config{MCPServers: []MCPServerConfig{base}}
	cfg.UpsertMCPServer(MCPServerConfig{
		Name: "s",
		Type: "http",
		URL:  "https://new.example.test/mcp",
	})
	got := cfg.MCPServers[0]
	if got.Command != "old" {
		t.Fatalf("empty Command in patch must keep existing value, got %q", got.Command)
	}
	if got.URL != "https://new.example.test/mcp" {
		t.Fatalf("URL patch not applied, got %q", got.URL)
	}
}
