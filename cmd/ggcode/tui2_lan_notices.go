package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// The LAN chat rows the legacy chat buffer showed (internal/tui/lanchat_panel.go
// at 850ae9aea) as templates plus their args. The shell translates the
// template (zh) and fills it (tui2 InboundLANChatEventf), so the receipt and
// presence rows are not English-only while the DM row was translated already
// (#6219 review); the English text stays byte-identical to the legacy wording.
const (
	lanChatOnlineTemplate  = "[LAN Chat] %s is online (from %s)%s"
	lanChatOfflineTemplate = "[LAN Chat] %s went offline"
	lanChatRenameTemplate  = "[LAN Chat] %s is now known as %s"
)

// lanChatOnlineEvent is the "peer came online" notice: the args are the nick,
// the endpoint without its scheme and the workspace / languages suffix (""
// when the presence carries neither).
func lanChatOnlineEvent(p lanchat.Participant) (string, []any) {
	nick := lanChatDisplay(p.HumanNick)
	if nick == "" {
		nick = "(unknown)"
	}
	ep := lanChatDisplay(p.Endpoint)
	ep = strings.TrimPrefix(strings.TrimPrefix(ep, "https://"), "http://")
	wsInfo := ""
	if pn := lanChatDisplay(p.ProjectName); pn != "" {
		wsInfo = " · " + pn
	} else if ws := lanChatDisplay(p.Workspace); ws != "" {
		if parts := strings.Split(ws, "/"); len(parts) > 0 {
			wsInfo = " · " + parts[len(parts)-1]
		}
	}
	if len(p.Languages) > 0 {
		clean := make([]string, 0, len(p.Languages))
		for _, l := range p.Languages {
			if c := lanChatDisplay(l); c != "" {
				clean = append(clean, c)
			}
		}
		if len(clean) > 0 {
			wsInfo += fmt.Sprintf(" [%s]", strings.Join(clean, ","))
		}
	}
	return lanChatOnlineTemplate, []any{nick, ep, wsInfo}
}

// lanChatOfflineEvent is the "peer went offline" notice: the nick,
// "(unknown)" when the presence carries none.
func lanChatOfflineEvent(humanNick string) (string, []any) {
	nick := lanChatDisplay(humanNick)
	if nick == "" {
		nick = "(unknown)"
	}
	return lanChatOfflineTemplate, []any{nick}
}

// lanChatRenameEvent is the rename notice; "" for a no-op change (#5625: the
// hub does not filter them, "alice is now alice" is noise, legacy parity).
func lanChatRenameEvent(oldNick, newNick string) (string, []any) {
	if lanChatDisplay(oldNick) == lanChatDisplay(newNick) {
		return "", nil
	}
	old := lanChatDisplay(oldNick)
	if old == "" {
		old = "(unknown)"
	}
	nick := lanChatDisplay(newNick)
	if nick == "" {
		nick = "(unknown)"
	}
	return lanChatRenameTemplate, []any{old, nick}
}

// lanChatReceiptEvent is a delivery receipt as a template plus its args, the
// way the legacy chat buffer showed it; "" for receipts that are not shown
// (agents' receipts, unknown statuses). The message id is cut to 8 runes and
// the sender is the nick or else the node id (cut too); the rejected row
// spells "(no reason given)" as its own template so it translates too.
func lanChatReceiptEvent(r lanchat.Receipt) (string, []any) {
	if r.FromRole == lanchat.RoleAgent {
		return "", nil
	}
	id := r.MessageID
	if utf8.RuneCountInString(id) > 8 {
		id = string([]rune(id)[:8])
	}
	from := lanChatDisplay(r.FromNick)
	if from == "" {
		from = lanChatDisplay(r.FromNodeID)
		if utf8.RuneCountInString(from) > 8 {
			from = string([]rune(from)[:8])
		}
	}
	suffix, args := "%s", []any{id}
	if from != "" {
		suffix, args = "%s from %s", []any{id, from}
	}
	switch r.Status {
	case lanchat.StatusDelivered:
		return "  [delivered] " + suffix, args
	case lanchat.StatusPending:
		return "  [pending approval] " + suffix, args
	case lanchat.StatusApproved:
		return "  [approved] " + suffix, args
	case lanchat.StatusProcessing:
		return "  [agent running] " + suffix, args
	case lanchat.StatusCompleted:
		return "  [completed] " + suffix, args
	case lanchat.StatusRejected:
		if reason := lanChatDisplay(r.Reason); reason != "" {
			return "  [rejected] " + suffix + ": %s", append(args, reason)
		}
		return "  [rejected] " + suffix + ": (no reason given)", args
	}
	return "", nil
}

// lanChatReceiptLine is the receipt's English row (the template filled), for
// callers that want the text rather than the translating intake.
func lanChatReceiptLine(r lanchat.Receipt) string {
	tmpl, args := lanChatReceiptEvent(r)
	if tmpl == "" {
		return ""
	}
	return fmt.Sprintf(tmpl, args...)
}
