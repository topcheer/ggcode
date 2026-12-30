package tui2

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

func (s *Shell) mcpStatusSummary(info MCPInfo) string {
	state := s.trUI("disconnected")
	switch {
	case info.Disabled:
		state = s.trUI("disabled")
	case info.OAuthRequired || info.Pending:
		state = s.trUI("auth required")
	case info.Connected:
		state = s.trUI("connected")
	case strings.TrimSpace(info.Error) != "":
		state = s.trUI("error")
	case strings.TrimSpace(info.Status) != "":
		state = info.Status
	}
	parts := []string{state}
	if info.Transport != "" {
		parts = append(parts, info.Transport)
	}
	if n := len(info.ToolNames); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, s.trUI("tools")))
	}
	if n := len(info.PromptNames); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, s.trUI("prompts")))
	}
	if n := len(info.ResourceNames); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, s.trUI("resources")))
	}
	return strings.Join(parts, " \u00b7 ")
}

func (s *Shell) mcpSelectItem(info MCPInfo) widgets.SelectItem {
	icon := "\u25cb"
	if info.Connected && !info.Disabled {
		icon = "\u25cf"
	} else if info.Error != "" && !info.Disabled {
		icon = "\u2717"
	}
	label := icon + " " + info.Name
	desc := s.mcpStatusSummary(info)
	if info.Error != "" {
		desc += " \u00b7 " + compactOneLine(info.Error, 60)
	}
	return widgets.SelectItem{ID: info.Name, Label: label, Description: desc}
}

func compactOneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max < 2 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "\u2026"
}

// OpenMCP opens the MCP servers panel.
func (s *Shell) OpenMCP() {
	if s.mcpPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.MCPProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("MCP is unavailable in this session.")}, true)
		s.SetStatus("MCP unavailable")
		return
	}
	s.mcpInfos = s.opts.MCPProvider()
	p := s.openListPanel(listPanelConfig{
		ID:          "mcp.panel",
		Title:       "MCP servers",
		Placeholder: "Filter MCP servers\u2026",
		Width:       100,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.mcpInfos))
			for _, info := range s.mcpInfos {
				hay := strings.ToLower(info.Name + " " + info.Transport + " " + info.Status + " " + strings.Join(info.ToolNames, " "))
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				items = append(items, s.mcpSelectItem(info))
			}
			return items
		},
		Detail: func(p *listPanelState, idx int) string {
			item, ok := p.sel.SelectedItem()
			if !ok {
				return ""
			}
			for _, info := range s.mcpInfos {
				if info.Name != item.ID {
					continue
				}
				var parts []string
				if banner := s.mcpOAuthBannerPlain(info); banner != "" {
					parts = append(parts, banner)
				}
				parts = append(parts, s.trUI("server")+": "+info.Name+" \u00b7 "+s.mcpStatusSummary(info))
				if len(info.ToolNames) > 0 {
					parts = append(parts, s.trUI("tools")+": "+compactOneLine(strings.Join(info.ToolNames, ", "), 110))
				}
				if len(info.PromptNames) > 0 {
					parts = append(parts, s.trUI("prompts")+": "+compactOneLine(strings.Join(info.PromptNames, ", "), 110))
				}
				if info.Error != "" {
					parts = append(parts, s.trUI("error")+": "+compactOneLine(info.Error, 140))
				}
				return strings.Join(parts, "\n")
			}
			return ""
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			if info := s.mcpInfoByName(item.ID); info != nil {
				return s.mcpDetailMarkdown(*info)
			}
			return ""
		},
		Hint: func(n int) string {
			if len(s.mcpInfos) == 0 {
				return s.trUI("no MCP servers configured") + " \u00b7 " + s.trUI("add one with `ggcode mcp install`") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s", n, len(s.mcpInfos),
				s.trUI("servers"), s.trUI("enter reconnect"), s.trUI("ctrl+d disable/enable"), s.trUI("ctrl+f refresh"), s.trUI("tab list"),
				s.trUI("l log in"), s.trUI("c copy code"), s.trUI("o open browser"), s.trUI("a reset auth"), s.trUI("x uninstall"), s.trUI("esc close"))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.mcpPanelAction("reconnect", item.ID)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key == core.KeyRune && ev.Mods == 0 && s.app.Focused() != pl.filter.Node {
				switch ev.Rune {
				case 'n', 'N':
					s.OpenMCPForm("")
					return true
				case 'e', 'E':
					if item, ok := pl.selected(); ok {
						s.OpenMCPForm(item.ID)
					}
					return true
				case 'l', 'L':
					if item, ok := pl.selected(); ok {
						s.mcpOAuthLoginKey(item.ID)
					}
					return true
				case 'c', 'C':
					if item, ok := pl.selected(); ok {
						s.mcpOAuthCopyKey(item.ID)
					}
					return true
				case 'o', 'O':
					if item, ok := pl.selected(); ok {
						s.mcpOAuthOpenKey(item.ID)
					}
					return true
				case 'a', 'A':
					if item, ok := pl.selected(); ok {
						s.mcpOAuthResetKey(item.ID)
					}
					return true
				case 'x', 'X':
					if item, ok := pl.selected(); ok {
						s.mcpOAuthUninstallKey(item.ID)
					}
					return true
				}
			}
			if ev.Key != core.KeyRune || ev.Mods&core.ModCtrl == 0 {
				return false
			}
			item, ok := pl.selected()
			if !ok {
				return false
			}
			switch ev.Rune {
			case 'r', 'R':
				s.mcpPanelAction("reconnect", item.ID)
				return true
			case 'f', 'F':
				s.mcpPanelAction("refresh", item.ID)
				return true
			case 'd', 'D':
				info := s.mcpInfoByName(item.ID)
				if info == nil {
					return true
				}
				action := "disable"
				if info.Disabled {
					action = "enable"
				}
				s.mcpPanelAction(action, item.ID)
				return true
			}
			return false
		},
		Poll: func(pl *listPanelState) bool {
			// A login flow's state, prompt or countdown changing refreshes the
			// banner even when the host's server list did not change.
			flowChanged := s.mcpOAuthPoll()
			if s.opts.MCPProvider == nil {
				return flowChanged
			}
			next := s.opts.MCPProvider()
			if !reflect.DeepEqual(next, s.mcpInfos) {
				s.mcpInfos = next
				s.mcpOAuthSettled()
				return true
			}
			return flowChanged
		},
		PollInterval: 4 * time.Second,
		OnClose: func() {
			// A login belongs to the panel's lifetime: its ctx goes with the
			// panel unless the edit form is about to reopen it
			// (mcpKeepFlowsOnClose). cleanup runs twice per close (the dialog's
			// OnClose and the navigator's), so only the first - while the panel
			// is still the open one - decides.
			wasOpen := s.mcpPanel != nil
			s.mcpPanel = nil
			if wasOpen && !s.mcpKeepFlowsOnClose {
				s.mcpOAuthCancelAll()
			}
		},
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return "New server" },
				OnClick: func(*listPanelState) { s.OpenMCPForm("") },
			},
			{
				Label: func(*listPanelState) string { return "Edit" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.OpenMCPForm(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Reconnect" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.mcpPanelAction("reconnect", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if info := s.mcpInfoByName(item.ID); info != nil && info.Disabled {
							return "Enable"
						}
					}
					return "Disable"
				},
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok {
						return
					}
					info := s.mcpInfoByName(item.ID)
					if info == nil {
						return
					}
					action := "disable"
					if info.Disabled {
						action = "enable"
					}
					s.mcpPanelAction(action, item.ID)
				},
			},
			{
				Label: func(*listPanelState) string { return "Refresh" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.mcpPanelAction("refresh", item.ID)
					}
				},
			},
			{
				// The label flips to a retry once a login ended in expired /
				// failed, so the button reads as the same action as `l`.
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if fl := s.mcpOAuth[item.ID]; fl != nil && (fl.state == mcpOAuthExpired || fl.state == mcpOAuthFailed) {
							return "Retry log in"
						}
					}
					return "Log in"
				},
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.mcpOAuthLoginKey(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Reset auth" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.mcpOAuthResetKey(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Uninstall" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.mcpOAuthUninstallKey(item.ID)
					}
				},
			},
		},
	})
	s.mcpPanel = p
}

func (s *Shell) mcpInfoByName(name string) *MCPInfo {
	for i := range s.mcpInfos {
		if s.mcpInfos[i].Name == name {
			return &s.mcpInfos[i]
		}
	}
	return nil
}

func (s *Shell) mcpPanelAction(action, name string) {
	if s.mcpPanel == nil || name == "" {
		return
	}
	if s.opts.OnMCPAction == nil {
		s.toast(s.trUI("MCP actions are unavailable"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 MCP actions are read-only while running"), s.theme.Warning)
		return
	}
	if err := s.opts.OnMCPAction(action, name); err != nil {
		s.toast(fmt.Sprintf(s.trUI("MCP %s failed: %s"), action, err.Error()), s.theme.Danger)
		return
	}
	if s.opts.MCPProvider != nil {
		s.mcpInfos = s.opts.MCPProvider()
	}
	switch action {
	case "reconnect":
		s.toast(fmt.Sprintf(s.trUI("Reconnecting %s"), name), s.theme.Success)
	case "refresh":
		s.toast(fmt.Sprintf(s.trUI("Refreshed %s"), name), s.theme.Success)
	case "disable":
		s.toast(fmt.Sprintf(s.trUI("Disabled %s"), name), s.theme.Warning)
	case "enable":
		s.toast(fmt.Sprintf(s.trUI("Enabled %s"), name), s.theme.Success)
	}
	s.SetStatus(fmt.Sprintf(s.trUI("MCP: %s %s"), action, name))
	if s.mcpPanel != nil {
		s.mcpPanel.refresh(true)
	}
}

// MCPInfoSnapshot returns the currently loaded MCP infos (used in tests).
func (s *Shell) MCPInfoSnapshot() []MCPInfo { return append([]MCPInfo(nil), s.mcpInfos...) }
