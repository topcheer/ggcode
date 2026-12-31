// hot regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from mcp_hotreload_issue521_test.go ----

func TestMCPHotReload_WorkspaceEditNotMaskedByNewerGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalPath := filepath.Join(globalDir, "mcp_servers.yaml")
	ws := t.TempDir()
	wsPath := filepath.Join(ws, "mcp_servers.yaml")

	writeMCPYAML(t, wsPath, "ws-only-srv")
	now := time.Now()
	if err := os.Chtimes(wsPath, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	writeMCPYAML(t, globalPath, "global-srv")
	if err := os.Chtimes(globalPath, now, now); err != nil {
		t.Fatal(err)
	}

	w := NewMCPHotReload(globalDir, ws, nil)

	for _, p := range w.watchedPaths() {
		w.seedState(p)
	}

	writeMCPYAML(t, wsPath, "ws-renamed")
	editTime := now.Add(-30 * time.Minute)
	if err := os.Chtimes(wsPath, editTime, editTime); err != nil {
		t.Fatal(err)
	}

	if !w.pathChanged(wsPath) {
		t.Fatal("#521 Bug B: workspace edit masked by newer global file timestamp (single-watermark regression)")
	}

	if w.pathChanged(globalPath) {
		t.Fatal("#521: untouched global file reported as changed")
	}
}

func TestMCPHotReload_TouchWithoutContentChangeNoReload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	ws := t.TempDir()
	wsPath := filepath.Join(ws, "mcp_servers.yaml")
	writeMCPYAML(t, wsPath, "ws-only-srv")

	w := NewMCPHotReload(globalDir, ws, nil)
	for _, p := range w.watchedPaths() {
		w.seedState(p)
	}

	future := time.Now().Add(1 * time.Hour)
	if err := os.Chtimes(wsPath, future, future); err != nil {
		t.Fatal(err)
	}
	if w.pathChanged(wsPath) {
		t.Fatal("#521 Bug A: mtime-only bump with identical content must not fire a reload")
	}

	writeMCPYAML(t, wsPath, "ws-renamed")
	if err := os.Chtimes(wsPath, future.Add(time.Minute), future.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !w.pathChanged(wsPath) {
		t.Fatal("#521: real content change on watched path not detected")
	}
}

func TestMCPHotReload_LateAppearingScopeFileDetected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	ws := t.TempDir()
	wsPath := filepath.Join(ws, "mcp_servers.yaml")

	w := NewMCPHotReload(globalDir, ws, nil)
	for _, p := range w.watchedPaths() {
		w.seedState(p)
	}

	writeMCPYAML(t, wsPath, "ws-only-srv")
	if !w.pathChanged(wsPath) {
		t.Fatal("#521: late-appearing workspace mcp_servers.yaml not detected as change")
	}
}

// ---- from mcp_hotreload_issue980_test.go ----

func writeMCPDeleted(t *testing.T, configDir string, names []string) {
	t.Helper()
	if err := config.SaveMCPDeleted(configDir, names); err != nil {
		t.Fatal(err)
	}
}

func TestMCPHotReloadWatcherKeepsMigratedServersOnYAMLEdit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()

	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"),
		[]byte(`{"mcpServers":{"migrated-srv":{"command":"echo","args":["hi"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	wsPath := filepath.Join(ws, "mcp_servers.yaml")
	writeMCPYAML(t, wsPath, "yaml-srv")

	startup := []config.MCPServerConfig{
		{Name: "yaml-srv", Command: "echo"},
		{Name: "migrated-srv", Command: "echo"},
	}
	mgr := plugin.NewMCPManager(startup, tool.NewRegistry(), "")
	w := NewMCPHotReload(globalDir, ws, mgr)

	ctx := context.Background()
	w.Start(ctx)
	defer func() {}()

	time.Sleep(20 * time.Millisecond)

	writeMCPYAML(t, wsPath, "another-yaml-srv")

	deadline := time.Now().Add(6 * time.Second)
	var gotYAML, gotAnother, gotMigrated bool
	for time.Now().Before(deadline) {
		for _, info := range mgr.Snapshot() {
			switch info.Name {
			case "yaml-srv":
				gotYAML = true
			case "another-yaml-srv":
				gotAnother = true
			case "migrated-srv":
				gotMigrated = true
			}
		}
		if gotYAML && gotAnother && gotMigrated {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("watcher reload lost migrated servers after yaml edit: yaml=%v another=%v migrated=%v", gotYAML, gotAnother, gotMigrated)
}

func TestMCPHotReloadWatcherTombstoneBlocksResurrectOnReload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()

	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"),
		[]byte(`{"mcpServers":{"shared-srv":{"command":"echo","args":["hi"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	wsPath := filepath.Join(ws, "mcp_servers.yaml")
	writeMCPYAML(t, wsPath, "shared-srv")

	startup := []config.MCPServerConfig{{Name: "shared-srv", Command: "echo"}}
	mgr := plugin.NewMCPManager(startup, tool.NewRegistry(), "")
	w := NewMCPHotReload(globalDir, ws, mgr)

	for _, p := range w.watchedPaths() {
		w.seedState(p)
	}

	if err := os.WriteFile(wsPath, []byte("servers: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMCPDeleted(t, globalDir, []string{"shared-srv"})

	w.checkAndReload(context.Background())

	for _, info := range mgr.Snapshot() {
		if info.Name == "shared-srv" {
			t.Fatal("tombstoned server resurrected by watcher reload merge")
		}
	}
}

// ---- from zz_issue3917_test.go ----

func TestIssue3917_NoDoubleWrapOnHotSwitch(t *testing.T) {
	t.Setenv("GGCODE_LLM_TAPE", "")
	raw, err := os.ReadFile("model_switch.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	anchor := "WrapLLMTapeFromEnv(prov)"
	idx := indexOf3917(src, anchor)
	if idx < 0 {
		t.Fatal("wrap call not found")
	}
	window := src[max3917(0, idx-500) : idx+40]
	if !contains3917(window, "alreadyWrapped := prov.(*provider.TapeProvider)") {
		t.Fatal("ApplyProviderToAgent must gate the wrap on *TapeProvider identity (#3917)")
	}
}

func indexOf3917(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
func contains3917(s, sub string) bool { return indexOf3917(s, sub) >= 0 }
func max3917(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var _ = provider.WrapLLMTapeFromEnv
