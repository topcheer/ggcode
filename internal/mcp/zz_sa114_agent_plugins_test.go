package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func writePluginPackage(t *testing.T, dir, slug, name, schema string, withMCP bool, mcpBody string) {
	t.Helper()
	pluginDir := filepath.Join(dir, ".agent-plugins", slug)
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name": "` + name + `"`
	if schema != "" {
		manifest += `, "$schema": "` + schema + `"`
	}
	manifest += `}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if withMCP {
		if err := os.WriteFile(filepath.Join(pluginDir, "mcp.json"), []byte(mcpBody), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiscoverAgentPluginsValidation(t *testing.T) {
	dir := t.TempDir()
	writePluginPackage(t, dir, "good", "db-tools", "https://agent-plugins.org/schema/v1.json", false, "")
	writePluginPackage(t, dir, "no-name", "", "", false, "")
	writePluginPackage(t, dir, "foreign", "x", "https://example.com/other.json", false, "")

	if err := os.MkdirAll(filepath.Join(dir, ".agent-plugins", "bare"), 0755); err != nil {
		t.Fatal(err)
	}

	plugins := DiscoverAgentPlugins(dir)
	if len(plugins) != 1 {
		t.Fatalf("expected exactly the valid plugin, got %d: %+v", len(plugins), plugins)
	}
	if plugins[0].Name != "db-tools" {
		t.Fatalf("plugin name = %q, want db-tools", plugins[0].Name)
	}
}

func TestExpandPluginVarsScope(t *testing.T) {
	got := expandPluginVars("${PLUGIN_ROOT}/bin ${PLUGIN_DATA}/x ${OTHER}", "/r", "/d")
	if got != "/r/bin /d/x ${OTHER}" {
		t.Fatalf("expandPluginVars = %q", got)
	}
	_ = config.HomeDir
}
