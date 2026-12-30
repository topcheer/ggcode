package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenStats shows the session metrics report in a scrollable dialog.
func (s *Shell) OpenStats() {
	if s.statsOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.StatsProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Session metrics are unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Stats unavailable"))
		return
	}
	report := strings.TrimSpace(s.opts.StatsProvider())
	if report == "" {
		report = s.trUI("No turn metrics recorded for this session yet.")
	}
	s.statsOpen = true
	th := s.theme
	cleanup := func() {
		s.statsOpen = false
		s.statsDLG = nil
		s.statsMD = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "stats",
		Title:       s.trUI("Session stats"),
		Width:       84,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := s.newMarkdown("stats.body", s.markdownOpts(report))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("stats.hint", widgets.TextOptions{
		Text:  s.trUI("↑↓ pgup/pgdn scroll · esc close"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.statsDLG = dlg
	s.statsMD = md
	r := route.Route{Kind: route.Dialog, ID: "stats"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

// OpenConfig opens the searchable read-only configuration panel.
func (s *Shell) OpenConfig() {
	if s.configPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.ConfigProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Configuration is unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Configuration unavailable"))
		return
	}
	s.configPanel = s.openListPanel(listPanelConfig{
		ID:          "config.panel",
		Title:       "Configuration",
		Placeholder: "Filter settings by group, key or value\u2026",
		Width:       90,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			settings := s.opts.ConfigProvider()
			items := make([]widgets.SelectItem, 0, len(settings))
			for i, st := range settings {
				hay := strings.ToLower(st.Group + " " + st.Key + " " + st.Value)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				label := st.Key
				if st.Group != "" {
					label = st.Group + "." + st.Key
				}
				items = append(items, widgets.SelectItem{
					ID:          fmt.Sprintf("setting:%d", i),
					Label:       label,
					Description: compactOneLine(st.Value, 62),
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			st, ok := s.configSettingForItem(pl)
			if !ok {
				return ""
			}
			lines := []string{s.trUI("key") + ": " + st.Key}
			if st.Group != "" {
				lines = append(lines, s.trUI("group")+": "+st.Group)
			}
			lines = append(lines, s.trUI("value")+": "+st.Value)
			return strings.Join(lines, "\n")
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			st, ok := s.configSettingForItem(pl)
			if !ok {
				return ""
			}
			return s.settingDetailMarkdown(st)
		},
		Hint: func(n int) string {
			// The letter keys need the list focused (Tab), like every panel
			// with a filter: typing "c" in the filter must stay typing.
			return fmt.Sprintf("%d %s · %s · %s · %s", n, s.trUI("settings"), s.trUI("tab list"), s.trUI("c copy value"), s.trUI("esc close"))
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if s.app.Focused() == pl.filter.Node {
				return false
			}
			if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'e' || ev.Rune == 'E') {
				s.OpenSettingsForm()
				return true
			}
			if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'c' || ev.Rune == 'C') {
				if st, ok := s.configSettingForItem(pl); ok {
					if s.app.CopyText(st.Value) {
						s.toast(fmt.Sprintf(s.trUI("Copied %s"), st.Key), s.theme.Success)
					}
				}
				return true
			}
			return false
		},
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return "Edit settings" },
				OnClick: func(*listPanelState) { s.OpenSettingsForm() },
			},
			{
				Label: func(*listPanelState) string { return "Copy value" },
				OnClick: func(pl *listPanelState) {
					if st, ok := s.configSettingForItem(pl); ok {
						if s.app.CopyText(st.Value) {
							s.toast(fmt.Sprintf(s.trUI("Copied %s"), st.Key), s.theme.Success)
						}
					}
				},
			},
		},
		OnClose: func() { s.configPanel = nil },
	})
}

func (s *Shell) configSettingForItem(pl *listPanelState) (SettingInfo, bool) {
	item, ok := pl.selected()
	if !ok || !strings.HasPrefix(item.ID, "setting:") {
		return SettingInfo{}, false
	}
	var n int
	if _, err := fmt.Sscanf(item.ID, "setting:%d", &n); err != nil {
		return SettingInfo{}, false
	}
	settings := s.opts.ConfigProvider()
	if n < 0 || n >= len(settings) {
		return SettingInfo{}, false
	}
	return settings[n], true
}

// formatMetricDuration renders a duration compactly for metric reports.
func formatMetricDuration(d time.Duration) string {
	if d <= 0 {
		return "0ms"
	}
	if d >= time.Second {
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
	return fmt.Sprintf("%dms", d.Milliseconds())
}
