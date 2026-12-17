package tui2

import (
	"fmt"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

type themeChoice struct {
	Name  string
	Theme Theme
}

var themeChoices = []themeChoice{
	{Name: "dark", Theme: DefaultTheme()},
	{Name: "light", Theme: LightTheme()},
	{Name: "high-contrast", Theme: HighContrastTheme()},
}

// OpenThemePicker opens a live-preview theme panel. Selecting a theme applies
// it immediately and persists it through OnThemeSelect.
func (s *Shell) OpenThemePicker() {
	if s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	s.openListPanel(listPanelConfig{
		ID:          "theme.picker",
		Title:       "Theme",
		ListTitle:   "Themes",
		Placeholder: "Filter themes…",
		Width:       92,
		Items: func(query string) []widgets.SelectItem {
			items := make([]widgets.SelectItem, 0, len(themeChoices))
			for _, choice := range themeChoices {
				desc := "Preview"
				if choice.Name == s.themeName {
					desc = "Active"
				}
				items = append(items, widgets.SelectItem{
					ID:          choice.Name,
					Label:       choice.Name,
					Description: desc,
					Data:        choice.Name,
				})
			}
			return items
		},
		DetailBuilder: func(p *listPanelState, index int) *core.Node {
			choice := themeChoices[0]
			if item, ok := p.selected(); ok {
				for _, c := range themeChoices {
					if c.Name == item.ID {
						choice = c
						break
					}
				}
			}
			return s.themePreviewNode(choice.Theme, choice.Name)
		},
		Hint: func(count int) string {
			return fmt.Sprintf("%d themes · enter apply live · esc close", count)
		},
		OnSelect: func(p *listPanelState, item widgets.SelectItem, index int) {
			for _, choice := range themeChoices {
				if choice.Name != item.ID {
					continue
				}
				s.theme = choice.Theme
				s.themeName = choice.Name
				s.opts.ThemeName = choice.Name
				s.app.Root().MarkDirty()
				if s.opts.OnThemeSelect != nil {
					if err := s.opts.OnThemeSelect(choice.Name); err != nil {
						s.toast("Theme save failed: "+err.Error(), s.theme.Danger)
						return
					}
				}
				s.toast("Theme: "+choice.Name, s.theme.Accent)
				if p != nil {
					p.refresh(true)
				}
				return
			}
		},
	})
}

// themePreviewNode draws a compact live preview of the selected theme.
func (s *Shell) themePreviewNode(th Theme, name string) *core.Node {
	n := core.NewNode("theme.preview." + name)
	n.Style.Height = core.Px(9)
	n.Style.Width = core.Percent(100)
	n.DrawFunc = func(node *core.Node, ctx *core.DrawContext) {
		ctx.Fill(node.Bounds, core.Style{Bg: th.Bg})
		panel := core.Rect{X: node.Bounds.X + 1, Y: node.Bounds.Y + 1, W: max(0, node.Bounds.W-2), H: max(0, node.Bounds.H-2)}
		ctx.Fill(panel, core.Style{Bg: th.Panel})
		ctx.Text(panel.X+1, panel.Y, name, core.Style{Fg: th.Accent, Bg: th.Panel, Bold: true}, "")
		ctx.Text(panel.X+1, panel.Y+2, "The quick brown fox jumps over the lazy dog.", core.Style{Fg: th.Text, Bg: th.Panel}, "")
		ctx.Text(panel.X+1, panel.Y+3, "Secondary text stays readable.", core.Style{Fg: th.Muted, Bg: th.Panel}, "")
		ctx.Text(panel.X+1, panel.Y+4, "success", core.Style{Fg: th.Success, Bg: th.Panel}, "")
		ctx.Text(panel.X+10, panel.Y+4, "warning", core.Style{Fg: th.Warning, Bg: th.Panel}, "")
		ctx.Text(panel.X+20, panel.Y+4, "danger", core.Style{Fg: th.Danger, Bg: th.Panel}, "")
		swatches := []struct {
			label string
			color core.Color
		}{{"bg", th.Bg}, {"panel", th.Panel}, {"surface", th.Surface}, {"accent", th.AccentSoft}}
		for i, sw := range swatches {
			x := panel.X + 1 + i*12
			ctx.Fill(core.Rect{X: x, Y: panel.Y + 6, W: 10, H: 1}, core.Style{Bg: sw.color})
			ctx.Text(x, panel.Y+6, " "+sw.label+" ", core.Style{Fg: th.Text, Bg: sw.color}, "")
		}
	}
	return n
}
