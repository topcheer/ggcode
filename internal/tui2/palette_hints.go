package tui2

import "strings"

// paletteShortcutHints exposes the direct keyboard or slash shortcut for
// palette entries. The palette is the discoverability surface for these
// bindings, so showing the shortcut next to the description saves a trip to
// /help.
var paletteShortcutHints = map[string]string{
	"session.new":            "ctrl+n · ctrl+l",
	"help.open":              "/help",
	"info.open":              "/info",
	"toasts.open":            "alt+t",
	"bookmarks.open":         "/bookmarks",
	"bookmark.toggle":        "alt+b",
	"theme.picker":           "/themes",
	"keys.open":              "/keys",
	"workspaces.open":        "/workspaces",
	"sidebar.group":          "/group",
	"profiles.open":          "/profiles",
	"branches.open":          "/branches",
	"inspector.open":         "/inspector",
	"goal.open":              "/goal",
	"usage.open":             "/usage",
	"stats.open":             "/stats",
	"config.open":            "/config",
	"search.sessions":        "/search",
	"sessions.open":          "/sessions",
	"mcp.open":               "/mcp",
	"lsp.open":               "/lsp",
	"im.open":                "/im",
	"pc.open":                "/pc",
	"agents.open":            "/agents",
	"skills.open":            "/skills",
	"tools.open":             "/tools",
	"files.open":             "/files",
	"instructions.open":      "/instructions",
	"diff.open":              "/diff",
	"checkpoints.open":       "/checkpoints",
	"debug.open":             "/debug",
	"tasks.open":             "/tasks",
	"cron.open":              "/cron",
	"plugins.open":           "/plugins",
	"hooks.open":             "/hooks",
	"sidebar.toggle":         "ctrl+b",
	"message.copy_last":      "alt+c",
	"image.preview_latest":   "alt+i",
	"transcript.export":      "/export",
	"prompt.edit_last":       "/edit",
	"prompt.retry_last":      "/retry",
	"find.open":              "ctrl+f",
	"history.open":           "ctrl+r",
	"model.open":             "alt+m",
	"effort.cycle":           "ctrl+g",
	"transcript.toggle_last": "alt+e",
	"transcript.top":         "alt+home",
	"transcript.bottom":      "alt+end",
	"context.compact":        "/compact",
	"session.prev":           "alt+up",
	"session.next":           "alt+down",
	"mode.cycle":             "shift+tab",
	"app.quit":               "ctrl+q",
}

const paletteRecentLimit = 5

// orderedPaletteCommands returns the palette commands in display order. With
// an empty query, recently used commands float to the top in most-recent-first
// order; with a query, the normal relevance order is preserved.
func (s *Shell) orderedPaletteCommands(query string) []paletteCommand {
	cmds := append([]paletteCommand(nil), s.paletteCmds...)
	if strings.TrimSpace(query) != "" || len(s.paletteRecent) == 0 {
		return cmds
	}
	seen := make(map[string]bool, len(cmds))
	front := make([]paletteCommand, 0, len(s.paletteRecent))
	for _, id := range s.paletteRecent {
		for _, c := range cmds {
			if c.id == id && !seen[c.id] {
				front = append(front, c)
				seen[c.id] = true
				break
			}
		}
	}
	if len(front) == 0 {
		return cmds
	}
	rest := make([]paletteCommand, 0, len(cmds)-len(front))
	for _, c := range cmds {
		if !seen[c.id] {
			rest = append(rest, c)
		}
	}
	return append(front, rest...)
}

// recordPaletteRecent moves id to the front of the in-memory recent list,
// keeping at most paletteRecentLimit entries.
func (s *Shell) recordPaletteRecent(id string) {
	if s == nil || id == "" {
		return
	}
	next := make([]string, 0, paletteRecentLimit)
	next = append(next, id)
	for _, existing := range s.paletteRecent {
		if existing == id || len(next) >= paletteRecentLimit {
			continue
		}
		next = append(next, existing)
	}
	s.paletteRecent = next
}

func (s *Shell) isRecentPalette(id string) bool {
	for _, existing := range s.paletteRecent {
		if existing == id {
			return true
		}
	}
	return false
}

// paletteDescription decorates a command description with its direct shortcut
// and, on the unfiltered recent-first view, a "Recent" marker.
func (s *Shell) paletteDescription(c paletteCommand, filtered bool) string {
	desc := c.desc
	if !filtered && s.isRecentPalette(c.id) {
		desc = "Recent \u00b7 " + desc
	}
	if shortcut := s.shortcutHint(c.id); shortcut != "" {
		desc = "[" + shortcut + "] " + desc
	}
	return desc
}
