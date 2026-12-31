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
	ListTitle   string
	Placeholder string
	// InitialQuery pre-fills the filter, used by focused entry points such as
	// /qq or /telegram that open the unified IM panel scoped to one platform.
	InitialQuery string
	// SelectedID selects a specific row after the initial filter is applied.
	// Used by entry points that open a live panel for one known agent.
	SelectedID string
	Width      int
	Items      func(query string) []widgets.SelectItem
	// Detail renders plain text in the right pane; DetailMarkdown renders rich
	// Markdown (headings, lists, code blocks) instead.
	Detail         func(p *listPanelState, index int) string
	DetailMarkdown func(p *listPanelState, index int) string
	// DetailBuilder renders a custom widget subtree in the detail pane
	// (meters, code blocks, previews) instead of text/Markdown.
	DetailBuilder func(p *listPanelState, index int) *core.Node
	// Poll is called every PollInterval while the panel is open; returning
	// true refreshes the list/detail in place (live dashboards).
	Poll         func(p *listPanelState) bool
	PollInterval time.Duration
	Hint         func(count int) string
	// Count derives the number Hint reports from the filtered rows. Nil counts
	// every row; a panel whose rows include non-item entries (the inbox's kind
	// headers and placeholder) passes a hook that counts only its items.
	Count    func(items []widgets.SelectItem) int
	OnSelect func(p *listPanelState, item widgets.SelectItem, index int)
	OnKey    func(p *listPanelState, ev *core.KeyEvent) bool
	OnClose  func()
	Actions  []listPanelAction
	// FillList sizes the list to the full pane height instead of a fixed row
	// count, so a long list uses the space above the footer hint. The Select
	// is re-windowed after the first layout and on every terminal resize.
	FillList bool
	// LeftWidth overrides the list pane width (default 42%) for panels whose
	// rows carry a longer status line than the detail pane needs room for.
	LeftWidth *core.Dimension
}

// listPanelState holds the widgets of one open searchable list panel.
type listPanelState struct {
	id           string
	cfg          listPanelConfig
	dlg          *widgets.Dialog
	filter       *widgets.Input
	sel          *widgets.Select
	detail       *widgets.Text
	detailMD     *widgets.Markdown
	detailHost   *core.Node
	detailScroll *widgets.ScrollBox
	pollStop     func()
	leftTitle    *widgets.Text
	rightTitle   *widgets.Text
	detailsLabel string
	hint         *widgets.Text
	actions      []listPanelAction
	buttons      []*widgets.Button

	// preserveDetailScroll suppresses the ScrollToTop that updateDetail
	// normally performs on selection changes. Live panels (streaming
	// subagents/teammates) refresh in place so the user can keep reading
	// without being yanked back to the top on every delta.
	preserveDetailScroll bool

	// fitStop ends the FillList ticker; listRows is the row budget the Select
	// was last windowed to.
	fitStop  func()
	listRows int
}

// openListPanel builds and pushes a searchable list dialog. The caller checks
// liveTopLayer before invoking it.
func (s *Shell) openListPanel(cfg listPanelConfig) *listPanelState {
	if cfg.Width <= 0 {
		cfg.Width = 96
	}
	if cfg.Width < 90 {
		cfg.Width = 90
	}
	if cfg.ListTitle == "" {
		cfg.ListTitle = "Items"
	}
	cfg.Title = s.trUI(cfg.Title)
	cfg.ListTitle = s.trUI(cfg.ListTitle)
	cfg.Placeholder = s.trUI(cfg.Placeholder)
	for i := range cfg.Actions {
		orig := cfg.Actions[i].Label
		if orig != nil {
			cfg.Actions[i].Label = func(p *listPanelState) string { return s.trUI(orig(p)) }
		}
	}
	th := s.theme
	p := &listPanelState{id: cfg.ID, cfg: cfg, actions: cfg.Actions, detailsLabel: s.trUI("Details")}
	cleanup := func() {
		if cb := p.cfg.OnClose; cb != nil {
			cb()
		}
		p.dlg = nil
		p.filter = nil
		p.sel = nil
		p.detail = nil
		p.detailMD = nil
		p.detailHost = nil
		p.detailScroll = nil
		if p.pollStop != nil {
			p.pollStop()
			p.pollStop = nil
		}
		if p.fitStop != nil {
			p.fitStop()
			p.fitStop = nil
		}
		p.leftTitle = nil
		p.rightTitle = nil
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
	// Fill most of the terminal height so the panel behaves like a two-pane
	// workspace rather than a small popup.
	dlg.Card.Style.Height = core.Percent(88)
	dlg.Body.Style.Direction = core.Row
	dlg.Body.Style.Gap = 1
	dlg.Body.Style.FlexGrow = 1
	dlg.Body.Style.FlexShrink = 1
	dlg.Body.Style.MinHeight = core.Px(8)

	left := core.NewNode(cfg.ID + ".left")
	left.Style.Direction = core.Column
	left.Style.Width = core.Percent(42)
	if cfg.LeftWidth != nil {
		left.Style.Width = *cfg.LeftWidth
	}
	left.Style.MinWidth = core.Px(28)
	left.Style.FlexShrink = 0
	left.Style.Height = core.Percent(100)

	leftTitle := widgets.NewText(cfg.ID+".left.title", widgets.TextOptions{
		Text:  cfg.ListTitle,
		Style: core.Style{Fg: th.Accent, Bold: true},
		Wrap:  textutil.NoWrap, Truncate: true,
	})
	leftTitle.Node.Style.Height = core.Px(1)
	leftTitle.Node.Style.Padding = core.Symmetric(0, 1)
	left.AddChild(leftTitle.Node)
	p.leftTitle = leftTitle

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
	filter.Node.Style.FlexShrink = 0
	left.AddChild(filter.Node)
	if cfg.InitialQuery != "" {
		filter.SetValue(cfg.InitialQuery)
	}

	rowBudget := s.listPanelRowBudget(cfg.FillList)
	sel := widgets.NewSelect(cfg.ID+".list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    rowBudget,
		OnSelect: func(item widgets.SelectItem, index int) {
			p.selectCurrent()
		},
		OnMove: func(int) { p.updateDetail() },
	})
	sel.Node.Focusable = true
	sel.Node.Style.FlexGrow = 1
	sel.Node.Style.FlexShrink = 1
	sel.Node.Style.MinHeight = core.Px(3)
	left.AddChild(sel.Node)
	dlg.Body.AddChild(left)

	right := core.NewNode(cfg.ID + ".right")
	right.Style.Direction = core.Column
	right.Style.FlexGrow = 1
	right.Style.FlexShrink = 1
	right.Style.MinWidth = core.Px(20)
	right.Style.Height = core.Percent(100)

	rightTitle := widgets.NewText(cfg.ID+".right.title", widgets.TextOptions{
		Text:  "Details",
		Style: core.Style{Fg: th.Muted, Bold: true},
		Wrap:  textutil.NoWrap, Truncate: true,
	})
	rightTitle.Node.Style.Height = core.Px(1)
	rightTitle.Node.Style.Padding = core.Symmetric(0, 1)
	right.AddChild(rightTitle.Node)
	p.rightTitle = rightTitle

	detailScroll := widgets.NewScrollBox(cfg.ID+".detail.scroll", widgets.ScrollBoxOptions{
		Background:    core.Style{Bg: th.Panel},
		ShowScrollbar: true,
		Step:          1,
	})
	detailScroll.Node.Style.FlexGrow = 1
	detailScroll.Node.Style.FlexShrink = 1
	detailScroll.Node.Style.MinHeight = core.Px(4)
	detailScroll.Content.Style.Padding = core.Symmetric(1, 1)
	if cfg.DetailBuilder != nil {
		host := core.NewNode(cfg.ID + ".detail.host")
		host.Style.Direction = core.Column
		host.Style.Width = core.Percent(100)
		host.Style.FlexShrink = 0
		detailScroll.Append(host)
		p.detailHost = host
	} else if cfg.DetailMarkdown != nil {
		md := s.newMarkdown(cfg.ID+".detail.md", s.markdownOpts(""))
		md.Node.Style.Width = core.Percent(100)
		detailScroll.Append(md.Node)
		p.detailMD = md
	} else {
		detail := widgets.NewText(cfg.ID+".detail", widgets.TextOptions{
			Style: core.Style{Fg: th.Text},
			Wrap:  textutil.WrapWord,
		})
		detail.Node.Style.Width = core.Percent(100)
		detailScroll.Append(detail.Node)
		p.detail = detail
	}
	right.AddChild(detailScroll.Node)
	p.detailScroll = detailScroll
	dlg.Body.AddChild(right)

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
	origSelKey := sel.Node.KeyFunc
	sel.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if p.cfg.OnKey != nil && p.cfg.OnKey(p, ev) {
			return true
		}
		if origSelKey != nil {
			return origSelKey(n, ev)
		}
		return false
	}

	p.dlg = dlg
	p.filter = filter
	p.sel = sel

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
		switch ev.Key {
		case core.KeyPgUp:
			detailScroll.ScrollBy(-6)
			return true
		case core.KeyPgDn:
			detailScroll.ScrollBy(6)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	p.applyFilter(cfg.InitialQuery, false)
	if cfg.SelectedID != "" {
		p.selectByID(cfg.SelectedID)
	}
	if cfg.FillList {
		// Bounds are only known after the first layout pass, and change on
		// terminal resizes; a light ticker keeps the window matched to the
		// space the pane actually got.
		p.listRows = rowBudget
		p.fitStop = s.app.AddTicker(250*time.Millisecond, func(time.Time) { p.fitListHeight() })
	}
	if cfg.Poll != nil {
		interval := cfg.PollInterval
		if interval <= 0 {
			interval = 2 * time.Second
		}
		p.pollStop = s.app.AddTicker(interval, func(time.Time) {
			if p.cfg.Poll != nil && p.cfg.Poll(p) {
				p.refresh(true)
			}
		})
	}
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

// listPanelRowBudget estimates the rows a filling list can show before the
// first layout pass: the dialog takes 88% of the terminal (see Card.Height),
// minus its border/title/footer, the list title and the filter input. The
// fitListHeight ticker replaces the estimate with the measured height.
func (s *Shell) listPanelRowBudget(fill bool) int {
	if !fill {
		return 18
	}
	_, h := s.app.Size()
	if h <= 0 {
		return 18
	}
	rows := int(float64(h)*0.88) - 7
	if rows < 3 {
		rows = 3
	}
	return rows
}

// fitListHeight re-windows the Select to the rows the pane has room for below
// the filter input, so the list fills the pane however tall the terminal is.
// The Select's own bounds lag behind its content (and may overflow the column
// by a row), so the space is measured from the filter's bottom to the pane's
// bottom edge. It does nothing until the first layout pass and only rebuilds
// when the budget actually changed.
func (p *listPanelState) fitListHeight() {
	if p == nil || p.sel == nil || p.sel.Node == nil || p.filter == nil {
		return
	}
	pane := p.sel.Node.ParentNode
	if pane == nil || pane.Bounds.H <= 0 {
		return
	}
	h := pane.Bounds.Y + pane.Bounds.H - (p.filter.Node.Bounds.Y + p.filter.Node.Bounds.H)
	if h < 3 || h == p.listRows {
		return
	}
	p.listRows = h
	p.sel.SetMaxVisible(h)
}

func (p *listPanelState) applyFilter(query string, keepSel bool) {
	if p == nil || p.sel == nil || p.cfg.Items == nil {
		return
	}
	prev := 0
	prevID := ""
	if keepSel {
		prev = p.sel.SelectedIndex()
		if item, ok := p.sel.SelectedItem(); ok {
			prevID = item.ID
		}
	}
	items := p.cfg.Items(query)
	p.sel.SetItems(items)
	if keepSel {
		if prevID != "" {
			for i := range items {
				if items[i].ID == prevID {
					p.sel.SetSelected(i)
					break
				}
			}
		} else if prev > 0 && prev < len(items) {
			p.sel.SetSelected(prev)
		}
	}
	p.updateDetail()
	if p.hint != nil && p.cfg.Hint != nil {
		n := len(items)
		if p.cfg.Count != nil {
			n = p.cfg.Count(items)
		}
		p.hint.SetText(p.cfg.Hint(n))
	}
	p.syncActions()
}

// selectByID selects the row whose SelectItem.ID matches id. It is used after
// opening a live panel for one specific agent so the detail pane immediately
// shows that agent's stream instead of the first list entry.
func (p *listPanelState) selectByID(id string) bool {
	if p == nil || p.sel == nil || id == "" {
		return false
	}
	for i, item := range p.sel.Items {
		if item.ID != id {
			continue
		}
		if p.sel.SelectedIndex() != i {
			p.sel.SetSelected(i)
		} else {
			p.updateDetail()
		}
		return true
	}
	return false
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
		// An empty label hides the button: an action that does not apply to the
		// selection (Nostr keygen for an adapter that already has a key, S4#9)
		// takes no footer space. No panel relied on the old "·" placeholder.
		visible := label != ""
		if btn.Node.Visible != visible {
			btn.Node.Visible = visible
		}
		if !visible {
			if btn.Label != "" {
				btn.SetLabel("")
			}
			continue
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
	if p == nil || p.sel == nil {
		return
	}
	// A selection move re-evaluates the footer labels too: an action that
	// applies to one selection only (the /connect login / logout of a row
	// that offers them, S5#40 / S5#41) must follow the selection, not wait
	// for the next refresh.
	p.syncActions()
	item, ok := p.sel.SelectedItem()
	if p.rightTitle != nil {
		if ok && strings.TrimSpace(item.Label) != "" {
			p.rightTitle.SetText(strings.TrimSpace(item.Label))
		} else {
			p.rightTitle.SetText(p.detailsLabel)
		}
	}
	if p.detailHost != nil && p.cfg.DetailBuilder != nil {
		p.detailHost.ClearChildren()
		if node := p.cfg.DetailBuilder(p, p.sel.SelectedIndex()); node != nil {
			p.detailHost.AddChild(node)
		}
		if p.detailScroll != nil && !p.preserveDetailScroll {
			p.detailScroll.ScrollToTop()
		}
		return
	}
	if p.detailMD != nil {
		text := ""
		if p.cfg.DetailMarkdown != nil {
			text = p.cfg.DetailMarkdown(p, p.sel.SelectedIndex())
		} else if p.cfg.Detail != nil {
			text = p.cfg.Detail(p, p.sel.SelectedIndex())
		}
		p.detailMD.SetText(text)
		if p.detailScroll != nil && !p.preserveDetailScroll {
			p.detailScroll.ScrollToTop()
		}
		return
	}
	if p.detail == nil {
		return
	}
	text := ""
	if p.cfg.Detail != nil {
		text = p.cfg.Detail(p, p.sel.SelectedIndex())
	}
	p.detail.SetText(text)
	if p.detailScroll != nil && !p.preserveDetailScroll {
		p.detailScroll.ScrollToTop()
	}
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

// refreshLive re-renders a live panel in place: it keeps the selected row and
// the detail scroll offset so streaming deltas do not reset the user's view.
func (p *listPanelState) refreshLive() {
	if p == nil || p.filter == nil {
		return
	}
	p.preserveDetailScroll = true
	defer func() { p.preserveDetailScroll = false }()
	p.applyFilter(p.filter.Value(), true)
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
