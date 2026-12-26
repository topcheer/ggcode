package main

import (
	"fmt"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// The LAN chat rows the legacy chat buffer still shows (internal/tui/lanchat_panel.go
// at 850ae9aea) as templates plus their args: the delivery receipts. The shell
// translates the template (zh) and fills it (tui2 InboundLANChatEventf), so
// the receipt rows are not English-only (#6219 review); the English text
// stays byte-identical to the legacy wording. The presence rows the legacy
// buffer also carried ("X is online (from host)", "X went offline", "X is now
// known as Y") are gone: the startup burst and the seats' flapping drowned
// the conversation (owner decision, 2026-12-26) - the roster in /lanchat and
// the status bar's peer count show who is on the LAN.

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
