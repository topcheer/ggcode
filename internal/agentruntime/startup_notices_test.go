package agentruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestStartupNoticesCollectedFromMCPGate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "ggcode.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(`{"mcpServers":{"unapproved-srv":{"type":"stdio","command":"echo"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	core, err := BuildInteractiveRuntimeCore(
		config.DefaultConfig(),
		ws,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range core.StartupNotices {
		if len(n) > 0 && n != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("gate blocked an unapproved server but StartupNotices is empty: %v", core.StartupNotices)
	}
}

// TestStartupNoticesSilentForMigrationDiagnostics pins the split between the
// two diagnostics channels: MCP migration warnings (duplicate names against
// servers ggcode already knows) are debug-log only, while project MCP gate
// warnings stay user-visible at startup.
func TestStartupNoticesSilentForMigrationDiagnostics(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()

	// The migration source provides a server whose name ggcode already has.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"already-have":{"type":"stdio","command":"node","args":["migrated.js"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// The workspace project file provides an unapproved server (gate warning).
	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(`{"mcpServers":{"unapproved-srv":{"type":"stdio","command":"echo"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.MCPServers = []config.MCPServerConfig{{Name: "already-have", Command: "node", Args: []string{"own.js"}}}

	core, err := BuildInteractiveRuntimeCore(cfg, ws, nil)
	if err != nil {
		t.Fatal(err)
	}

	joined := strings.Join(core.StartupNotices, "\n")
	if strings.Contains(joined, "skipped migrated MCP server") {
		t.Fatalf("migration diagnostics must not become startup notices: %v", core.StartupNotices)
	}
	if strings.Contains(joined, "duplicate of") {
		t.Fatalf("migration dedup diagnostics must not become startup notices: %v", core.StartupNotices)
	}
	if !strings.Contains(joined, "blocked project MCP server") {
		t.Fatalf("project MCP gate warning must stay visible, got %v", core.StartupNotices)
	}
}
