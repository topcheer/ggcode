package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
)

// captureMCPDebug routes debug entries with category "mcp" into the returned
// slice for the duration of the test.
func captureMCPDebug(t *testing.T) *[]string {
	t.Helper()
	logged := &[]string{}
	debug.SetLiveSink(func(category, msg string) {
		if category != "mcp" {
			return
		}
		*logged = append(*logged, msg)
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })
	return logged
}

func TestPersistUserClaudeServers_WritesIntoConfig(t *testing.T) {
	logged := captureMCPDebug(t)

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	globalConfig := `{"mcpServers":{"web-reader":{"type":"http","url":"https://example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(globalConfig), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(tmp, "ggcode.yaml")
	cfg := config.DefaultConfig()
	cfg.FilePath = cfgPath

	warnings, persisted, err := PersistUserClaudeServers(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !persisted {
		t.Fatal("expected Claude MCP servers to be persisted")
	}
	if len(warnings) != 0 {
		t.Fatalf("migration warnings must be silent, got %v", warnings)
	}
	joined := strings.Join(*logged, "\n")
	if !strings.Contains(joined, "info: migrated Claude MCP servers into "+cfgPath) {
		t.Fatalf("expected migration info in debug log, got %v", *logged)
	}
	saved, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.MCPServers) != 1 || saved.MCPServers[0].Name != "web-reader" {
		t.Fatalf("unexpected persisted MCP servers: %+v", saved.MCPServers)
	}
}

func TestPersistUserClaudeServers_SkipsProjectMCPFile(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	project := filepath.Join(tmp, "project")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	projectConfig := `{"mcpServers":{"project-only":{"type":"stdio","command":"node","args":["server.js"]}}}`
	if err := os.WriteFile(filepath.Join(project, ".mcp.json"), []byte(projectConfig), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(tmp, "ggcode.yaml")
	cfg := config.DefaultConfig()
	cfg.FilePath = cfgPath

	persistedWarnings, persisted, err := PersistUserClaudeServers(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if persisted {
		t.Fatalf("did not expect project .mcp.json to be persisted: warnings=%v", persistedWarnings)
	}
	if len(persistedWarnings) != 0 {
		t.Fatalf("migration warnings must be silent, got %v", persistedWarnings)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("expected no config file to be written, stat err=%v", err)
	}
}

func TestMergeStartupServersWithDeleted_SilentDiagnostics(t *testing.T) {
	logged := captureMCPDebug(t)

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	claudeJSON := `{"mcpServers":{"dup-name":{"type":"stdio","command":"node","args":["dup.js"]},"dup-sig":{"type":"http","url":"https://example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	explicit := []config.MCPServerConfig{
		{Name: "dup-name", Command: "own"},
		{Name: "own-http", Type: "http", URL: "https://example.com/mcp"},
	}

	merged, warnings := MergeStartupServersWithDeleted(tmp, explicit, nil)
	if len(warnings) != 0 {
		t.Fatalf("migration warnings must be silent, got %v", warnings)
	}
	if len(merged) != 2 {
		t.Fatalf("skipped migration entries must not be merged, got %+v", merged)
	}
	for _, server := range merged {
		if server.Migrated {
			t.Fatalf("explicit entries must win, got migrated server %+v", server)
		}
	}

	joined := strings.Join(*logged, "\n")
	if !strings.Contains(joined, "warning: skipped migrated MCP server dup-name from claude-user (name already provided by ggcode)") {
		t.Fatalf("expected duplicate-name diagnostic in debug log, got %v", *logged)
	}
	if !strings.Contains(joined, "warning: skipped migrated MCP server dup-sig from claude-user (duplicate of own-http)") {
		t.Fatalf("expected duplicate-signature diagnostic in debug log, got %v", *logged)
	}

	// The internal merge layer keeps producing diagnostics for future
	// diagnostics surfaces; only the public entry points silence them.
	_, internalDiagnostics := mergeServers(explicit, knownUserClaudeSources(), nil)
	if len(internalDiagnostics) == 0 {
		t.Fatal("mergeServers must still generate diagnostics internally")
	}
}

// TestPersistUserClaudeServers_HardErrorOnSaveFailure pins the boundary of the
// silence: migration diagnostics are debug-only, but a real save failure must
// still surface as an error so callers abort startup.
func TestPersistUserClaudeServers_HardErrorOnSaveFailure(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	globalConfig := `{"mcpServers":{"new-srv":{"type":"http","url":"https://example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(globalConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	// A regular file where the config directory should be makes Save fail.
	blocker := filepath.Join(tmp, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.FilePath = filepath.Join(blocker, "ggcode.yaml")

	warnings, persisted, err := PersistUserClaudeServers(cfg)
	if err == nil {
		t.Fatal("expected a config save failure to be returned as an error")
	}
	if persisted {
		t.Fatal("a failed save must not report persisted=true")
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings must stay silent even on save failure, got %v", warnings)
	}
}

// TestMergeStartupServersWithDeleted_MergeSemanticsRegression locks the merge
// decision table: duplicate name, duplicate signature, tombstones and invalid
// transports are skipped exactly as before, only the diagnostics channel is
// silent now.
func TestMergeStartupServersWithDeleted_MergeSemanticsRegression(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	claudeJSON := `{"mcpServers":{
		"dup-name":{"type":"stdio","command":"node","args":["dup.js"]},
		"dup-sig":{"type":"http","url":"https://example.com/mcp"},
		"tombstoned":{"type":"stdio","command":"node","args":["dead.js"]},
		"bad-transport":{"type":"grpc","command":"x"},
		"missing-cmd":{"type":"stdio"},
		"missing-url":{"type":"http"},
		"good":{"type":"stdio","command":"node","args":["good.js"]}
	}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	explicit := []config.MCPServerConfig{
		{Name: "dup-name", Command: "own"},
		{Name: "own-http", Type: "http", URL: "https://example.com/mcp"},
	}
	merged, warnings := MergeStartupServersWithDeleted(tmp, explicit, []string{"tombstoned"})
	if len(warnings) != 0 {
		t.Fatalf("migration warnings must be silent, got %v", warnings)
	}

	byName := map[string]config.MCPServerConfig{}
	for _, server := range merged {
		byName[server.Name] = server
	}
	if len(merged) != 3 {
		t.Fatalf("expected exactly the 2 explicit + 1 migrated server, got %+v", merged)
	}
	if got := byName["dup-name"]; got.Migrated || len(got.Args) != 0 || got.Command != "own" {
		t.Fatalf("duplicate name must keep the explicit entry, got %+v", got)
	}
	if got := byName["own-http"]; got.Migrated {
		t.Fatalf("duplicate signature must keep the explicit entry, got %+v", got)
	}
	if got := byName["good"]; !got.Migrated || got.Source != "claude-user" {
		t.Fatalf("valid migration source server must merge in, got %+v", got)
	}
	for _, skipped := range []string{"dup-sig", "tombstoned", "bad-transport", "missing-cmd", "missing-url"} {
		if _, exists := byName[skipped]; exists {
			t.Fatalf("server %q must be skipped, got %+v", skipped, merged)
		}
	}
}

// TestPersistUserClaudeServers_PersistsOnlyNewServers locks persistence
// semantics: a newly migrated server is written to disk, tombstoned servers
// stay out, and the migration stays silent.
func TestPersistUserClaudeServers_PersistsOnlyNewServers(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	globalConfig := `{"mcpServers":{
		"keep-me":{"type":"http","url":"https://example.com/mcp"},
		"deleted-one":{"type":"stdio","command":"node","args":["dead.js"]}
	}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(globalConfig), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(tmp, "ggcode.yaml")
	cfg := config.DefaultConfig()
	cfg.FilePath = cfgPath
	cfg.DeletedMCPServers = []string{"deleted-one"}

	warnings, persisted, err := PersistUserClaudeServers(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !persisted {
		t.Fatal("expected the newly migrated server to be persisted")
	}
	if len(warnings) != 0 {
		t.Fatalf("migration warnings must be silent, got %v", warnings)
	}

	saved, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.MCPServers) != 1 || saved.MCPServers[0].Name != "keep-me" {
		t.Fatalf("unexpected persisted MCP servers: %+v", saved.MCPServers)
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "keep-me" {
		t.Fatalf("in-memory MCP servers must match the persisted set: %+v", cfg.MCPServers)
	}
}

func TestMergeStartupServersWithDeleted_TombstoneSemantics(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	claudeJSON := `{"mcpServers":{"pen-app":{"type":"stdio","command":"/Pen.app/mcp-server"},"other":{"type":"stdio","command":"node","args":["other.js"]}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	explicit := []config.MCPServerConfig{{Name: "pen-app", Command: "node", Args: []string{"re-added.js"}}}
	merged, _ := MergeStartupServersWithDeleted(tmp, explicit, []string{"pen-app"})

	var penApp, other *config.MCPServerConfig
	for i := range merged {
		if merged[i].Name == "pen-app" {
			penApp = &merged[i]
		}
		if merged[i].Name == "other" {
			other = &merged[i]
		}
	}
	if penApp == nil {
		t.Fatal("explicit re-added pen-app must survive its tombstone")
	}
	if len(penApp.Args) != 1 || penApp.Args[0] != "re-added.js" {
		t.Fatalf("explicit entry must keep its own config, got %+v", penApp)
	}
	if penApp.Migrated {
		t.Fatal("explicit entry must not be replaced by the migrated source entry")
	}
	if other == nil {
		t.Fatal("non-tombstoned migration-source server must still merge in")
	}
}
