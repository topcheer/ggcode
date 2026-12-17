package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/widgets"
)

func reportSections(report string) []string {
	sections := strings.Split(report, "\n\n")
	out := make([]string, 0, len(sections))
	for _, section := range sections {
		if strings.TrimSpace(section) != "" {
			out = append(out, strings.TrimSpace(section))
		}
	}
	return out
}

// OpenImpersonate opens a workbench for the active provider/model identity.
// The report is host-supplied; actions operate on the live model picker or
// copy the current identity for reuse.
func (s *Shell) OpenImpersonate() {
	if s.impersonatePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	report := s.trUI("Provider impersonation is unavailable in this session.")
	if s.opts.OnImpersonateReport != nil {
		if got := strings.TrimSpace(s.opts.OnImpersonateReport()); got != "" {
			report = got
		}
	}
	sections := reportSections(report)
	items := make([]widgets.SelectItem, 0, len(sections))
	for i, section := range sections {
		items = append(items, widgets.SelectItem{ID: fmt.Sprintf("section-%d", i), Label: firstLine(section), Description: firstLine(section)})
	}
	s.impersonatePanel = s.openListPanel(listPanelConfig{
		ID:          "impersonate.panel",
		Title:       "Impersonate",
		Placeholder: "Filter identity sections…",
		Width:       94,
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
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			if idx < 0 || idx >= len(sections) {
				return report
			}
			return sections[idx]
		},
		Hint: func(n int) string { return fmt.Sprintf("%d sections · esc close", n) },
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Open model picker" },
				OnClick: func(pl *listPanelState) {
					pl.close()
					s.OpenModelPicker()
				},
			},
			{
				Label: func(*listPanelState) string { return "Copy report" },
				OnClick: func(*listPanelState) {
					if s.app.CopyText(report) {
						s.toast(s.trUI("Copied impersonation report"), s.theme.Success)
					}
				},
			},
			{
				Label:   func(*listPanelState) string { return "Refresh" },
				OnClick: func(pl *listPanelState) { pl.refresh(true) },
			},
		},
		OnClose: func() { s.impersonatePanel = nil },
	})
}

// OpenStream opens the live-stream workbench. The host owns the stream
// manager; this panel exposes status, start/stop, and a live refresh loop.
func (s *Shell) OpenStream() {
	if s.streamPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	report := s.trUI("Live streaming is unavailable in this session.")
	if s.opts.OnStreamReport != nil {
		if got := strings.TrimSpace(s.opts.OnStreamReport()); got != "" {
			report = got
		}
	}
	sections := reportSections(report)
	items := make([]widgets.SelectItem, 0, len(sections))
	for i, section := range sections {
		items = append(items, widgets.SelectItem{ID: fmt.Sprintf("section-%d", i), Label: firstLine(section), Description: firstLine(section)})
	}
	s.streamPanel = s.openListPanel(listPanelConfig{
		ID:          "stream.panel",
		Title:       "Live Stream",
		Placeholder: "Filter stream sections…",
		Width:       94,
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
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			if idx < 0 || idx >= len(sections) {
				return report
			}
			return sections[idx]
		},
		Hint:         func(n int) string { return fmt.Sprintf("%d sections · live refresh · esc close", n) },
		PollInterval: 2 * time.Second,
		Poll: func(pl *listPanelState) bool {
			if s.opts.OnStreamReport == nil {
				return false
			}
			next := strings.TrimSpace(s.opts.OnStreamReport())
			if next == report {
				return false
			}
			report = next
			sections = reportSections(report)
			items = items[:0]
			for i, section := range sections {
				items = append(items, widgets.SelectItem{ID: fmt.Sprintf("section-%d", i), Label: firstLine(section), Description: firstLine(section)})
			}
			return true
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Start" },
				OnClick: func(pl *listPanelState) {
					if s.opts.OnStreamAction == nil {
						return
					}
					if err := s.opts.OnStreamAction("start"); err != nil {
						s.toast(err.Error(), s.theme.Danger)
						return
					}
					pl.refresh(true)
				},
			},
			{
				Label: func(*listPanelState) string { return "Stop" },
				OnClick: func(pl *listPanelState) {
					if s.opts.OnStreamAction == nil {
						return
					}
					if err := s.opts.OnStreamAction("stop"); err != nil {
						s.toast(err.Error(), s.theme.Danger)
						return
					}
					pl.refresh(true)
				},
			},
			{
				Label:   func(*listPanelState) string { return "Refresh" },
				OnClick: func(pl *listPanelState) { pl.refresh(true) },
			},
		},
		OnClose: func() { s.streamPanel = nil },
	})
}
