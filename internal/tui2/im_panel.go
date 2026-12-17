package tui2

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

func (s *Shell) imStatusSummary(info IMAdapterInfo) string {
	state := s.trUI("disabled")
	if info.Enabled {
		switch {
		case info.Disabled:
			state = s.trUI("disabled")
		case info.Muted:
			state = s.trUI("muted")
		case info.Healthy && info.Bound:
			state = s.trUI("connected")
		case info.Healthy:
			state = s.trUI("healthy")
		case info.Bound:
			state = s.trUI("bound")
		case strings.TrimSpace(info.Status) != "":
			state = info.Status
		default:
			state = s.trUI("configured")
		}
	}
	parts := []string{state}
	if info.Platform != "" {
		parts = append(parts, info.Platform)
	}
	if info.Bound && info.ChannelID != "" {
		parts = append(parts, s.trUI("channel")+" "+compactOneLine(info.ChannelID, 28))
	}
	return strings.Join(parts, " \u00b7 ")
}

func (s *Shell) imSelectItem(info IMAdapterInfo) widgets.SelectItem {
	icon := "\u25cb"
	if info.Enabled && info.Healthy && !info.Disabled && !info.Muted {
		icon = "\u25cf"
	} else if info.Enabled && !info.Disabled {
		icon = "\u25cc"
	}
	if info.Muted {
		icon = "\u2298"
	}
	label := icon + " " + info.Name
	desc := s.imStatusSummary(info)
	if info.Error != "" {
		desc += " \u00b7 " + compactOneLine(info.Error, 56)
	}
	return widgets.SelectItem{ID: info.Name, Label: label, Description: desc}
}

// OpenIM opens the IM adapters panel.
func (s *Shell) OpenIM() {
	if s.imPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.IMProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "IM is unavailable in this session."}, true)
		s.SetStatus("IM unavailable")
		return
	}
	s.imInfos = s.opts.IMProvider()
	p := s.openListPanel(listPanelConfig{
		ID:          "im.panel",
		Title:       "IM adapters",
		Placeholder: "Filter IM adapters\u2026",
		Width:       82,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.imInfos))
			for _, info := range s.imInfos {
				hay := strings.ToLower(info.Name + " " + info.Platform + " " + info.Status + " " + info.ChannelID)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				items = append(items, s.imSelectItem(info))
			}
			return items
		},
		Detail: func(p *listPanelState, idx int) string {
			item, ok := p.sel.SelectedItem()
			if !ok {
				return ""
			}
			for _, info := range s.imInfos {
				if info.Name != item.ID {
					continue
				}
				lines := []string{s.trUI("adapter") + ": " + info.Name + " \u00b7 " + s.imStatusSummary(info)}
				if info.ChannelID != "" {
					lines = append(lines, s.trUI("channel")+": "+info.ChannelID)
				}
				if info.Error != "" {
					lines = append(lines, s.trUI("error")+": "+compactOneLine(info.Error, 140))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		DetailMarkdown: func(p *listPanelState, idx int) string {
			item, ok := p.sel.SelectedItem()
			if !ok {
				return ""
			}
			if info := s.imInfoByName(item.ID); info != nil {
				return s.imDetailMarkdown(*info)
			}
			return ""
		},
		Hint: func(n int) string {
			if len(s.imInfos) == 0 {
				return s.trUI("no IM adapters configured") + " \u00b7 " + s.trUI("add one in config im.adapters") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %s \u00b7 %s \u00b7 %s", n, len(s.imInfos), s.trUI("adapters"), s.trUI("enter mute/unmute"), s.trUI("ctrl+d enable/disable"), s.trUI("esc close"))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.imPanelAction("mute", item.ID)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key == core.KeyRune && ev.Mods == 0 && s.app.Focused() != pl.filter.Node {
				switch ev.Rune {
				case 'n', 'N':
					s.OpenIMPlatformPicker()
					return true
				case 'e', 'E':
					if item, ok := pl.selected(); ok {
						s.OpenIMForm(item.ID)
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
			case 'm', 'M':
				s.imPanelAction("mute", item.ID)
				return true
			case 'd', 'D':
				s.imPanelAction("toggle", item.ID)
				return true
			}
			return false
		},
		Poll: func(pl *listPanelState) bool {
			if s.opts.IMProvider == nil {
				return false
			}
			next := s.opts.IMProvider()
			if reflect.DeepEqual(next, s.imInfos) {
				return false
			}
			s.imInfos = next
			return true
		},
		PollInterval: 4 * time.Second,
		OnClose:      func() { s.imPanel = nil },
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return "New adapter" },
				OnClick: func(*listPanelState) { s.OpenIMPlatformPicker() },
			},
			{
				Label: func(*listPanelState) string { return "Edit" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.OpenIMForm(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Delete" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.deleteIMAdapter(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Show QR" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.showIMQR(item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Bind workspace" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("bind", item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Unbind" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("unbind", item.ID)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Clear channel" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("clear", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if info := s.imInfoByName(item.ID); info != nil && info.Muted {
							return "Unmute"
						}
					}
					return "Mute"
				},
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("mute", item.ID)
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok {
						if info := s.imInfoByName(item.ID); info != nil && info.Enabled {
							return "Disable"
						}
					}
					return "Enable"
				},
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.imPanelAction("toggle", item.ID)
					}
				},
			},
		},
	})
	s.imPanel = p
}

func (s *Shell) imInfoByName(name string) *IMAdapterInfo {
	for i := range s.imInfos {
		if s.imInfos[i].Name == name {
			return &s.imInfos[i]
		}
	}
	return nil
}

func (s *Shell) showIMQR(name string) {
	if s.opts.OnIMQR == nil {
		s.toast("IM pairing QR is unavailable", s.theme.Warning)
		return
	}
	qr, uri, err := s.opts.OnIMQR(name)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "IM pairing QR failed: " + err.Error()}, true)
		s.toast("IM pairing QR failed", s.theme.Danger)
		return
	}
	text := "IM pairing · " + name
	if uri != "" {
		text += "\nContact: " + uri
	}
	if qr != "" {
		text += "\n\n" + qr
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true)
	s.SetStatus("IM pairing QR: " + name)
}

func (s *Shell) imPanelAction(action, name string) {
	if s.imPanel == nil || name == "" {
		return
	}
	if s.opts.OnIMAction == nil {
		s.toast("IM actions are unavailable", s.theme.Warning)
		return
	}
	if s.running {
		s.toast("Run in progress \u00b7 IM actions are read-only while running", s.theme.Warning)
		return
	}
	if err := s.opts.OnIMAction(action, name); err != nil {
		s.toast("IM "+action+" failed: "+err.Error(), s.theme.Danger)
		return
	}
	if s.opts.IMProvider != nil {
		s.imInfos = s.opts.IMProvider()
	}
	switch action {
	case "bind", "unbind", "clear":
		s.SetStatus("IM: " + action + " " + name)
		if s.imPanel != nil {
			s.imPanel.refresh(true)
		}
	case "toggle":
		if info := s.imInfoByName(name); info != nil && info.Enabled {
			s.toast("Enabled "+name, s.theme.Success)
		} else {
			s.toast("Disabled "+name, s.theme.Warning)
		}
	case "mute":
		if info := s.imInfoByName(name); info != nil && info.Muted {
			s.toast("Muted "+name, s.theme.Warning)
		} else {
			s.toast("Unmuted "+name, s.theme.Success)
		}
	}
	s.SetStatus("IM: " + action + " " + name)
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}

// IMInfoSnapshot returns the currently loaded IM adapter infos (used in tests).
func (s *Shell) IMInfoSnapshot() []IMAdapterInfo { return append([]IMAdapterInfo(nil), s.imInfos...) }

func (s *Shell) deleteIMAdapter(name string) {
	if s.opts.OnIMDelete == nil {
		s.toast("IM deletion is unavailable", s.theme.Warning)
		return
	}
	if err := s.opts.OnIMDelete(name); err != nil {
		s.toast("IM delete failed: "+err.Error(), s.theme.Danger)
		return
	}
	if s.opts.IMProvider != nil {
		s.imInfos = s.opts.IMProvider()
	}
	s.toast("Deleted IM adapter "+name, s.theme.Success)
	s.SetStatus("IM adapter deleted")
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
}
