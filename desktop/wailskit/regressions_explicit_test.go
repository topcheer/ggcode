// explicit regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/mcp"
)

// ---- from zz_issue5468_test.go ----

func newBridgeForNickTest(dir, workspace string) *ChatBridge {
	store := lanchat.NewStore(dir)
	hub := lanchat.NewHub("node-a", "desktop", "http://localhost:1234", "", store,
		lanchat.WorkspaceMeta{Workspace: workspace})
	return &ChatBridge{lanchatHub: hub}
}

// TestLanChatSetNickWorkspaceTeamFallback pins #5468: a bare nick (no team
// segment) must keep the workspace-derived default team instead of silently
// pinning the fixed "dev-team"; an explicit team segment still wins.
func TestLanChatSetNickWorkspaceTeamFallback(t *testing.T) {
	b := newBridgeForNickTest(t.TempDir(), "/tmp/ws-myproject")

	// Bare nick: team must be the workspace-derived "myproject", not
	// lanchat.DefaultTeam ("dev-team").
	if err := b.LanChatSetNick("alice"); err != nil {
		t.Fatalf("LanChatSetNick: %v", err)
	}
	if got := b.lanchatHub.Team(); got != "ws-myproject" {
		t.Errorf("bare nick: team = %q, want workspace-derived %q (filepath.Base of workspace)", got, "ws-myproject")
	}
}

// TestLanChatSetNickExplicitSegmentWins pins the counterpart: an explicit
// team segment is honored AND its explicit marker is persisted (set_identity
// semantics) - the fix must not regress intentional team choices.
func TestLanChatSetNickExplicitSegmentWins(t *testing.T) {
	dir := t.TempDir()
	b := newBridgeForNickTest(dir, "/tmp/ws-myproject")

	if err := b.LanChatSetNick("bob@dev@customteam"); err != nil {
		t.Fatalf("LanChatSetNick explicit: %v", err)
	}
	if got := b.lanchatHub.Team(); got != "customteam" {
		t.Errorf("explicit segment: team = %q, want %q", got, "customteam")
	}
	if !lanchat.LoadTeamExplicit(dir) {
		t.Errorf("explicit-team marker not persisted after intentional team choice")
	}
}

// ---- from zz_issue631_test.go ----

func TestIssue631_MaximizedExitKeepsNormalBounds(t *testing.T) {
	withTestHome(t)
	dc := &DesktopConfig{}

	dc.SetWindowState(1440, 900, 120, 80, false)
	if dc.WindowW != 1440 || dc.WindowH != 900 || dc.WindowX != 120 || dc.WindowY != 80 {
		t.Fatalf("normal bounds not captured: %+v", dc)
	}

	dc.SetWindowState(3008, 1692, 0, 0, true)
	if !dc.WindowMax {
		t.Fatal("expected maximized flag")
	}
	if dc.WindowW != 1440 || dc.WindowH != 900 {
		t.Fatalf("maximized save clobbered normal size: %dx%d", dc.WindowW, dc.WindowH)
	}
	if dc.WindowX != 120 || dc.WindowY != 80 {
		t.Fatalf("maximized save clobbered normal position: %d,%d", dc.WindowX, dc.WindowY)
	}
}

func TestIssue631_ZeroOriginIsExplicit(t *testing.T) {
	withTestHome(t)
	dc := &DesktopConfig{}
	if dc.WindowPosSet {
		t.Fatal("fresh config must not claim a captured position")
	}
	dc.SetWindowState(1000, 700, 0, 0, false)
	if !dc.WindowPosSet {
		t.Fatal("normal-mode save at (0,0) must set WindowPosSet")
	}
	if dc.WindowX != 0 || dc.WindowY != 0 {
		t.Fatalf("origin mutated: %d,%d", dc.WindowX, dc.WindowY)
	}

	dc2 := &DesktopConfig{}
	dc2.SetWindowState(3008, 1692, 0, 0, true)
	if dc2.WindowPosSet {
		t.Fatal("maximized save must not set WindowPosSet")
	}
}

func TestIssue631_PosSetRoundTrip(t *testing.T) {
	withTestHome(t)
	dc := &DesktopConfig{}
	dc.SetWindowState(1000, 700, 0, 0, false)
	if err := dc.Save(); err != nil {
		t.Fatal(err)
	}
	loaded := LoadDesktopConfig()
	if !loaded.WindowPosSet {
		t.Fatal("WindowPosSet lost in round-trip — (0,0) origin treated as unset on restore")
	}
	if loaded.WindowX != 0 || loaded.WindowY != 0 {
		t.Fatalf("origin changed in round-trip: %d,%d", loaded.WindowX, loaded.WindowY)
	}
}

// ---- from zz_issue979_test.go ----

func setup979Workspace(t *testing.T) (home, ws string, bridge *ChatBridge) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ggcode", "ggcode.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws = t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "ggcode.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge = newTestBridgeWithMCP(t, ws)
	SetChatBridge(bridge)
	t.Cleanup(func() { SetChatBridge(nil) })
	return home, ws, bridge
}

func writeProjectMCPJSON(t *testing.T, ws string) {
	t.Helper()
	mcpJSON := `{
  "mcpServers": {
    "migrated-srv": {
      "type": "stdio",
      "command": "echo",
      "args": ["migrated"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(mcpJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	merged, _ := mcp.MergeStartupServersWithDeleted(ws, nil, nil)
	if _, err := mcp.ApproveProjectServers(ws, merged, []string{"migrated-srv"}); err != nil {
		t.Fatalf("pre-approving project server: %v", err)
	}
}

func snapshotHas(bridge *ChatBridge, name string) bool {
	for _, info := range bridge.mcpManager.Snapshot() {
		if info.Name == name {
			return true
		}
	}
	return false
}

func TestAddMCPServerReloadKeepsMigratedServers(t *testing.T) {
	_, ws, bridge := setup979Workspace(t)
	writeProjectMCPJSON(t, ws)

	if err := AddMCPServer(map[string]string{
		"name":    "yaml-srv",
		"type":    "stdio",
		"command": "echo",
	}); err != nil {
		t.Fatal(err)
	}

	if !snapshotHas(bridge, "yaml-srv") {
		t.Fatal("added yaml server missing from manager snapshot")
	}
	if !snapshotHas(bridge, "migrated-srv") {
		t.Fatal("#979 regression: reload with yaml-only set kicked .mcp.json server out of the running session")
	}
}

func TestRemoveMCPServerReloadKeepsOtherMigratedServers(t *testing.T) {
	_, ws, bridge := setup979Workspace(t)
	writeProjectMCPJSON(t, ws)

	if err := AddMCPServer(map[string]string{
		"name":    "yaml-srv",
		"type":    "stdio",
		"command": "echo",
	}); err != nil {
		t.Fatal(err)
	}
	if !snapshotHas(bridge, "migrated-srv") {
		t.Fatal("precondition: migrated server should be live before remove")
	}

	if err := RemoveMCPServer("yaml-srv"); err != nil {
		t.Fatal(err)
	}

	if snapshotHas(bridge, "yaml-srv") {
		t.Fatal("removed server still present in manager snapshot")
	}
	if !snapshotHas(bridge, "migrated-srv") {
		t.Fatal("#979 regression: removing an unrelated yaml server disconnected the .mcp.json server")
	}
}

func TestAddMCPServerRemoveMigratedServerFromOriginOnly(t *testing.T) {
	_, ws, bridge := setup979Workspace(t)
	writeProjectMCPJSON(t, ws)

	if err := AddMCPServer(map[string]string{"name": "tmp", "type": "stdio", "command": "echo"}); err != nil {
		t.Fatal(err)
	}
	if !snapshotHas(bridge, "migrated-srv") {
		t.Fatal("precondition: migrated server should be live")
	}

	if err := RemoveMCPServer("migrated-srv"); err != nil {
		t.Fatal(err)
	}
	if snapshotHas(bridge, "migrated-srv") {
		t.Fatal("migrated server still in manager snapshot after origin removal")
	}

	data, err := os.ReadFile(filepath.Join(ws, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 0 && string(data[0]) != "{" {
		t.Fatalf("unexpected .mcp.json content: %q", data)
	}
	if contains := string(data); len(contains) > 0 && !jsonHasNoServer(t, contains, "migrated-srv") {
		t.Fatal("migrated server still present in .mcp.json after removal")
	}
}

func TestAddMCPServerExplicitClearEnvHeaders(t *testing.T) {
	_, ws, _ := setup979Workspace(t)

	if err := AddMCPServer(map[string]string{
		"name":         "srv",
		"type":         "http",
		"url":          "http://example.test",
		"env_TOKEN":    "secret-old",
		"headers_Auth": "Bearer old",
	}); err != nil {
		t.Fatal(err)
	}

	if err := AddMCPServer(map[string]string{
		"name": "srv",
		"type": "http",
		"url":  "http://v2.example.test",
	}); err != nil {
		t.Fatal(err)
	}
	srv := loadServerByName979(t, ws, "srv")
	if srv.Env["TOKEN"] != "secret-old" || srv.Headers["Auth"] != "Bearer old" {
		t.Fatalf("old env/headers not preserved on partial edit: env=%v headers=%v", srv.Env, srv.Headers)
	}

	if err := AddMCPServer(map[string]string{
		"name":          "srv",
		"type":          "http",
		"url":           "http://v2.example.test",
		"env_clear":     "1",
		"headers_clear": "true",
	}); err != nil {
		t.Fatal(err)
	}
	srv = loadServerByName979(t, ws, "srv")
	if len(srv.Env) != 0 {
		t.Fatalf("#979 regression: env not cleared (stale values resurrected): %v", srv.Env)
	}
	if len(srv.Headers) != 0 {
		t.Fatalf("#979 regression: headers not cleared: %v", srv.Headers)
	}
}

func loadServerByName979(t *testing.T, ws, name string) (srv struct {
	Env     map[string]string
	Headers map[string]string
}) {
	t.Helper()
	cfg, err := LoadConfigForWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cfg.MCPServers {
		if s.Name == name {
			return struct {
				Env     map[string]string
				Headers map[string]string
			}{s.Env, s.Headers}
		}
	}
	t.Fatalf("server %q not found in workspace config", name)
	return
}

func jsonHasNoServer(t *testing.T, content, name string) bool {
	t.Helper()

	return !containsSubstring(content, `"`+name+`"`)
}

func containsSubstring(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
