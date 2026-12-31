package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// OpenPlugins opens the loaded plugins panel.
func (s *Shell) OpenPlugins() {
	if s.pluginsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.PluginProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Plugins are unavailable in this session."}, true)
		s.SetStatus("Plugins unavailable")
		return
	}
	s.pluginsPanel = s.openListPanel(listPanelConfig{
		ID:          "plugins.panel",
		Title:       "Plugins",
		Placeholder: "Filter plugins by name or tool\u2026",
		Width:       84,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			plugins := s.opts.PluginProvider()
			items := make([]widgets.SelectItem, 0, len(plugins))
			for _, p := range plugins {
				hay := strings.ToLower(p.Name + " " + strings.Join(p.Tools, " ") + " " + p.Error)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				icon := "\u2713"
				desc := fmt.Sprintf("%d tools", len(p.Tools))
				if !p.Success {
					icon = "\u2717"
					desc = "failed"
				}
				if len(p.Tools) > 0 && p.Success {
					desc += " \u00b7 " + compactOneLine(strings.Join(p.Tools, ", "), 54)
				}
				items = append(items, widgets.SelectItem{ID: p.Name, Label: icon + " " + p.Name, Description: desc})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, p := range s.opts.PluginProvider() {
				if p.Name != item.ID {
					continue
				}
				lines := []string{"plugin: " + p.Name}
				if p.Success {
					lines = append(lines, "status: loaded")
				} else {
					lines = append(lines, "status: failed")
				}
				if len(p.Tools) > 0 {
					lines = append(lines, "tools: "+compactOneLine(strings.Join(p.Tools, ", "), 140))
				}
				if p.Error != "" {
					lines = append(lines, "error: "+compactOneLine(p.Error, 140))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, p := range s.opts.PluginProvider() {
				if p.Name == item.ID {
					return s.pluginDetailMarkdown(p)
				}
			}
			return ""
		},
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("no plugins loaded · esc close")
			}
			return fmt.Sprintf("%d plugins \u00b7 esc close", n)
		},
		OnClose: func() { s.pluginsPanel = nil },
	})
}

// OpenHooks opens the configured hooks panel.
func (s *Shell) OpenHooks() {
	if s.hooksPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	var catalog HookCatalog
	if s.backend != nil {
		catalog, _ = s.backend.(HookCatalog)
	}
	if catalog == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Hooks are unavailable in this session."}, true)
		s.SetStatus("Hooks unavailable")
		return
	}
	s.hooksPanel = s.openListPanel(listPanelConfig{
		ID:          "hooks.panel",
		Title:       "Hooks",
		Placeholder: "Filter hooks by event, match or command\u2026",
		Width:       86,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			hooks := catalog.HookInfos()
			items := make([]widgets.SelectItem, 0, len(hooks))
			for i, h := range hooks {
				action := h.Command
				if h.Type == "http" {
					action = h.Method + " " + h.URL
				}
				hay := strings.ToLower(h.Event + " " + h.Match + " " + h.Type + " " + action)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				desc := h.Match
				if desc == "" {
					desc = "*"
				}
				if action != "" {
					desc += " \u00b7 " + compactOneLine(action, 58)
				}
				label := h.Event + " \u00b7 " + h.Type
				if h.Disabled {
					label += " \u00b7 " + s.trUI("disabled")
				}
				items = append(items, widgets.SelectItem{
					ID: fmt.Sprintf("hook-%d", i), Label: label, Description: desc,
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			var n int
			if _, err := fmt.Sscanf(item.ID, "hook-%d", &n); err != nil {
				return ""
			}
			hooks := catalog.HookInfos()
			if n < 0 || n >= len(hooks) {
				return ""
			}
			h := hooks[n]
			lines := []string{"event: " + h.Event + " \u00b7 type: " + h.Type}
			match := h.Match
			if match == "" {
				match = "*"
			}
			if h.MatchMode != "" {
				match += " (" + h.MatchMode + ")"
			}
			lines = append(lines, "match: "+match)
			if h.Type == "http" {
				lines = append(lines, "request: "+h.Method+" "+h.URL)
			} else if h.Command != "" {
				lines = append(lines, "command: "+compactOneLine(h.Command, 130))
			}
			if h.Timeout != "" {
				lines = append(lines, "timeout: "+h.Timeout)
			}
			if h.InjectOutput {
				lines = append(lines, "inject output: yes")
			}
			if h.Disabled {
				lines = append(lines, s.trUI("disabled"))
			}
			return strings.Join(lines, "\n")
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			var n int
			if _, err := fmt.Sscanf(item.ID, "hook-%d", &n); err != nil {
				return ""
			}
			hooks := catalog.HookInfos()
			if n < 0 || n >= len(hooks) {
				return ""
			}
			return s.hookDetailMarkdown(hooks[n])
		},
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("no hooks configured · esc close")
			}
			return fmt.Sprintf("%d hooks \u00b7 esc close", n)
		},
		Actions: []listPanelAction{
			{
				// The panel is no longer read-only: the action flips the selected
				// hook's enabled state (/hooks toggle <n>) and persists it.
				Label: func(*listPanelState) string { return s.trUI("Enable") + " / " + s.trUI("Disable") },
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok {
						return
					}
					var n int
					if _, err := fmt.Sscanf(item.ID, "hook-%d", &n); err != nil {
						return
					}
					s.toggleHookFromPanel(n)
				},
			},
		},
		OnClose: func() { s.hooksPanel = nil },
	})
}
