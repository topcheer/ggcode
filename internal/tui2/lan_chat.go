package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// LANChatParticipant is the tui2-facing view of a LAN chat peer.
type LANChatParticipant struct {
	NodeID    string
	HumanNick string
	AgentNick string
	Role      string
	Team      string
	Online    bool
}

// LANChatSink isolates tui2 from the LAN chat runtime. The real hub adapter
// lives in cmd/ggcode; tests provide a fake.
type LANChatSink interface {
	Available() bool
	Participants() []LANChatParticipant
	SendBroadcast(text string) error
	SendDirect(nodeID, role, text string) error
}

func (s *Shell) lanChatAvailable() bool {
	return s != nil && s.lanChat != nil && s.lanChat.Available()
}

func (s *Shell) submitChatMessage(text string) {
	if s == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if !s.lanChatAvailable() {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("LAN chat is unavailable in this session.")}, true)
		return
	}
	target, body := splitLanChatTarget(text)
	if target != "" {
		p, ok := s.findLanChatParticipant(target)
		if !ok {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Unknown LAN chat user") + ": @" + target}, true)
			return
		}
		if err := s.lanChat.SendDirect(p.NodeID, p.Role, body); err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "LAN chat send failed: " + err.Error()}, true)
			return
		}
		s.appendEntry(&Entry{Kind: EntryChat, Text: body, ChatKind: "dm", ChatTarget: lanChatDisplayName(p)}, true)
	} else {
		if err := s.lanChat.SendBroadcast(text); err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "LAN chat send failed: " + err.Error()}, true)
			return
		}
		s.appendEntry(&Entry{Kind: EntryChat, Text: text, ChatKind: "broadcast"}, true)
	}
	s.composer.Clear()
	s.recordHistory("# " + text)
}

func splitLanChatTarget(text string) (target, body string) {
	if !strings.HasPrefix(text, "@") {
		return "", strings.TrimSpace(text)
	}
	rest := strings.TrimPrefix(text, "@")
	fields := strings.SplitN(rest, " ", 2)
	target = strings.TrimSpace(fields[0])
	if len(fields) == 2 {
		body = strings.TrimSpace(fields[1])
	}
	return target, body
}

func (s *Shell) findLanChatParticipant(nick string) (LANChatParticipant, bool) {
	nick = strings.TrimSpace(strings.TrimPrefix(nick, "@"))
	if nick == "" || s.lanChat == nil {
		return LANChatParticipant{}, false
	}
	for _, p := range s.lanChat.Participants() {
		if strings.EqualFold(p.HumanNick, nick) || strings.EqualFold(p.AgentNick, nick) || strings.EqualFold(p.NodeID, nick) {
			return p, true
		}
	}
	return LANChatParticipant{}, false
}

func lanChatDisplayName(p LANChatParticipant) string {
	if p.HumanNick != "" {
		return p.HumanNick
	}
	if p.AgentNick != "" {
		return p.AgentNick
	}
	return p.NodeID
}

func (s *Shell) openLanChatMentionPicker() {
	if s == nil {
		return
	}
	if !s.lanChatAvailable() {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("LAN chat is unavailable in this session.")}, true)
		return
	}
	items := make([]widgets.SelectItem, 0)
	for _, p := range s.lanChat.Participants() {
		name := lanChatDisplayName(p)
		if name == "" {
			continue
		}
		status := "offline"
		if p.Online {
			status = "online"
		}
		items = append(items, widgets.SelectItem{
			ID:          "nick:" + name,
			Label:       name,
			Description: strings.TrimSpace(p.Role + " · " + status),
		})
	}
	s.lanChatMentionPanel = s.openListPanel(listPanelConfig{
		ID:          "lanchat.mention.panel",
		Title:       "LAN chat · pick a person",
		Placeholder: "Filter people…",
		Width:       64,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			if q == "" {
				return items
			}
			var out []widgets.SelectItem
			for _, item := range items {
				if strings.Contains(strings.ToLower(item.Label), q) {
					out = append(out, item)
				}
			}
			return out
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			nick := strings.TrimPrefix(item.ID, "nick:")
			cur := strings.TrimSpace(s.composer.Value())
			if cur == "" {
				s.composer.SetValue("@" + nick + " ")
			} else {
				s.composer.SetValue(strings.TrimRight(cur, " \n") + " @" + nick + " ")
			}
			s.composer.Node.MarkDirty()
			s.app.Focus(s.composer.Node)
			pl.close()
			s.toast("Picked @"+nick, s.theme.Success)
		},
		OnClose: func() {
			s.lanChatMentionPanel = nil
			if s.composer != nil {
				s.app.Focus(s.composer.Node)
			}
		},
	})
}
