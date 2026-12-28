package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// inboxFooter reads the /inbox panel's footer hint on the UI goroutine. It
// counts pending items, never the kind headers or the placeholder row (N7).
func inboxFooter(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string {
		if sh.inboxPanel == nil || sh.inboxPanel.hint == nil {
			return ""
		}
		return sh.inboxPanel.hint.Value
	})
}

// /inbox through the real shell: the panel lists by priority with a group
// header per kind and the top kind in its title; m (with the list focused)
// marks the selected item read; enter opens the item's surface - the LAN
// reply prefill, the cron panel - and clears result items; esc closes.
func TestInboxPanelListsByPriorityAndOpensSurfaces(t *testing.T) {
	inbox := &fakeLANInbox{}
	jobs := []CronInfo{{ID: "oneshot-9", Prompt: "re-check", Recurring: false}}
	sh, app, sim := newInboxShell(t, func(o *Options, _ *fakeBackend) {
		o.LANChat = inbox
		o.CronProvider = func() []CronInfo { return jobs }
	})
	// Two pending items: a one-shot cron that finished while away, and an
	// unread LAN message (the higher-priority kind).
	uiEval(t, app, func() bool { sh.lastActivityAt = time.Now().Add(-10 * time.Minute); return true })
	sh.SubmitCronJob("re-check", false, CronTurnInfo{JobID: "oneshot-9", OneShot: true})
	waitForUI(t, app, "cron run finished", func() bool { return !sh.Running() })
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "is CI green?"})
	waitForUI(t, app, "two pending", func() bool { return sh.inbox.Len() == 2 })
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "2 pending (lan_dm)") {
		t.Fatalf("badge = %q, want the LAN count with the top kind", got)
	}
	// Rendered on the status bar (the header bar is no longer in the layout).
	waitText(t, app, sim, "2 pending (lan_dm)")

	typeAndEnter(sim, "/inbox")
	screen := waitText(t, app, sim, "Inbox · lan_dm first")
	for _, want := range []string{"── lan_dm (1) ──", "is CI green?", "── cron_result (1) ──", "Cron job oneshot-9 finished"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("panel missing %q:\n%s", want, screen)
		}
	}
	// The LAN row comes first: the list is priority sorted.
	if strings.Index(screen, "is CI green?") > strings.Index(screen, "Cron job oneshot-9 finished") {
		t.Fatalf("the LAN message must list before the cron result:\n%s", screen)
	}
	// The footer counts pending items, not rows: two items in two kinds are
	// "2 pending", not four (two items + two kind headers).
	if got := inboxFooter(t, app, sh); got != "2 pending · enter open · tab list · m mark read · esc close" {
		t.Fatalf("footer after open = %q, want the item count without the kind headers", got)
	}

	// m (list focused) marks the selected LAN item read: the badge drops to
	// the cron result and keeps it pending.
	uiEval(t, app, func() bool { app.Focus(sh.inboxPanel.sel.Node); return true })
	sim.InjectKey(tcell.KeyRune, 'm', 0)
	waitForUI(t, app, "lan item read", func() bool {
		it, ok := sh.inbox.Get("lan_dm:node-alice:1")
		return ok && it.Read
	})
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "1 pending (cron_result)") {
		t.Fatalf("badge after mark-read = %q", got)
	}

	// Enter on the LAN item: the panel closes, the reply is prefilled to that
	// sender, the item is resolved (replied) and the LAN counter with it.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.inboxPanel == nil })
	if got := uiEval(t, app, func() string { return sh.composer.Value() }); got != "@alice " {
		t.Fatalf("composer = %q, want the reply prefill", got)
	}
	if inboxHas(t, app, sh, "lan_dm:node-alice:1") || sh.lanChatUnread != 0 {
		t.Fatal("the replied LAN message must be resolved with the counter")
	}

	// Reopen: the cron result leads now; enter opens the cron panel and
	// clears the item (viewed = resolved for results). The composer holds the
	// reply prefill, so clear it before typing the command.
	uiEval(t, app, func() bool { sh.composer.SetValue(""); return true })
	typeAndEnter(sim, "/inbox")
	waitText(t, app, sim, "Inbox · cron_result first")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "cron panel open", func() bool { return sh.cronPanel != nil })
	if sh.inbox.Len() != 0 {
		t.Fatalf("the viewed cron result must be resolved; pending %v", ids(sh.inbox.List()))
	}
	if got := inboxBadgeText(t, app, sh); strings.Contains(got, "pending") {
		t.Fatalf("badge after everything cleared = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cron panel closed", func() bool { return sh.cronPanel == nil })

	// Empty inbox: the plain title and the empty row; esc closes. The footer
	// reads like an empty inbox, not "1 pending" for the placeholder row.
	typeAndEnter(sim, "/inbox")
	waitText(t, app, sim, "nothing pending")
	if got := inboxFooter(t, app, sh); got != "nothing pending · esc close" {
		t.Fatalf("footer on an empty inbox = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "inbox closed", func() bool { return sh.inboxPanel == nil })
}

// The badge is width-driven like the other resident segments: the kind
// drops on a narrow terminal, the badge hides on a very narrow one, and
// both come back on widen - without touching the items.
func TestInboxBadgeWidthRules(t *testing.T) {
	sh, app, sim := newInboxShell(t, nil)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "one lan item", func() bool { return sh.inbox.Len() == 1 })
	if got := inboxBadgeText(t, app, sh); got != "1 pending (lan_dm)" {
		t.Fatalf("badge at 110 cols = %q", got)
	}

	resizeInboxShell(t, app, sim, sh, 90)
	waitForUI(t, app, "compact badge", func() bool { return badgeValue(sh) == "1 pending" })
	resizeInboxShell(t, app, sim, sh, 60)
	waitForUI(t, app, "badge hidden", func() bool { return badgeValue(sh) == "" })
	if n, _, ok := sh.inbox.Unread(); !ok || n != 1 {
		t.Fatalf("hiding the badge must not touch the items (unread %d, %v)", n, ok)
	}
	resizeInboxShell(t, app, sim, sh, 120)
	waitForUI(t, app, "badge back", func() bool { return badgeValue(sh) == "1 pending (lan_dm)" })
	// The segment's click target is the slash command's path: a click event on
	// the badge node (what clickableSegment installs) opens /inbox.
	var consumed bool
	uiEval(t, app, func() bool {
		n := sh.inboxBadgeText.Node
		consumed = n.EventFunc(n, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	if !consumed {
		t.Fatal("the badge must consume the click")
	}
	waitForUI(t, app, "inbox open", func() bool { return sh.inboxPanel != nil })
}

// The filter narrows by kind / title / detail and the list refreshes live
// while the panel is open (an item landing or resolving).
func TestInboxPanelFiltersAndRefreshesLive(t *testing.T) {
	sh, app, sim := newInboxShell(t, nil)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "lunch?"})
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "bob", FromNodeID: "node-bob", FromRole: "human", Content: "deploy now"})
	waitForUI(t, app, "two lan items", func() bool { return sh.inbox.Len() == 2 })
	typeAndEnter(sim, "/inbox")
	waitText(t, app, sim, "Inbox · lan_dm first")
	waitText(t, app, sim, "deploy now")

	// Live: a third message lands while the panel is open.
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "carol", FromNodeID: "node-carol", FromRole: "human", Content: "review please"})
	waitText(t, app, sim, "review please")
	if !strings.Contains(inboxBadgeText(t, app, sh), "3 pending (lan_dm)") {
		t.Fatalf("badge = %q", inboxBadgeText(t, app, sh))
	}
	// Filter by "deploy": only bob's row stays, the group header counts it.
	sim.InjectKeyBytes([]byte("deploy"))
	screen := waitText(t, app, sim, "── lan_dm (1) ──")
	if strings.Contains(screen, "lunch?") || strings.Contains(screen, "review please") {
		t.Fatalf("filter leaked other rows:\n%s", screen)
	}
	// The footer follows the filtered items: one row under its header is
	// "1 pending", and a filter that matches nothing reads like an empty
	// inbox (placeholder semantics) while the store keeps all three items.
	if got := inboxFooter(t, app, sh); got != "1 pending · enter open · tab list · m mark read · esc close" {
		t.Fatalf("footer with one matching row = %q", got)
	}
	sim.InjectKeyBytes([]byte("zzz"))
	waitForUI(t, app, "filter matches nothing", func() bool {
		return sh.inboxPanel.query() == "deployzzz" && len(sh.inboxPanel.sel.Items) == 1 && sh.inboxPanel.sel.Items[0].ID == "empty"
	})
	if got := inboxFooter(t, app, sh); got != "nothing pending · esc close" {
		t.Fatalf("footer with no matching row = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "inbox closed", func() bool { return sh.inboxPanel == nil })
	// Nothing was resolved by browsing: the items stay pending.
	inboxUnreadIs(t, app, sh, 3, InboxLANDM)
}

// The hooks see exactly one event per added item and one per resolution,
// on the UI thread, in order.
func TestInboxHooksFireOncePerAddAndResolve(t *testing.T) {
	var added []InboxItem
	var resolved []string
	sh, app, _ := newInboxShell(t, func(o *Options, _ *fakeBackend) {
		o.OnInboxAdded = func(it InboxItem) { added = append(added, it) }
		o.OnInboxResolved = func(it InboxItem) { resolved = append(resolved, it.ID) }
	})
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "item", func() bool { return sh.inbox.Len() == 1 })
	// A re-add of the same pending id is a no-op: no second event.
	uiEval(t, app, func() bool {
		sh.inboxAddNow(InboxItem{ID: "lan_dm:node-alice:1", Kind: InboxLANDM, Title: "dup"})
		sh.inboxResolveNow("lan_dm:node-alice:1")
		sh.inboxResolveNow("lan_dm:node-alice:1")
		return true
	})
	if len(added) != 1 || added[0].Title != "alice" {
		t.Fatalf("added events = %+v, want one", added)
	}
	if len(resolved) != 1 || resolved[0] != "lan_dm:node-alice:1" {
		t.Fatalf("resolved events = %v, want one", resolved)
	}
}
