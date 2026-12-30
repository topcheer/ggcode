package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenUsage opens the vendor quota/balance panel and fetches usage in the
// background so slow provider APIs never block the UI.
func (s *Shell) OpenUsage() {
	if s.usagePanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.UsageProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Vendor usage is unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Usage unavailable"))
		return
	}
	s.usageCache = nil
	s.usageLoaded = false
	s.usageInflight = false
	var p *listPanelState
	startFetch := func() {
		if s.usageInflight {
			return
		}
		// Opening the panel or pressing refresh means "try again now": drop
		// the usage service's cached failure so the provider really re-probes
		// (the sidebar ticks every minute and would otherwise hand back the
		// same error for up to a minute).
		if s.opts.UsageRetry != nil {
			s.opts.UsageRetry()
		}
		s.usageInflight = true
		s.usageLoaded = false
		provider := s.opts.UsageProvider
		if s.opts.UsageResolver != nil {
			// On the UI thread (panel open / refresh button).
			provider = s.opts.UsageResolver()
		}
		if provider == nil {
			s.usageInflight = false
			return
		}
		// safego.Go only adds panic recovery; the provider still runs off the
		// UI thread and the result is still applied through s.ui.
		safego.Go("tui2-usage-fetch", func() {
			defer func() {
				if r := recover(); r != nil {
					// A panicking provider must not leave usageInflight set
					// forever (the panel would stick on "Checking usage…"
					// and never refetch). Re-panic so safego still reports it.
					s.ui(func() {
						s.usageInflight = false
						s.usageLoaded = true
						s.usageCache = []UsageInfo{{Vendor: s.trUI("Vendor usage"), Error: fmt.Sprintf("fetch failed: %v", r)}}
						if s.usagePanel != nil && s.usagePanel == p {
							p.refresh(true)
						}
					})
					panic(r)
				}
			}()
			res := provider()
			s.ui(func() {
				s.usageInflight = false
				s.usageLoaded = true
				s.usageCache = res
				if s.usagePanel != nil && s.usagePanel == p {
					p.refresh(true)
				}
			})
		})
	}
	p = s.openListPanel(listPanelConfig{
		ID:          "usage.panel",
		Title:       "Vendor usage",
		Placeholder: "Filter usage entries\u2026",
		Width:       78,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			if !s.usageLoaded {
				if !s.usageInflight {
					startFetch()
				}
				return []widgets.SelectItem{{ID: "loading", Label: s.trUI("Checking usage…"), Description: s.trUI("fetching vendor quota")}}
			}
			items := make([]widgets.SelectItem, 0, len(s.usageCache))
			for i, u := range s.usageCache {
				hay := strings.ToLower(u.Vendor + " " + u.Balance + " " + u.Source + " " + u.Error)
				for _, w := range u.Windows {
					hay += " " + strings.ToLower(w.Label)
				}
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				label := u.Vendor
				desc := ""
				switch {
				case u.Error != "":
					desc = s.trUI("error") + ": " + compactOneLine(u.Error, 60)
				case u.Balance != "":
					desc = s.trUI("balance") + ": " + u.Balance
				case len(u.Windows) > 0:
					desc = formatUsageWindows(u.Windows, 60)
				default:
					desc = s.trUI("no usage data")
				}
				items = append(items, widgets.SelectItem{ID: fmt.Sprintf("usage:%d", i), Label: label, Description: desc})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok || !strings.HasPrefix(item.ID, "usage:") {
				return ""
			}
			var n int
			if _, err := fmt.Sscanf(item.ID, "usage:%d", &n); err != nil {
				return ""
			}
			if n < 0 || n >= len(s.usageCache) {
				return ""
			}
			u := s.usageCache[n]
			lines := []string{s.trUI("vendor") + ": " + u.Vendor}
			if u.Balance != "" {
				lines = append(lines, s.trUI("balance")+": "+u.Balance)
			}
			if u.Source != "" {
				lines = append(lines, s.trUI("source")+": "+u.Source)
			}
			for _, w := range u.Windows {
				line := fmt.Sprintf("%s: %.1f%% %s", w.Label, w.UsedPercent, s.trUI("used"))
				if w.ResetsAt != "" {
					line += " · " + fmt.Sprintf(s.trUI("resets %s"), w.ResetsAt)
				}
				lines = append(lines, line)
			}
			if u.Error != "" {
				lines = append(lines, s.trUI("error")+": "+compactOneLine(u.Error, 140))
			}
			return strings.Join(lines, "\n")
		},
		DetailBuilder: func(pl *listPanelState, idx int) *core.Node {
			return s.usageDetailNode(pl)
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok || !strings.HasPrefix(item.ID, "usage:") {
				return ""
			}
			var n int
			if _, err := fmt.Sscanf(item.ID, "usage:%d", &n); err != nil {
				return ""
			}
			if n < 0 || n >= len(s.usageCache) {
				return ""
			}
			return s.usageDetailMarkdown(s.usageCache[n])
		},
		Hint: func(n int) string {
			if !s.usageLoaded {
				return s.trUI("checking usage… · esc close")
			}
			return fmt.Sprintf("%d %s · %s · %s · %s", n, s.trUI("entries"), s.trUI("tab list"), s.trUI("r refresh"), s.trUI("esc close"))
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if s.app.Focused() == pl.filter.Node {
				return false
			}
			if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'r' || ev.Rune == 'R') {
				startFetch()
				pl.refresh(true)
				return true
			}
			return false
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Refresh" },
				OnClick: func(pl *listPanelState) {
					startFetch()
					pl.refresh(true)
				},
			},
		},
		OnClose: func() {
			s.usagePanel = nil
			s.usageCache = nil
			s.usageLoaded = false
			s.usageInflight = false
		},
	})
	s.usagePanel = p
}

func formatUsageWindows(windows []UsageWindowInfo, max int) string {
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Label, w.UsedPercent))
	}
	return compactOneLine(strings.Join(parts, " \u00b7 "), max)
}

// usageDetailNode renders quota windows with Meter bars instead of plain text.
func (s *Shell) usageDetailNode(pl *listPanelState) *core.Node {
	root := core.NewNode("usage.detail")
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Gap = 1
	item, ok := pl.selected()
	if !ok || !strings.HasPrefix(item.ID, "usage:") {
		return root
	}
	var n int
	if _, err := fmt.Sscanf(item.ID, "usage:%d", &n); err != nil || n < 0 || n >= len(s.usageCache) {
		return root
	}
	u := s.usageCache[n]
	th := s.theme
	title := widgets.NewText("usage.detail.vendor", widgets.TextOptions{
		Text: u.Vendor, Style: core.Style{Fg: th.Accent, Bold: true}, Wrap: textutil.NoWrap, Truncate: true,
	})
	root.AddChild(title.Node)
	if u.Balance != "" {
		bal := widgets.NewText("usage.detail.balance", widgets.TextOptions{
			Text: fmt.Sprintf(s.trUI("Balance %s"), u.Balance), Style: core.Style{Fg: th.Success, Bold: true}, Wrap: textutil.NoWrap,
		})
		root.AddChild(bal.Node)
	}
	if u.Source != "" {
		src := widgets.NewText("usage.detail.source", widgets.TextOptions{
			Text: fmt.Sprintf(s.trUI("Source %s"), u.Source), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
		})
		root.AddChild(src.Node)
	}
	for i, w := range u.Windows {
		label := widgets.NewText(fmt.Sprintf("usage.detail.window.%d", i), widgets.TextOptions{
			Text: w.Label, Style: core.Style{Fg: th.Text, Bold: true}, Wrap: textutil.NoWrap,
		})
		root.AddChild(label.Node)
		pct := w.UsedPercent
		fill := th.Success
		switch {
		case pct >= 90:
			fill = th.Danger
		case pct >= 70:
			fill = th.Warning
		}
		meter := widgets.NewMeter(fmt.Sprintf("usage.detail.meter.%d", i), widgets.MeterOptions{
			Value:       pct / 100,
			ShowPercent: true,
			Style:       core.Style{Fg: th.Text},
			FillStyle:   core.Style{Fg: fill},
			TrackStyle:  core.Style{Fg: th.Border},
		})
		meter.Node.Style.Width = core.Percent(100)
		root.AddChild(meter.Node)
		if w.ResetsAt != "" {
			reset := widgets.NewText(fmt.Sprintf("usage.detail.reset.%d", i), widgets.TextOptions{
				Text: fmt.Sprintf(s.trUI("resets %s"), w.ResetsAt), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
			})
			root.AddChild(reset.Node)
		}
	}
	if u.Error != "" {
		errText := widgets.NewText("usage.detail.error", widgets.TextOptions{
			Text: u.Error, Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord,
		})
		root.AddChild(errText.Node)
	}
	return root
}
