package main

import (
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Host wiring for the tui2 command-pool surfaces (tui2-retirement audit P2):
// /mcp answers|answer|discard, /memory clear|forget|restore|forgotten,
// /skills enable|disable and /hooks enable|disable|edit|delete. Each adapter
// is nil-safe so a runtime without the subsystem keeps the command's
// "unavailable" reply instead of a nil-pointer panic; the Options literal in
// tui2_open.go stays a one-liner per surface.

// openTUI2MCPAnswers exposes the plugin MCP manager's Esc-deferred question
// queue (#5699) to /mcp answers|answer|discard.
func openTUI2MCPAnswers(mgr *plugin.MCPManager) tui2.MCPAnswerQueue {
	if mgr == nil {
		return nil
	}
	return mgr
}

// openTUI2MemoryAdmin exposes the runtime's auto-memory store to the /memory
// correction subcommands (the legacy TUI's m.autoMem).
func openTUI2MemoryAdmin(core *agentruntime.InteractiveRuntimeCore) tui2.MemoryAdmin {
	if core == nil || core.AutoMemory == nil {
		return nil
	}
	return core.AutoMemory
}
