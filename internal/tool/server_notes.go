package tool

import (
	"strings"

	"github.com/topcheer/ggcode/internal/provider"
)

// ServerNotesMarker separates an MCP server's usage notes from a tool's own
// description. The MCP adapter appends "<marker><notes>" (capped at 1200
// runes) to the description of EVERY tool a server contributes, so each
// registered definition stays self-contained (search index, trust baselines
// and UI all read it). Request assembly collapses the duplicates, because a
// server with N tools would otherwise repeat the same notes N times in every
// request: see DedupeServerNotes.
const ServerNotesMarker = "\n\nServer usage notes: "

// DedupeServerNotes returns the definitions to send with a request: a copy of
// defs in which each MCP server's usage notes are carried by exactly one tool
// - the first of that server in defs - and stripped from the others. The
// carrier is chosen from the given slice, so it works for both the full list
// and any activated subset (a lone activated tool keeps its notes). Tools
// without notes and non-MCP tools are returned unchanged, and defs is never
// mutated. When nothing needs stripping, defs is returned as is.
func DedupeServerNotes(defs []provider.ToolDefinition) []provider.ToolDefinition {
	needs := false
	for i := range defs {
		if strings.HasPrefix(defs[i].Name, mcpToolNamePrefix) && strings.Contains(defs[i].Description, ServerNotesMarker) {
			needs = true
			break
		}
	}
	if !needs {
		return defs
	}
	out := make([]provider.ToolDefinition, len(defs))
	copy(out, defs)
	seen := make(map[string]struct{})
	for i := range out {
		d := &out[i]
		if !strings.HasPrefix(d.Name, mcpToolNamePrefix) {
			continue
		}
		// LastIndex: the notes are appended last, after the read-only suffix.
		idx := strings.LastIndex(d.Description, ServerNotesMarker)
		if idx < 0 {
			continue
		}
		// Key on server AND notes text: the same server always shares one notes
		// block, but a mismatch must degrade to two carriers, never to none.
		key := mcpServerOf(d.Name) + "\x00" + d.Description[idx:]
		if _, dup := seen[key]; dup {
			d.Description = d.Description[:idx]
			continue
		}
		seen[key] = struct{}{}
	}
	return out
}

// mcpServerOf returns the server segment of an MCP tool name, i.e. "github"
// for "mcp__github__create_issue".
func mcpServerOf(toolName string) string {
	rest := toolName[len(mcpToolNamePrefix):]
	if i := strings.Index(rest, "__"); i >= 0 {
		return rest[:i]
	}
	return rest
}
