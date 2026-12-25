package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// openDropdown pushes d as the top modal layer anchored to anchor. Like the
// other modal surfaces it never stacks on an approval or an open layer.
func (s *Shell) openDropdown(d *widgets.Dropdown, anchor *core.Node) bool {
	if s.approval != nil || s.liveTopLayer() != nil {
		return false
	}
	s.app.ShowDropdown(d, anchor)
	return true
}

// dropdownStyles returns the shared panel and list styles for tui2 dropdowns.
func (s *Shell) dropdownStyles() (panel, border, selected, hover, desc core.Style) {
	th := s.theme
	return core.Style{Bg: th.Surface, Fg: th.Text}, core.Style{Fg: th.Accent},
		core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true}, core.Style{Bg: th.Hover}, core.Style{Fg: th.Muted}
}

// sidebarHistoryCollapsed reports whether the History section renders as a
// single trigger row (true while no filter is active); filtering keeps the
// matching rows inline so they stay visible while typing.
func (s *Shell) sidebarHistoryCollapsed() bool {
	return s.sidebarFilterText == ""
}

// sidebarHistorySessionCount counts the sessions behind the History trigger.
func (s *Shell) sidebarHistorySessionCount() int {
	n := 0
	for _, row := range s.sidebarHistoryAll {
		if !row.IsHeader {
			n++
		}
	}
	return n
}

// decorateHistoryTrigger turns the History header into the dropdown trigger:
// "History ▾" with the session count on the right, hover feedback, and a
// click/Enter handler that opens the anchored session dropdown.
func (s *Shell) decorateHistoryTrigger(header *core.Node, label string) *core.Node {
	th := s.theme
	s.sidebarHistoryTrigger = header
	header.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		bg := th.Panel
		if n.Hovered {
			bg = th.Hover
		}
		ctx.Fill(n.Bounds, core.Style{Bg: bg})
		ctx.Text(n.Bounds.X, n.Bounds.Y, textutil.Truncate(label+" ▾", n.Bounds.W, "…"), core.Style{Fg: th.Accent, Bg: bg, Bold: true}, "")
		count := fmt.Sprintf("%d", s.sidebarHistorySessionCount())
		if cw := textutil.Width(count); n.Bounds.W > cw+2 {
			ctx.Text(n.Bounds.Right()-cw, n.Bounds.Y, count, core.Style{Fg: th.Muted, Bg: bg, Dim: true}, "")
		}
	}
	header.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse {
			return false
		}
		switch ev.Mouse.Action {
		case core.MouseEnter:
			n.Hovered = true
			n.MarkDirty()
			return true
		case core.MouseLeave:
			n.Hovered = false
			n.MarkDirty()
			return true
		case core.MouseClick:
			s.OpenSidebarHistory(n)
			return true
		}
		return false
	}
	header.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyEnter || (ev.Key == core.KeyRune && ev.Rune == ' ') {
			s.OpenSidebarHistory(n)
			return true
		}
		return false
	}
	return header
}

// sidebarHistoryItems flattens the history rows into dropdown items: recency
// headers become dim disabled separators, sessions become selectable rows with
// the sidebar detail as description. The second result is the active session's
// row (0 when it is not in the history).
func (s *Shell) sidebarHistoryItems() ([]widgets.SelectItem, int) {
	items := make([]widgets.SelectItem, 0, len(s.sidebarHistoryAll))
	selected := 0
	for _, row := range s.sidebarHistoryAll {
		if row.IsHeader {
			items = append(items, widgets.SelectItem{Label: row.Header, Disabled: true})
			continue
		}
		sess := row.Session
		label := sess.Title
		if label == "" {
			label = s.trUI("New session")
		}
		if sess.Pinned {
			label = "★ " + label
		}
		if sess.Locked {
			label = sessionLockMarker + " " + label
		}
		if sess.ID == s.activeSess {
			selected = len(items)
		}
		items = append(items, widgets.SelectItem{ID: sess.ID, Label: label, Description: s.sidebarSessionDetail(sess)})
	}
	return items, selected
}

// historyAnchor returns the node the history dropdown anchors to: the
// trigger while it is on screen, else the sidebar filter box (the list then
// opens under the top of the sidebar).
func (s *Shell) historyAnchor() *core.Node {
	if n := s.sidebarHistoryTrigger; n != nil && n.ParentNode != nil {
		return n
	}
	if s.sidebarFilter != nil {
		return s.sidebarFilter.Node
	}
	return nil
}

// OpenSidebarHistory opens the session history as a dropdown anchored to the
// sidebar trigger. Picking a row switches to that session.
func (s *Shell) OpenSidebarHistory(anchor *core.Node) {
	if anchor == nil {
		return
	}
	items, selected := s.sidebarHistoryItems()
	if len(items) == 0 {
		return
	}
	panel, border, sel, hover, desc := s.dropdownStyles()
	d := widgets.NewDropdown(widgets.DropdownOptions{
		ID:            "tui2.sidebar.history.dropdown",
		Items:         items,
		MaxVisible:    10,
		SelectedIndex: selected,
		Style:         panel,
		BorderStyle:   border,
		SelectedStyle: sel,
		HoverStyle:    hover,
		Description:   desc,
		OnSelect: func(item widgets.SelectItem, _ int) {
			if item.ID != "" {
				s.SelectSession(item.ID)
			}
		},
	})
	s.openDropdown(d, anchor)
}

// OpenModelDropdown opens a quick model switcher anchored to the status-bar
// model segment. The last row opens the full picker with its filter input.
func (s *Shell) OpenModelDropdown(anchor *core.Node) {
	if s.running {
		s.toast(s.trUI("Run in progress · esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context · please wait"), s.theme.Warning)
		return
	}
	if len(s.modelOptions) == 0 {
		s.toast("No configured models are available", s.theme.Warning)
		return
	}
	items, selected := s.modelDropdownItems()
	panel, border, sel, hover, desc := s.dropdownStyles()
	d := widgets.NewDropdown(widgets.DropdownOptions{
		ID:            "tui2.status.model.dropdown",
		Items:         items,
		Width:         44,
		MaxVisible:    8,
		Align:         widgets.DropdownAlignRight,
		SelectedIndex: selected,
		Style:         panel,
		BorderStyle:   border,
		SelectedStyle: sel,
		HoverStyle:    hover,
		Description:   desc,
		OnClose:       func() { s.modelDropdown = nil },
		OnSelect: func(item widgets.SelectItem, _ int) {
			if item.ID == "model.picker" {
				s.OpenModelPicker()
				return
			}
			var i int
			if _, err := fmt.Sscanf(item.ID, "model-%d", &i); err != nil || i < 0 || i >= len(s.modelOptions) {
				return
			}
			s.switchModel(s.modelOptions[i])
		},
	})
	if !s.openDropdown(d, anchor) {
		return
	}
	s.modelDropdown = d
}

// modelDropdownItems builds the status-bar dropdown rows from modelOptions:
// one row per option (key-missing rows disabled) plus the "Search models…" entry
// that opens the full picker. selected is the row of the current model.
func (s *Shell) modelDropdownItems() (items []widgets.SelectItem, selected int) {
	items = make([]widgets.SelectItem, 0, len(s.modelOptions)+1)
	selected = 0
	for i, opt := range s.modelOptions {
		cur := s.isCurrentModel(opt)
		if cur {
			selected = len(items)
		}
		items = append(items, widgets.SelectItem{
			ID:          fmt.Sprintf("model-%d", i),
			Label:       opt.Model,
			Description: s.modelOptionDetail(opt, cur),
			Disabled:    opt.KeyMissing,
		})
	}
	items = append(items, widgets.SelectItem{ID: "model.picker", Label: s.trUI("Search models…"), Description: s.trUI("filter · vendors · endpoints")})
	return items, selected
}

// OpenModeDropdown opens the permission-mode switcher (supervised / bypass)
// anchored to the status-bar mode segment.
func (s *Shell) OpenModeDropdown(anchor *core.Node) {
	setter, ok := s.backend.(PermissionModeSetter)
	if !ok {
		s.toast("Permission mode is not switchable in this session", s.theme.Warning)
		return
	}
	info := s.info()
	current := strings.ToLower(strings.TrimSpace(info.Mode))
	if current == "" || current == "auto" {
		current = "supervised"
	}
	items := []widgets.SelectItem{
		{ID: "supervised", Label: "Supervised", Description: s.trUI("confirm risky actions")},
		{ID: "bypass", Label: "Bypass", Description: s.trUI("no prompts")},
	}
	selected := 0
	if current == "bypass" {
		selected = 1
	}
	for i := range items {
		if items[i].ID == current {
			items[i].Description = s.trUI("current") + " · " + items[i].Description
		}
	}
	panel, border, sel, hover, desc := s.dropdownStyles()
	d := widgets.NewDropdown(widgets.DropdownOptions{
		ID:            "tui2.status.mode.dropdown",
		Items:         items,
		Width:         40,
		Align:         widgets.DropdownAlignRight,
		SelectedIndex: selected,
		Style:         panel,
		BorderStyle:   border,
		SelectedStyle: sel,
		HoverStyle:    hover,
		Description:   desc,
		OnSelect: func(item widgets.SelectItem, _ int) {
			mode, err := setter.SetPermissionMode(item.ID)
			if err != nil {
				s.toast(err.Error(), s.theme.Danger)
				return
			}
			s.updateInfo()
			label := strings.ToUpper(strings.TrimSpace(mode))
			if label == "" {
				label = "DEFAULT"
			}
			fg := s.theme.Success
			if strings.EqualFold(mode, "bypass") {
				fg = s.theme.Warning
			}
			s.toast("Permission mode: "+label, fg)
			s.SetStatus("Permission mode: " + label)
		},
	})
	s.openDropdown(d, anchor)
}

// clickableSegment makes a status-bar text segment behave as a dropdown
// trigger: hover feedback plus a click (or Enter) that runs open.
func (s *Shell) clickableSegment(t *widgets.Text, open func(*core.Node)) {
	node := t.Node
	node.AcceptsMouse = true
	base := t.Style.Fg
	node.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse {
			return false
		}
		switch ev.Mouse.Action {
		case core.MouseEnter:
			n.Hovered = true
			t.Style.Fg = s.theme.Accent
			n.MarkDirty()
			return true
		case core.MouseLeave:
			n.Hovered = false
			t.Style.Fg = base
			n.MarkDirty()
			return true
		case core.MouseClick:
			open(n)
			return true
		}
		return false
	}
	node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyEnter || (ev.Key == core.KeyRune && ev.Rune == ' ') {
			open(n)
			return true
		}
		return false
	}
}
