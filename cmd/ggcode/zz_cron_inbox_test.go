package main

import (
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The scheduler's metadata-aware enqueue (cronInboxEnqueue) keeps the fired
// job through the real shell: a one-shot that finishes while the user is
// away files a cron_result item named after the job, a recurring success
// files nothing. The away threshold is the Options override.
func TestCronInboxEnqueueKeepsTheJobMeta(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("off", 0), time.Hour)
	sh := newNotifyShell(t, &notifyTestBackend{}, n, func(o *tui2.Options) {
		o.InboxAwayAfter = time.Nanosecond
	})
	enqueue := cronInboxEnqueue(sh)

	enqueue("re-check CI", false, cron.EnqueueMeta{ID: "oneshot-z", Recurring: false})
	waitForTUI2Inbox(t, sh, 1)
	items, _ := inboxState(sh)
	if len(items) != 1 || items[0].Kind != tui2.InboxCronResult || items[0].Title != "Cron job oneshot-z finished" {
		t.Fatalf("one-shot items = %+v", items)
	}
	if items[0].Open == nil {
		t.Fatal("a cron result must open the cron panel")
	}

	enqueue("tick", false, cron.EnqueueMeta{ID: "daily-z", Recurring: true})
	waitForTUI2Idle(t, sh)
	time.Sleep(50 * time.Millisecond)
	if got, _ := inboxState(sh); len(got) != 1 {
		t.Fatalf("a recurring success filed an item: %+v", got)
	}
}

func waitForTUI2Inbox(t *testing.T, sh *tui2.Shell, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		items, running := inboxState(sh)
		if len(items) >= want && !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("inbox did not reach %d items in time", want)
}

func waitForTUI2Idle(t *testing.T, sh *tui2.Shell) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, running := inboxState(sh); !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the run did not finish")
}

// inboxState reads the store and the run flag on the UI thread (the shell is
// confined; an off-thread Running() read is a data race).
func inboxState(sh *tui2.Shell) ([]tui2.InboxItem, bool) {
	type pair struct {
		items   []tui2.InboxItem
		running bool
	}
	ch := make(chan pair, 1)
	sh.Post(func() {
		ch <- pair{items: sh.InboxItems(), running: sh.Running()}
	})
	select {
	case p := <-ch:
		return p.items, p.running
	case <-time.After(2 * time.Second):
		return nil, true
	}
}

// The bell subscription contract (U2): filing an approval or ask_user item
// arms the delayed bell and resolving it cancels the pending ring - that
// explicit cancel is what makes "answered before the delay" silent even
// while a dialog would still count as pending; the other kinds never touch
// the bell.
func TestInboxNotifyHooksArmAndCancel(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), time.Hour)
	added, resolved := inboxNotifyHooks(n)

	added(tui2.InboxItem{Kind: tui2.InboxApproval, Title: "Approval needed: bash"})
	if !notifierArmed(n) {
		t.Fatal("an approval item must arm the input bell")
	}
	resolved(tui2.InboxItem{Kind: tui2.InboxApproval})
	if notifierArmed(n) {
		t.Fatal("resolving the approval item must cancel the bell")
	}
	added(tui2.InboxItem{Kind: tui2.InboxAskUser, Title: "Question: x"})
	if !notifierArmed(n) {
		t.Fatal("an ask_user item must arm the input bell")
	}
	resolved(tui2.InboxItem{Kind: tui2.InboxAskUser})
	if notifierArmed(n) {
		t.Fatal("resolving the ask_user item must cancel the bell")
	}
	for _, k := range []tui2.InboxKind{tui2.InboxLANDM, tui2.InboxLANDMApproval, tui2.InboxCronResult, tui2.InboxSubagentDone, tui2.InboxLeaderReport} {
		added(tui2.InboxItem{Kind: k})
		if notifierArmed(n) {
			t.Fatalf("kind %v must not arm the input bell", k)
		}
		resolved(tui2.InboxItem{Kind: k})
	}
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("input events = %d, want 0", got)
	}
}

func notifierArmed(n *tui2Notifier) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.timer != nil
}
