package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

var knightSections = []string{"status", "budget", "queue", "skills", "staging", "policies", "memory", "audit"}

// OpenKnight opens the Knight guardian workbench. The no-arg /knight command
// lands here; text subcommands keep using the diagnostic path.
func (s *Shell) OpenKnight() {
	if s.knightPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	report := func(section string) string {
		if s.opts.OnKnightReport == nil {
			return "Knight is not available in this session."
		}
		return s.opts.OnKnightReport(section)
	}
	items := make([]widgets.SelectItem, 0, len(knightSections))
	for _, section := range knightSections {
		items = append(items, widgets.SelectItem{ID: section, Label: section, Description: "Knight " + section})
	}
	s.knightPanel = s.openListPanel(listPanelConfig{
		ID:          "knight.panel",
		Title:       "Knight",
		ListTitle:   "Sections",
		Placeholder: "Filter Knight sections…",
		Width:       96,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			out := make([]widgets.SelectItem, 0, len(items))
			for _, item := range items {
				if q == "" || strings.Contains(strings.ToLower(item.ID), q) {
					out = append(out, item)
				}
			}
			return out
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return report("status")
			}
			return "## " + strings.ToUpper(item.ID[:1]) + item.ID[1:] + "\n\n" + report(item.ID)
		},
		Hint: func(n int) string { return fmt.Sprintf("%d sections · reflect/on/off · esc close", n) },
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return "Reflect" },
				OnClick: func(pl *listPanelState) { s.runKnightAction(pl, "reflect") },
			},
			{
				Label:   func(*listPanelState) string { return "On" },
				OnClick: func(pl *listPanelState) { s.runKnightAction(pl, "on") },
			},
			{
				Label:   func(*listPanelState) string { return "Off" },
				OnClick: func(pl *listPanelState) { s.runKnightAction(pl, "off") },
			},
			{
				Label:   func(*listPanelState) string { return "Refresh" },
				OnClick: func(pl *listPanelState) { pl.refresh(true) },
			},
		},
		OnClose: func() { s.knightPanel = nil },
	})
}

func (s *Shell) runKnightAction(pl *listPanelState, action string) {
	if s.opts.OnKnightAction == nil {
		s.toast("Knight action unavailable", s.theme.Warning)
		return
	}
	result, err := s.opts.OnKnightAction(action)
	if err != nil {
		s.toast(err.Error(), s.theme.Danger)
		return
	}
	if result != "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
	}
	pl.refresh(true)
}
