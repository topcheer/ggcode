package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/keymap"
	"github.com/topcheer/go-opentui/widgets"
)

// applyKeybindingOverrides rebinds actions configured in Options.Keybindings.
// Overrides replace the default key: the old key is bound to a no-op so it no
// longer triggers the action. Conflicting overrides are skipped and recorded
// as warnings instead of clobbering another shortcut.
func (s *Shell) applyKeybindingOverrides(km *keymap.Registry, defaults map[string]string) {
	overrides := s.opts.Keybindings
	if len(overrides) == 0 {
		return
	}
	final := make(map[string]string, len(defaults))
	owner := make(map[string]string, len(defaults))
	for action, key := range defaults {
		final[action] = key
		owner[strings.ToLower(key)] = action
	}

	for _, action := range s.keybindingOrder {
		raw, ok := overrides[action]
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(raw))
		if key == "" {
			continue
		}
		if strings.ContainsAny(key, " \t\n") {
			s.keybindingWarnings = append(s.keybindingWarnings, action+": invalid key "+raw)
			continue
		}
		old := strings.ToLower(defaults[action])
		if key == old {
			continue
		}
		if other, used := owner[key]; used && other != action {
			s.keybindingWarnings = append(s.keybindingWarnings, action+": "+key+" already bound to "+other)
			continue
		}
		delete(owner, old)
		final[action] = key
		owner[key] = action
	}

	km.On("keybinding.noop", func() {})
	finalByKey := make(map[string]string, len(final))
	for action, key := range final {
		finalByKey[strings.ToLower(key)] = action
	}
	for _, action := range s.keybindingOrder {
		old := defaults[action]
		if ownerAction, ok := finalByKey[strings.ToLower(old)]; ok {
			km.Bind(old, ownerAction)
		} else {
			km.Bind(old, "keybinding.noop")
		}
	}
	for action, key := range final {
		km.Bind(key, action)
		s.keyBindings[action] = key
	}
}

// OpenKeybindings opens a searchable shortcut reference. Selecting an entry
// copies its key so it can be pasted into config ui.keybindings.
func (s *Shell) OpenKeybindings() {
	if s.liveTopLayer() != nil || s.approval != nil {
		return
	}
	s.openListPanel(listPanelConfig{
		ID:          "keys.panel",
		Title:       "Keybindings",
		ListTitle:   "Shortcuts",
		Placeholder: "Filter shortcuts…",
		Width:       88,
		Items: func(query string) []widgets.SelectItem {
			query = strings.ToLower(strings.TrimSpace(query))
			items := make([]widgets.SelectItem, 0, len(s.keybindingOrder))
			for _, action := range s.keybindingOrder {
				key := s.keyBindings[action]
				desc := s.keybindingDescriptions[action]
				hay := strings.ToLower(action + " " + key + " " + desc)
				if query != "" && !strings.Contains(hay, query) {
					continue
				}
				items = append(items, widgets.SelectItem{
					ID:          action,
					Label:       key,
					Description: s.trUI(desc),
					Data:        key,
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, index int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			lines := []string{
				s.trUI("action") + ": " + item.ID,
				s.trUI("key") + ": " + s.keyBindings[item.ID],
				s.trUI("description") + ": " + s.trUI(s.keybindingDescriptions[item.ID]),
			}
			if len(s.keybindingWarnings) > 0 {
				lines = append(lines, "", s.trUI("warnings")+":\n"+strings.Join(s.keybindingWarnings, "\n"))
			}
			return strings.Join(lines, "\n")
		},
		Hint: func(n int) string {
			return fmt.Sprintf("%d %s · %s · %s", n, s.trUI("shortcuts"), s.trUI("enter copy key"), s.trUI("esc close"))
		},
		OnSelect: func(_ *listPanelState, item widgets.SelectItem, index int) {
			s.copyKeybinding(item)
		},
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return "Copy key" },
				OnClick: func(pl *listPanelState) { s.copyKeybindingItem(pl) },
			},
		},
	})
}

func (s *Shell) copyKeybindingItem(pl *listPanelState) {
	item, ok := pl.selected()
	if !ok {
		return
	}
	s.copyKeybinding(item)
}

func (s *Shell) copyKeybinding(item widgets.SelectItem) {
	key, ok := item.Data.(string)
	if !ok || key == "" {
		return
	}
	if s.app.CopyText(key) {
		s.toast(s.trUI("Shortcut copied")+": "+key, s.theme.Success)
	}
}

// shortcutHint returns the effective shortcut for a palette/action id.
func (s *Shell) shortcutHint(id string) string {
	if key := strings.TrimSpace(s.keyBindings[id]); key != "" {
		return key
	}
	return paletteShortcutHints[id]
}
