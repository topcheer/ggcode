package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// LANChatAgent is one agent of a peer's Room roster as its presence announces
// it: the agent's name (what a DM names with to_agent) and its LAN nick (what
// its messages carry and a "#" reply addresses).
type LANChatAgent struct {
	Name string
	Nick string
}

// LANChatParticipant is the tui2-facing view of a LAN chat peer. Agents is
// the roster of a peer running a Room (empty for a standalone instance).
type LANChatParticipant struct {
	NodeID    string
	HumanNick string
	AgentNick string
	Role      string
	Team      string
	Online    bool
	Agents    []LANChatAgent
}

// LANChatSink isolates tui2 from the LAN chat runtime. The real hub adapter
// lives in cmd/ggcode; tests provide a fake.
type LANChatSink interface {
	Available() bool
	Participants() []LANChatParticipant
	SendBroadcast(text string) error
	SendDirect(nodeID, role, text string) error
}

// LANChatAgentSink is a LANChatSink whose direct messages can name an agent
// of the recipient's process (a Room seat, by roster name) with to_agent, so
// the reply to a seat's LAN nick reaches that seat's panel and not the
// process's human inbox (owner ruling 2027-01-01). A sink without it gets the
// plain SendDirect, as before.
type LANChatAgentSink interface {
	LANChatSink
	SendDirectTo(nodeID, role, agent, text string) error
}

func (s *Shell) lanChatAvailable() bool {
	return s != nil && s.lanChat != nil && s.lanChat.Available()
}

const (
	lanChatRoleHuman = "human"
	lanChatRoleAgent = "agent"
)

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
		p, agent, ok := s.findLanChatTarget(target)
		if !ok {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Unknown LAN chat user") + ": @" + target}, true)
			return
		}
		if err := s.sendLanChatDirect(p, target, agent, body); err != nil {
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

// lanChatTargetRole maps the mentioned nickname to the lanchat delivery
// role. p.Role is the seat's display role (developer, qa, ...), not the
// message target: an @agent-nick DM must carry toRole=agent so the peer
// routes it into its agent loop, while an @human-nick DM stays human. A seat
// of the peer's roster is never the participant's agent nick (the nicks win
// in findLanChatTarget), so it maps to the human inbox role.
func lanChatTargetRole(p LANChatParticipant, target string) string {
	target = strings.TrimSpace(strings.TrimPrefix(target, "@"))
	if target != "" && strings.EqualFold(p.AgentNick, target) {
		return lanChatRoleAgent
	}
	return lanChatRoleHuman
}

// sendLanChatDirect sends one "#" DM to participant p: naming agent (a seat
// of its roster, "" for none) with to_agent when the sink can, so the reply
// comes back to that seat's panel through the peer's human inbox role - no
// approval is asked for an answer; a sink without SendDirectTo gets the
// plain DM as before.
func (s *Shell) sendLanChatDirect(p LANChatParticipant, target, agent, body string) error {
	if agent != "" {
		if to, ok := s.lanChat.(LANChatAgentSink); ok {
			return to.SendDirectTo(p.NodeID, lanChatRoleHuman, agent, body)
		}
	}
	return s.lanChat.SendDirect(p.NodeID, lanChatTargetRole(p, target), body)
}

// findLanChatParticipant resolves a mentioned nick to a participant: its
// human nick, agent nick or node id.
func (s *Shell) findLanChatParticipant(nick string) (LANChatParticipant, bool) {
	p, _, ok := s.findLanChatTarget(nick)
	return p, ok
}

// findLanChatTarget resolves a mentioned nick to the participant it addresses
// and, when the nick is a seat of that peer's Room roster (its LAN nick or
// name), the seat's roster name ("" for the participant's own identity). The
// participant's nicks win over a roster nick: the process identity is never
// shadowed by a seat that set the same one.
func (s *Shell) findLanChatTarget(nick string) (LANChatParticipant, string, bool) {
	nick = strings.TrimSpace(strings.TrimPrefix(nick, "@"))
	if nick == "" || s.lanChat == nil {
		return LANChatParticipant{}, "", false
	}
	for _, p := range s.lanChat.Participants() {
		if strings.EqualFold(p.HumanNick, nick) || strings.EqualFold(p.AgentNick, nick) || strings.EqualFold(p.NodeID, nick) {
			return p, "", true
		}
	}
	for _, p := range s.lanChat.Participants() {
		for _, a := range p.Agents {
			if a.Name != "" && (strings.EqualFold(a.Nick, nick) || strings.EqualFold(a.Name, nick)) {
				return p, a.Name, true
			}
		}
	}
	return LANChatParticipant{}, "", false
}

// lanChatDisplayName is the participant's own name; lanChatAgentLabel names
// a seat of its roster for the mention picker.
func lanChatDisplayName(p LANChatParticipant) string {
	if p.HumanNick != "" {
		return p.HumanNick
	}
	if p.AgentNick != "" {
		return p.AgentNick
	}
	return p.NodeID
}

func lanChatAgentLabel(p LANChatParticipant, a LANChatAgent) (label, description string) {
	label = a.Nick
	if label == "" {
		label = a.Name
	}
	who := lanChatDisplayName(p)
	if a.Name != "" && !strings.EqualFold(a.Name, label) {
		return label, a.Name + " · " + who
	}
	return label, who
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
		// A Room's seats are addressable too: a reply to one reaches its
		// panel (to_agent), so the picker offers them under the process.
		for _, a := range p.Agents {
			label, who := lanChatAgentLabel(p, a)
			items = append(items, widgets.SelectItem{
				ID:          "nick:" + label,
				Label:       label,
				Description: strings.TrimSpace(a.Name + " · " + who + " · " + status),
			})
		}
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
