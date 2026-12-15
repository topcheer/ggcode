package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

func cronJobSummary(j CronInfo) string {
	state := "active"
	if j.Paused {
		state = "paused"
	}
	kind := "recurring"
	if !j.Recurring {
		kind = "one-shot"
	}
	parts := []string{state, kind}
	if !j.NextFire.IsZero() {
		parts = append(parts, "next "+j.NextFire.Local().Format("01-02 15:04"))
	}
	if j.FireCount > 0 {
		parts = append(parts, fmt.Sprintf("%d fires", j.FireCount))
	}
	return strings.Join(parts, " \u00b7 ")
}

// OpenCron opens the scheduled cron jobs panel.
func (s *Shell) OpenCron() {
	if s.cronPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.CronProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Cron scheduling is unavailable in this session."}, true)
		s.SetStatus("Cron unavailable")
		return
	}
	s.cronPanel = s.openListPanel(listPanelConfig{
		ID:          "cron.panel",
		Title:       "Scheduled jobs",
		Placeholder: "Filter cron jobs by id, schedule or prompt\u2026",
		Width:       86,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			jobs := s.opts.CronProvider()
			items := make([]widgets.SelectItem, 0, len(jobs))
			for _, j := range jobs {
				hay := strings.ToLower(j.ID + " " + j.CronExpr + " " + j.Prompt + " " + j.PausedReason)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				icon := "\u25cf"
				if j.Paused {
					icon = "\u23f8"
				}
				label := icon + " " + j.ID + " \u00b7 " + j.CronExpr
				if !j.Recurring && j.CronExpr == "" {
					label = icon + " " + j.ID + " \u00b7 one-shot"
				}
				items = append(items, widgets.SelectItem{ID: j.ID, Label: label, Description: cronJobSummary(j)})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, j := range s.opts.CronProvider() {
				if j.ID != item.ID {
					continue
				}
				lines := []string{"job: " + j.ID + " \u00b7 " + cronJobSummary(j)}
				if j.CronExpr != "" {
					lines = append(lines, "schedule: "+j.CronExpr)
				}
				if j.Prompt != "" {
					lines = append(lines, "prompt: "+compactOneLine(j.Prompt, 150))
				}
				if j.PausedReason != "" {
					lines = append(lines, "paused: "+compactOneLine(j.PausedReason, 120))
				}
				if j.MissedCount > 0 {
					lines = append(lines, fmt.Sprintf("missed: %d", j.MissedCount))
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
			if j := s.cronInfoByID(item.ID); j != nil {
				return cronDetailMarkdown(*j)
			}
			return ""
		},
		Hint: func(n int) string {
			if n == 0 {
				return "no scheduled jobs \u00b7 use cron_create or /cron in chat to add one \u00b7 esc close"
			}
			return fmt.Sprintf("%d jobs \u00b7 enter pause/resume \u00b7 ctrl+x delete \u00b7 esc close", n)
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			action := "pause"
			if j := s.cronInfoByID(item.ID); j != nil && j.Paused {
				action = "resume"
			}
			s.cronPanelAction(pl, action, item.ID)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key == core.KeyRune && ev.Mods == 0 && s.app.Focused() != pl.filter.Node {
				switch ev.Rune {
				case 'n', 'N':
					s.OpenCronForm("")
					return true
				case 'e', 'E':
					if item, ok := pl.selected(); ok {
						s.OpenCronForm(item.ID)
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
			case 'x', 'X':
				s.cronPanelAction(pl, "delete", item.ID)
				return true
			}
			return false
		},
		OnClose: func() { s.cronPanel = nil },
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return "New job" },
				OnClick: func(*listPanelState) { s.OpenCronForm("") },
			},
			{
				Label: func(*listPanelState) string { return "Edit" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.OpenCronForm(item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if j := s.cronInfoByID(item.ID); j != nil && j.Paused {
							return "Resume"
						}
					}
					return "Pause"
				},
				OnClick: func(pl *listPanelState) {
					item, ok := pl.selected()
					if !ok {
						return
					}
					action := "pause"
					if j := s.cronInfoByID(item.ID); j != nil && j.Paused {
						action = "resume"
					}
					s.cronPanelAction(pl, action, item.ID)
				},
			},
			{
				Label: func(*listPanelState) string { return "Delete" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.cronPanelAction(pl, "delete", item.ID)
					}
				},
			},
		},
	})
}

func (s *Shell) cronInfoByID(id string) *CronInfo {
	if s.opts.CronProvider == nil {
		return nil
	}
	for _, j := range s.opts.CronProvider() {
		if j.ID == id {
			cp := j
			return &cp
		}
	}
	return nil
}

func (s *Shell) cronPanelAction(pl *listPanelState, action, id string) {
	if s.opts.OnCronAction == nil {
		s.toast("Cron actions are unavailable", s.theme.Warning)
		return
	}
	if err := s.opts.OnCronAction(action, id); err != nil {
		s.toast("Cron "+action+" failed: "+err.Error(), s.theme.Danger)
		return
	}
	switch action {
	case "pause":
		s.toast("Paused job "+id, s.theme.Warning)
	case "resume":
		s.toast("Resumed job "+id, s.theme.Success)
	case "delete":
		s.toast("Deleted job "+id, s.theme.Warning)
	}
	s.SetStatus("Cron: " + action + " " + id)
	if pl != nil {
		pl.refresh(true)
	}
}
