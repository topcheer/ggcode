package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// OpenLanChat opens the LAN chat workbench. The report is supplied by the
// host so the shell stays independent of the lanchat runtime; sections are
// split into selectable rows with the full report in the detail pane.
func (s *Shell) OpenLanChat() {
	if s.lanChatPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	report := "LAN chat is unavailable in this session."
	if s.opts.OnLanChatReport != nil {
		if got := strings.TrimSpace(s.opts.OnLanChatReport()); got != "" {
			report = got
		}
	}
	// Opening the panel is how the legacy TUI cleared the LAN unread count
	// (lanchat_panel.go); the "#" reply prefill does the same. The unread
	// messages' inbox items resolve with it (U2).
	if s.lanChatUnread != 0 {
		s.clearLANChatUnread()
	}
	if events := s.lanChatEventsSection(); events != "" {
		report = events + "\n\n" + report
	}
	sections := strings.Split(report, "\n\n")
	items := make([]widgets.SelectItem, 0, len(sections))
	for i, section := range sections {
		section = strings.TrimSpace(section)
		if section == "" {
			continue
		}
		label := firstLine(section)
		if label == "" {
			label = fmt.Sprintf("Section %d", i+1)
		}
		items = append(items, widgets.SelectItem{ID: fmt.Sprintf("section-%d", i), Label: label, Description: firstLine(section)})
	}
	s.lanChatPanel = s.openListPanel(listPanelConfig{
		ID:          "lanchat.panel",
		Title:       "LAN Chat",
		Placeholder: "Filter sections…",
		Width:       92,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			out := make([]widgets.SelectItem, 0, len(items))
			for _, item := range items {
				if q == "" || strings.Contains(strings.ToLower(item.Label+" "+item.Description), q) {
					out = append(out, item)
				}
			}
			return out
		},
		Detail: func(pl *listPanelState, idx int) string {
			if idx < 0 || idx >= len(sections) {
				return report
			}
			return sections[idx]
		},
		Hint:    func(n int) string { return fmt.Sprintf("%d sections · esc close", n) },
		OnClose: func() { s.lanChatPanel = nil },
	})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
