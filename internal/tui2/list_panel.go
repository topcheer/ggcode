package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// listPanelAction is a clickable footer button for a list panel. Label is
// evaluated on refresh so buttons can reflect the current selection.
type listPanelAction struct {
	Label   func(p *listPanelState) string
	OnClick func(p *listPanelState)
}

// listPanelConfig describes a searchable list dialog used by panels such as
// MCP servers, IM adapters, skills, tools, and the file browser.
type listPanelConfig struct {
	ID          string
	Title       string
	Placeholder string
	Width       int
	Items       func(query string) []widgets.SelectItem
	Detail      func(p *listPanelState, index int) string
	Hint        func(count int) string
	OnSelect    func(p *listPanelState, item widgets.SelectItem, index int)
	OnKey       func(p *listPanelState, ev *core.KeyEvent) bool
	OnClose     func()
	Actions     []listPanelAction
}

// listPanelState holds the widgets of one open searchable list panel.
type listPanelState struct {
	id      string
	cfg     listPanelConfig
	dlg     *widgets.Dialog
	filter  *widgets.Input
	sel     *widgets.Select
	detail  *widgets.Text
	hint    *widgets.Text
	actions []listPanelAction
	buttons []*widgets.Button
}

// openListPanel builds and pushes a searchable list dialog. The caller checks
// liveTopLayer before invoking it.
func (s *Shell) openListPanel(cfg listPanelConfig) *listPanelState {
	if cfg.Width <= 0 {
		cfg.Width = 80
	}
	th := s.theme
	p := &listPanelState{id: cfg.ID, cfg: cfg, actions: cfg.Actions}
	cleanup := func() {
		if cb := p.cfg.OnClose; cb != nil {
			cb()
		}
		p.dlg = nil
		p.filter = nil
		p.sel = nil
		p.detail = nil
		p.hint = nil
		p.buttons = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          cfg.ID,
		Title:       cfg.Title,
		Width:       cfg.Width,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	filter := widgets.NewInput(cfg.ID+".filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: cfg.Placeholder,
		OnChange: func(q string) {
			p.applyFilter(q, false)
		},
		OnSubmit: func(string) { p.selectCurrent() },
		OnCancel: func() { dlg.Close() },
	})
	sel := widgets.NewSelect(cfg.ID+".list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    10,
		OnSelect: func(item widgets.SelectItem, index int) {
			p.selectCurrent()
		},
		OnMove: func(int) { p.updateDetail() },
	})
	origFilterKey := filter.Node.KeyFunc
	filter.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if p.cfg.OnKey != nil && p.cfg.OnKey(p, ev) {
			return true
		}
		switch ev.Key {
		case core.KeyUp, core.KeyDown, core.KeyHome, core.KeyEnd:
			if sel.Node.KeyFunc != nil && sel.Node.KeyFunc(sel.Node, ev) {
				p.updateDetail()
				return true
			}
		}
		if origFilterKey != nil {
			return origFilterKey(n, ev)
		}
		return false
	}
	p.dlg = dlg
	p.filter = filter
	p.sel = sel
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(filter.Node)
	dlg.Body.AddChild(sel.Node)
	detail := widgets.NewText(cfg.ID+".detail", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.WrapWord,
	})
	detail.Node.Style.Height = core.Px(4)
	dlg.Body.AddChild(detail.Node)
	p.detail = detail
	hint := widgets.NewText(cfg.ID+".hint", widgets.TextOptions{
		Style:    core.Style{Fg: th.Muted},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	hint.Node.Style.Height = core.Px(1)
	hint.Node.Style.FlexGrow = 1
	hint.Node.Style.FlexShrink = 1
	hint.Node.Style.MinWidth = core.Px(4)
	dlg.Footer.AddChild(hint.Node)
	p.hint = hint
	for i := range cfg.Actions {
		idx := i
		btn := widgets.NewButton(fmt.Sprintf("%s.action.%d", cfg.ID, i), widgets.ButtonOptions{
			Label:   " ",
			Style:   core.Style{Fg: th.Accent, Bold: true},
			Hover:   core.Style{Fg: th.Accent, Bold: true, Reverse: true},
			Padding: core.Symmetric(0, 1),
			OnClick: func() {
				if idx < len(p.actions) && p.actions[idx].OnClick != nil {
					p.actions[idx].OnClick(p)
					p.syncActions()
				}
			},
		})
		btn.Node.Style.FlexShrink = 0
		dlg.Footer.AddChild(btn.Node)
		p.buttons = append(p.buttons, btn)
	}

	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if p.cfg.OnKey != nil && p.cfg.OnKey(p, ev) {
			return true
		}
		if ev.Key == core.KeyEsc {
			dlg.Close()
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	p.applyFilter("", false)
	r := route.Route{Kind: route.Dialog, ID: cfg.ID}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: filter.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
		return nil
	}
	return p
}

func (p *listPanelState) applyFilter(query string, keepSel bool) {
	if p == nil || p.sel == nil || p.cfg.Items == nil {
		return
	}
	prev := 0
	if keepSel {
		prev = p.sel.SelectedIndex()
	}
	items := p.cfg.Items(query)
	p.sel.SetItems(items)
	if keepSel && prev > 0 && prev < len(items) {
		p.sel.SetSelected(prev)
	}
	p.updateDetail()
	if p.hint != nil && p.cfg.Hint != nil {
		p.hint.SetText(p.cfg.Hint(len(items)))
	}
	p.syncActions()
}

func (p *listPanelState) syncActions() {
	if p == nil {
		return
	}
	for i, btn := range p.buttons {
		if i >= len(p.actions) || btn == nil || p.actions[i].Label == nil {
			continue
		}
		label := strings.TrimSpace(p.actions[i].Label(p))
		if label == "" {
			label = "·"
		}
		if btn.Label != label {
			btn.SetLabel(label)
		}
	}
}

// actionButton exposes a footer action button (used in tests).
func (p *listPanelState) actionButton(label string) *widgets.Button {
	if p == nil {
		return nil
	}
	for _, b := range p.buttons {
		if b != nil && strings.Contains(b.Label, label) {
			return b
		}
	}
	return nil
}

func (p *listPanelState) updateDetail() {
	if p == nil || p.detail == nil || p.sel == nil {
		return
	}
	text := ""
	if p.cfg.Detail != nil {
		text = p.cfg.Detail(p, p.sel.SelectedIndex())
	}
	p.detail.SetText(text)
}

func (p *listPanelState) selectCurrent() {
	if p == nil || p.sel == nil || p.cfg.OnSelect == nil {
		return
	}
	item, ok := p.sel.SelectedItem()
	if !ok {
		return
	}
	p.cfg.OnSelect(p, item, p.sel.SelectedIndex())
}

func (p *listPanelState) refresh(keepSel bool) {
	if p == nil || p.filter == nil {
		return
	}
	p.applyFilter(p.filter.Value(), keepSel)
}

func (p *listPanelState) selected() (widgets.SelectItem, bool) {
	if p == nil || p.sel == nil {
		return widgets.SelectItem{}, false
	}
	return p.sel.SelectedItem()
}

func (p *listPanelState) query() string {
	if p == nil || p.filter == nil {
		return ""
	}
	return p.filter.Value()
}

func (p *listPanelState) close() {
	if p != nil && p.dlg != nil {
		p.dlg.Close()
	}
}
