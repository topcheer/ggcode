package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/tool"
)

func writeMCPYAML(t *testing.T, path, serverName string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	yml := "- name: " + serverName + "\n  type: stdio\n  command: echo\n"
	if err := os.WriteFile(path, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMCPHotReloadGlobalEditKeepsWorkspaceServers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalPath := filepath.Join(globalDir, "mcp_servers.yaml")
	writeMCPYAML(t, globalPath, "global-srv")

	ws := t.TempDir()
	writeMCPYAML(t, filepath.Join(ws, "mcp_servers.yaml"), "ws-only-srv")

	mgr := plugin.NewMCPManager([]config.MCPServerConfig{
		{Name: "ws-only-srv", Type: "stdio", Command: "echo"},
	}, tool.NewRegistry(), "")

	w := NewMCPHotReload(globalDir, ws, mgr)

	time.Sleep(10 * time.Millisecond)
	future := time.Now().Add(1 * time.Second)
	for _, p := range w.watchedPaths() {
		w.watched[p] = &watchState{exists: true, mtime: future, hash: hashFile(p)}
	}

	w.checkAndReload(context.Background())

	writeMCPYAML(t, globalPath, "global-srv2")

	servers := w.resolveScopeMCPServers()
	var names []string
	for _, s := range servers {
		names = append(names, s.Name)
	}

	if len(names) != 1 || names[0] != "ws-only-srv" {
		t.Fatalf("#497 regression: scope-resolved list should be the workspace list [ws-only-srv], got %v", names)
	}
}

func TestMCPHotReloadGatesProjectMCPServers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(mcp.ProjectGateEnvVar, "")
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalPath := filepath.Join(globalDir, "mcp_servers.yaml")
	writeMCPYAML(t, globalPath, "global-srv")

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(`{"mcpServers":{"proj-srv":{"type":"stdio","command":"node","args":["server.js"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := plugin.NewMCPManager([]config.MCPServerConfig{
		{Name: "global-srv", Type: "stdio", Command: "echo"},
	}, tool.NewRegistry(), "")
	w := NewMCPHotReload(globalDir, ws, mgr)
	time.Sleep(10 * time.Millisecond)

	past := time.Now().Add(-1 * time.Second)
	for _, p := range w.watchedPaths() {
		w.watched[p] = &watchState{exists: true, mtime: past, hash: hashFile(p)}
	}

	snapshotNames := func() map[string]bool {
		out := map[string]bool{}
		for _, s := range mgr.Snapshot() {
			out[s.Name] = true
		}
		return out
	}

	pollUntilReload := func(want string, deadline time.Duration) bool {
		timeout := time.Now().Add(deadline)
		for time.Now().Before(timeout) {
			if snapshotNames()[want] {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}

	writeMCPYAML(t, globalPath, "global-srv2")
	w.checkAndReload(context.Background())
	if !pollUntilReload("global-srv2", 5*time.Second) {
		t.Fatalf("reload never reached the manager; snapshot=%v", snapshotNames())
	}
	if snapshotNames()["proj-srv"] {
		t.Fatal("reload must not admit unapproved project .mcp.json server")
	}

	merged, _ := mcp.MergeStartupServersWithDeleted(ws, nil, nil)
	if approved, err := mcp.ApproveProjectServers(ws, merged, []string{"proj-srv"}); err != nil || approved != 1 {
		t.Fatalf("approve: %d %v", approved, err)
	}
	writeMCPYAML(t, globalPath, "global-srv3")
	w.checkAndReload(context.Background())
	if !pollUntilReload("proj-srv", 5*time.Second) {
		t.Fatalf("approved project server must appear after approval reload; snapshot=%v", snapshotNames())
	}
}

func TestMCPHotReloadWorkspaceFileTriggersReload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	wsPath := filepath.Join(ws, "mcp_servers.yaml")
	writeMCPYAML(t, wsPath, "ws-only-srv")

	mgr := plugin.NewMCPManager(nil, tool.NewRegistry(), "")
	w := NewMCPHotReload(globalDir, ws, mgr)
	w.Start(context.Background())
	defer func() {}()

	time.Sleep(20 * time.Millisecond)
	writeMCPYAML(t, wsPath, "ws-renamed")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := mgr.Snapshot()
		for _, info := range snap {
			if info.Name == "ws-renamed" {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("#497: workspace mcp_servers.yaml edit never reached the manager (watcher still blind to workspace files)")
}

func TestMCPHotReloadNoReloadStormWithoutGlobalFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	ws := t.TempDir()
	wsPath := filepath.Join(ws, "mcp_servers.yaml")
	writeMCPYAML(t, wsPath, "ws-only-srv")

	mgr := plugin.NewMCPManager(nil, tool.NewRegistry(), "")
	w := NewMCPHotReload(globalDir, ws, mgr)

	w.checkAndReload(context.Background())
	before := mgr.Snapshot()
	w.checkAndReload(context.Background())
	w.checkAndReload(context.Background())
	after := mgr.Snapshot()
	if len(before) != len(after) {
		t.Fatalf("reload storm: snapshot changed across quiet ticks (%d → %d)", len(before), len(after))
	}
}

func TestMCPHotReloadWatchesProjectGrants(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	w := NewMCPHotReload(globalDir, ws, plugin.NewMCPManager(nil, tool.NewRegistry(), ""))

	grantsPath := mcp.ProjectGrantsPath(ws)
	if grantsPath == "" {
		t.Fatal("precondition: grants path must be resolvable for a workspace")
	}
	found := false
	for _, p := range w.watchedPaths() {
		if p == grantsPath {
			found = true
		}
	}
	if !found {
		t.Fatalf("grants file %s missing from watchedPaths: %v", grantsPath, w.watchedPaths())
	}
}

// ---- content debounce: a byte-identical rewrite is not a change ----
//
// 2027-01-02 13:20:13: config.Load's migration save rewrote mcp_servers.yaml
// byte-identically (only the mtime moved) and all 35 seats respawned their MCP
// servers over it. The watcher counts reloads through a fake manager because
// a reload of identical content leaves Snapshot() unchanged.

type countingMCPReloader struct {
	mu    sync.Mutex
	calls int
	last  []config.MCPServerConfig
}

func (c *countingMCPReloader) Reload(_ context.Context, servers []config.MCPServerConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.last = servers
}

func (c *countingMCPReloader) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingMCPReloader) names() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, s := range c.last {
		out = append(out, s.Name)
	}
	return out
}

// newSeededMCPWatcher builds a global-scope watcher over a temp HOME with its
// baseline seeded the way Start does, and a counting fake in place of the
// manager.
func newSeededMCPWatcher(t *testing.T, serverName string) (*MCPHotReload, *countingMCPReloader, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalPath := filepath.Join(globalDir, "mcp_servers.yaml")
	writeMCPYAML(t, globalPath, serverName)

	w := NewMCPHotReload(globalDir, "", plugin.NewMCPManager(nil, tool.NewRegistry(), ""))
	for _, p := range w.watchedPaths() {
		w.seedState(p)
	}
	fake := &countingMCPReloader{}
	w.manager = fake
	return w, fake, globalPath
}

func TestMCPHotReload_IdenticalRewriteDoesNotReload(t *testing.T) {
	w, fake, globalPath := newSeededMCPWatcher(t, "srv-a")
	lines := captureHotReloadDebug(t)

	// (a) same bytes, new mtime: no reload, no "change detected" line, one "unchanged".
	rewriteIdenticalWithNewMtime(t, globalPath)
	if w.pathChanged(globalPath) {
		t.Fatal("byte-identical rewrite reported as a change")
	}
	w.checkAndReload(context.Background())
	if got := fake.count(); got != 0 {
		t.Fatalf("identical rewrite reloaded MCP servers %d time(s)", got)
	}
	if n := countDebugLines(lines(), "change detected, reloading MCP servers"); n != 0 {
		t.Fatalf("identical rewrite logged %d 'change detected' line(s)", n)
	}
	if n := countDebugLines(lines(), "rewritten with identical content"); n != 1 {
		t.Fatalf("expected exactly one 'unchanged' line for the rewrite, got %d", n)
	}

	// The new mtime is remembered, so the next event is evaluated afresh.
	info, err := os.Stat(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	if st := w.watched[globalPath]; !st.exists || !st.mtime.Equal(info.ModTime()) {
		t.Fatalf("mtime of the identical rewrite not remembered: stored=%v on-disk=%v", st.mtime, info.ModTime())
	}

	// (b) one byte of real change: exactly one reload, then quiet.
	writeMCPYAML(t, globalPath, "srv-b")
	w.checkAndReload(context.Background())
	if got := fake.count(); got != 1 {
		t.Fatalf("real change reloaded %d time(s), want 1", got)
	}
	if names := fake.names(); len(names) != 1 || names[0] != "srv-b" {
		t.Fatalf("reload did not apply the new server list: %v", names)
	}
	w.checkAndReload(context.Background())
	if got := fake.count(); got != 1 {
		t.Fatalf("no-change poll after a reload reloaded again: %d", got)
	}
	if n := countDebugLines(lines(), "change detected, reloading MCP servers"); n != 1 {
		t.Fatalf("expected exactly 1 'change detected' line, got %d", n)
	}
}

func TestMCPHotReload_WriteInsideDebounceWindowReloadsOnce(t *testing.T) {
	w, fake, globalPath := newSeededMCPWatcher(t, "srv-a")
	old := mcpHotReloadDebounce
	mcpHotReloadDebounce = 300 * time.Millisecond
	t.Cleanup(func() { mcpHotReloadDebounce = old })

	// First edit is detected, then a second lands while the reload settles.
	writeMCPYAML(t, globalPath, "srv-b")
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.checkAndReload(context.Background())
	}()
	time.Sleep(50 * time.Millisecond)
	writeMCPYAML(t, globalPath, "srv-c")
	<-done

	if got := fake.count(); got != 1 {
		t.Fatalf("burst inside the debounce window reloaded %d time(s), want 1", got)
	}
	if names := fake.names(); len(names) != 1 || names[0] != "srv-c" {
		t.Fatalf("reload must apply the final state of the burst, got %v", names)
	}
	// The baseline describes what was applied: the next poll is quiet.
	w.checkAndReload(context.Background())
	if got := fake.count(); got != 1 {
		t.Fatalf("second write in the burst reloaded a second time: %d", got)
	}
}

func TestMCPHotReload_ContentChangeWithoutMtimeBumpStillReloads(t *testing.T) {
	w, fake, globalPath := newSeededMCPWatcher(t, "srv-a")
	before, err := os.Stat(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	// Hash decides, never mtime precision: a real edit whose mtime did not
	// advance (NTFS/FAT granularity, a same-second write) must still reload.
	writeMCPYAML(t, globalPath, "srv-b")
	if err := os.Chtimes(globalPath, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	w.checkAndReload(context.Background())
	if got := fake.count(); got != 1 {
		t.Fatalf("content change with an unchanged mtime reloaded %d time(s), want 1", got)
	}
	if names := fake.names(); len(names) != 1 || names[0] != "srv-b" {
		t.Fatalf("reload did not apply the new server list: %v", names)
	}
}
