package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// /inbox: the unified pending-items panel (tui2-retirement U2). Items come
// from the inbox store sorted by priority then time, with a group header per
// kind; the dialog title names the top-priority kind so "approval" is the
// first thing the user reads. Enter opens the item's surface (the LAN
// approval dialog, the reply prefill, the cron or agents panel, the digest
// row), m / r toggles read, esc closes. Results and reports resolve when
// viewed - that is their producer's end; everything else is resolved by its
// producer (dialog answered, message replied to).
func (s *Shell) OpenInbox() {
	if s.inboxPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	lastRev := uint64(0)
	s.inboxPanel = s.openListPanel(listPanelConfig{
		ID:          "inbox.panel",
		Title:       s.inboxPanelTitle(),
		Placeholder: "Filter by kind, title or detail…",
		Width:       92,
		FillList:    true,
		Items:       func(q string) []widgets.SelectItem { return s.inboxPanelItems(q) },
		Detail:      func(pl *listPanelState, _ int) string { return s.inboxPanelDetail(pl) },
		// The footer counts pending items, not rows: the kind headers and the
		// "nothing pending" placeholder are not items (N7).
		Count: inboxPendingCount,
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("nothing pending · esc close")
			}
			return fmt.Sprintf("%d %s · %s · %s · %s · %s", n, s.trUI("pending"), s.trUI("enter open"), s.trUI("tab list"), s.trUI("m mark read"), s.trUI("esc close"))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.inboxPanelOpen(pl, item.ID)
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			s.noteActivity()
			if ev.Key == core.KeyRune && ev.Mods == 0 && s.app.Focused() != pl.filter.Node {
				switch ev.Rune {
				case 'm', 'M', 'r', 'R':
					if item, ok := pl.selected(); ok {
						s.inboxPanelToggleRead(item.ID)
					}
					return true
				}
			}
			return false
		},
		// Live: an item added or resolved while the panel is open (a LAN
		// message, an approval landing) refreshes the list and the title.
		Poll: func(pl *listPanelState) bool {
			rev := s.inbox.Revision()
			if rev == lastRev {
				return false
			}
			lastRev = rev
			if pl.dlg != nil {
				pl.dlg.SetTitle(s.inboxPanelTitle())
			}
			return true
		},
		PollInterval: time.Second,
		OnClose:      func() { s.inboxPanel = nil },
	})
}

// inboxPanelTitle names the panel after its top-priority kind.
func (s *Shell) inboxPanelTitle() string {
	items := s.inbox.List()
	if len(items) == 0 {
		return s.trUI("Inbox")
	}
	return fmt.Sprintf(s.trUI("Inbox · %s first"), s.trUI(items[0].Kind.String()))
}

// inboxPanelGroupPrefix marks the non-selectable kind headers.
const inboxPanelGroupPrefix = "kind:"

// inboxPendingCount is the /inbox footer's Count: the enabled rows that are
// real items. Kind headers (disabled, id under inboxPanelGroupPrefix) and the
// "empty" placeholder are disabled too and never count as pending.
func inboxPendingCount(items []widgets.SelectItem) int {
	n := 0
	for _, it := range items {
		if it.Disabled || strings.HasPrefix(it.ID, inboxPanelGroupPrefix) || it.ID == "empty" {
			continue
		}
		n++
	}
	return n
}

// inboxPanelItems filters the store's items and lays them out as a group per
// kind (header rows are disabled, so the Select never lands on them).
func (s *Shell) inboxPanelItems(q string) []widgets.SelectItem {
	q = strings.ToLower(strings.TrimSpace(q))
	items := s.inbox.List()
	counts := map[InboxKind]int{}
	filtered := make([]InboxItem, 0, len(items))
	for _, item := range items {
		if q != "" && !strings.Contains(strings.ToLower(item.Kind.String()+" "+item.Title+" "+item.Detail), q) {
			continue
		}
		filtered = append(filtered, item)
		counts[item.Kind]++
	}
	out := make([]widgets.SelectItem, 0, len(filtered)+len(inboxKindNames))
	lastKind := InboxKind(-1)
	for _, item := range filtered {
		if item.Kind != lastKind {
			lastKind = item.Kind
			out = append(out, widgets.SelectItem{
				ID:       inboxPanelGroupPrefix + item.Kind.String(),
				Label:    fmt.Sprintf("── %s (%d) ──", s.trUI(item.Kind.String()), counts[item.Kind]),
				Disabled: true,
			})
		}
		mark := "\u25cf"
		if item.Read {
			mark = "\u25cb"
		}
		out = append(out, widgets.SelectItem{
			ID:          item.ID,
			Label:       mark + " " + item.Title,
			Description: compactOneLine(item.Detail, 120),
		})
	}
	if len(out) == 0 {
		out = append(out, widgets.SelectItem{ID: "empty", Label: s.trUI("nothing pending"), Disabled: true})
	}
	return out
}

func (s *Shell) inboxPanelDetail(pl *listPanelState) string {
	item, ok := pl.selected()
	if !ok || strings.HasPrefix(item.ID, inboxPanelGroupPrefix) || item.ID == "empty" {
		return ""
	}
	it, ok := s.inbox.Get(item.ID)
	if !ok {
		return ""
	}
	state := s.trUI("unread")
	if it.Read {
		state = s.trUI("read")
	}
	lines := []string{
		it.Title,
		"",
		s.trUI("kind") + ": " + s.trUI(it.Kind.String()) + " \u00b7 " + s.trUI("time") + ": " + it.At.Local().Format("01-02 15:04:05") + " \u00b7 " + state,
	}
	if it.Detail != "" {
		lines = append(lines, "", it.Detail)
	}
	lines = append(lines, "")
	switch {
	case it.Open == nil:
		lines = append(lines, s.trUI("On screen as a dialog \u00b7 m mark read \u00b7 esc close"))
	case it.Kind == InboxCronResult || it.Kind == InboxSubagentDone || it.Kind == InboxLeaderReport:
		lines = append(lines, s.trUI("enter opens it and clears the item \u00b7 m mark read \u00b7 esc close"))
	default:
		lines = append(lines, s.trUI("enter opens it \u00b7 m mark read \u00b7 esc close"))
	}
	return strings.Join(lines, "\n")
}

// inboxPanelOpen is enter on a row: resolve a result/report (viewing is
// their end), then open the surface - after closing the panel,
// as the inspector does, so the target panel's top-layer guard passes.
func (s *Shell) inboxPanelOpen(pl *listPanelState, id string) {
	if pl == nil || strings.HasPrefix(id, inboxPanelGroupPrefix) || id == "empty" {
		return
	}
	item, ok := s.inbox.Get(id)
	if !ok {
		return
	}
	switch item.Kind {
	case InboxCronResult, InboxSubagentDone, InboxLeaderReport:
		s.inboxResolveNow(id)
	}
	open := item.Open
	if open == nil {
		return
	}
	pl.close()
	s.ui(func() { open() })
}

// inboxPanelToggleRead flips the selected item's read flag (the badge follows).
func (s *Shell) inboxPanelToggleRead(id string) {
	if strings.HasPrefix(id, inboxPanelGroupPrefix) || id == "empty" {
		return
	}
	item, ok := s.inbox.Get(id)
	if !ok {
		return
	}
	s.inboxMarkReadNow(id, !item.Read)
}
