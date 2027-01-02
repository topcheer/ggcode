package agentruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/safego"
)

type MCPHotReload struct {
	mcpPath    string
	configDir  string
	workingDir string
	manager    mcpServerReloader
	watched    map[string]*watchState
	interval   time.Duration
}

// mcpServerReloader is what the watcher needs from *plugin.MCPManager: the
// one call a detected change turns into. An interface so tests can count
// reloads exactly (a reload of identical content leaves Snapshot() unchanged,
// so the manager's own state cannot tell the two apart).
type mcpServerReloader interface {
	Reload(ctx context.Context, servers []config.MCPServerConfig)
}

// watchState is the last-applied view of one watched file. hash is what
// decides a reload; mtime is remembered only so an identical rewrite can be
// reported once instead of on every poll.
type watchState struct {
	exists bool
	mtime  time.Time
	hash   string
}

func NewMCPHotReload(configDir, workingDir string, mgr *plugin.MCPManager) *MCPHotReload {
	return &MCPHotReload{
		mcpPath:    config.MCPServersPath(configDir),
		configDir:  configDir,
		workingDir: workingDir,
		manager:    mgr,
		watched:    make(map[string]*watchState),
		interval:   2 * time.Second,
	}
}

func (w *MCPHotReload) resolveScopeMCPServers() []config.MCPServerConfig {
	if w.workingDir != "" {
		for _, rel := range []string{"mcp_servers.yaml", filepath.Join(".ggcode", "mcp_servers.yaml")} {
			wsPath := filepath.Join(w.workingDir, rel)
			if _, err := os.Stat(wsPath); err == nil {
				return config.LoadMCPServersPublic(wsPath)
			}
		}
	}
	return config.LoadMCPServersPublic(w.mcpPath)
}

func (w *MCPHotReload) Start(ctx context.Context) {

	for _, p := range w.watchedPaths() {
		if w.seedState(p) {
			debug.Log("mcp-hotreload", "watching %s (baseline seeded)", p)
		}
	}

	safego.Go("mcp.hotreload", func() {
		debug.Log("mcp-hotreload", "watching %s (interval=%v)", w.mcpPath, w.interval)
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				debug.Log("mcp-hotreload", "watcher stopped")
				return
			case <-ticker.C:
				w.checkAndReload(ctx)
			}
		}
	})
}

func (w *MCPHotReload) scopeWatchPaths() []string {
	if w.workingDir == "" {
		return nil
	}
	var paths []string
	for _, rel := range []string{"mcp_servers.yaml", filepath.Join(".ggcode", "mcp_servers.yaml")} {
		p := filepath.Join(w.workingDir, rel)
		if _, err := os.Stat(p); err == nil {
			paths = append(paths, p)
		}
	}
	return paths
}

// mcpHotReloadDebounce is how long a detected change settles before the
// reload reads the files, so a burst of writes (an editor save, config.Load's
// migration save touching several files) becomes one reload. A variable so
// tests can shorten it.
var mcpHotReloadDebounce = 500 * time.Millisecond

func (w *MCPHotReload) checkAndReload(ctx context.Context) {

	changed := false
	for _, p := range w.watchedPaths() {
		if w.pathChanged(p) {
			changed = true
		}
	}
	if !changed {
		return
	}

	time.Sleep(mcpHotReloadDebounce)

	// The baseline must describe what this reload applies. pathChanged saw
	// the content at detection; a write that landed inside the debounce
	// window is part of the same burst and is what the reload below reads,
	// so it must not surface as a second reload on the next poll.
	for _, p := range w.watchedPaths() {
		w.seedState(p)
	}

	debug.Log("mcp-hotreload", "change detected, reloading MCP servers")

	servers := w.resolveScopeMCPServers()
	deleted := config.LoadMCPDeleted(w.configDir)
	merged, _ := mcp.MergeStartupServersWithDeleted(w.workingDir, servers, deleted)

	merged, gateWarnings := applyProjectMCPGate(merged, w.workingDir)
	for _, warning := range gateWarnings {
		debug.Log("mcp", "%s", warning)
	}
	w.manager.Reload(ctx, merged)
}

func (w *MCPHotReload) watchedPaths() []string {
	paths := []string{w.mcpPath}
	for _, p := range w.scopeWatchPaths() {
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}

	if grantsPath := mcp.ProjectGrantsPath(w.workingDir); grantsPath != "" && !slices.Contains(paths, grantsPath) {
		paths = append(paths, grantsPath)
	}
	return paths
}

// pathChanged reports whether path's CONTENT differs from the last reload.
//
// Content is the only trigger (2027-01-02 13:20:13: a config.Load run by a
// newer build saved the config files, every seat's watcher saw the mtime
// bump and all 35 reloaded their MCP servers at once; the previous watcher
// gated on mtime first and kept a baseline that could disagree with what a
// reload applied, so a burst became two reloads and a same-mtime edit was
// missed). mtime precision is never the gate either: a real edit landing
// inside the filesystem's granularity (NTFS 100ns ticks, FAT 2s, a
// same-second write) must still reload, so every poll hashes the small
// file, as ConfigHotReload does - mtime only remembers that an identical
// rewrite was seen, so the next event is evaluated afresh.
func (w *MCPHotReload) pathChanged(path string) bool {
	st, seeded := w.watched[path]
	info, err := os.Stat(path)
	if err != nil {
		if seeded {
			st.exists = false
		}
		return false
	}
	if !seeded {
		return w.seedState(path)
	}
	h := hashFile(path)
	if h == "" {
		// Unreadable this poll: leave the baseline alone and re-evaluate next tick.
		return false
	}
	if !st.exists {
		st.exists = true
		st.mtime = info.ModTime()
		st.hash = h
		return true
	}
	if info.ModTime().After(st.mtime) && h == st.hash {
		debug.Log("mcp-hotreload", "%s rewritten with identical content; unchanged, no reload", path)
	}
	st.mtime = info.ModTime()
	if h == st.hash {
		return false
	}
	st.hash = h
	return true
}

func (w *MCPHotReload) seedState(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		w.watched[path] = &watchState{}
		return false
	}
	w.watched[path] = &watchState{exists: true, mtime: info.ModTime(), hash: hashFile(path)}
	return true
}

func hashFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
