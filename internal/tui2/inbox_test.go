package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func inboxTestItem(kind InboxKind, id string, at time.Time) InboxItem {
	return InboxItem{ID: fmt.Sprintf("%s:%s", kind, id), Kind: kind, Title: id, At: at}
}

// Priority ordering across all seven kinds: items list by kind first (the
// numeric order is the priority), then by time within a kind.
func TestInboxStoreOrdersByPriorityThenTime(t *testing.T) {
	in := newInboxStore()
	base := time.Now()
	// Added newest-first and in reverse priority so only the sort can fix it.
	kinds := []InboxKind{InboxLeaderReport, InboxSubagentDone, InboxCronResult, InboxLANDM, InboxLANDMApproval, InboxAskUser, InboxApproval}
	for i, k := range kinds {
		if !in.Add(inboxTestItem(k, "a", base.Add(time.Duration(len(kinds)-i)*time.Minute))) {
			t.Fatalf("Add(%v) returned false for a new item", k)
		}
	}
	// Two approvals: the older one first.
	in.Add(inboxTestItem(InboxApproval, "old", base))
	got := in.List()
	wantIDs := []string{"approval:old", "approval:a", "ask_user:a", "lan_dm_approval:a", "lan_dm:a", "cron_result:a", "subagent_done:a", "leader_report:a"}
	if len(got) != len(wantIDs) {
		t.Fatalf("List = %d items, want %d", len(got), len(wantIDs))
	}
	for i, id := range wantIDs {
		if got[i].ID != id {
			t.Fatalf("List[%d] = %s, want %s (full order %v)", i, got[i].ID, id, ids(got))
		}
	}
	if n, top, ok := in.Unread(); !ok || n != len(wantIDs) || top != InboxApproval {
		t.Fatalf("Unread = (%d, %v, %v), want all unread with approval on top", n, top, ok)
	}
}

// ResolveKind returns the resolved items by priority (kind) and, within a
// kind, in insertion order - the store's monotonic sequence - not by At /
// id: a producer that stamps an older At, a same-tick pair, or ids that sort
// as text ("...:10:0" before "...:9:0") must not reorder the result (#6220
// review).
func TestInboxStoreResolveKindReturnsInsertionOrderWithinKind(t *testing.T) {
	in := newInboxStore()
	base := time.Now()
	// The later-added item carries the older At.
	in.Add(inboxTestItem(InboxAskUser, "q-late", base.Add(time.Minute)))
	in.Add(inboxTestItem(InboxAskUser, "q-early", base))
	// Same tick, ids that sort opposite to the insertion order.
	tick := base.Add(2 * time.Minute)
	in.Add(inboxTestItem(InboxLeaderReport, "s:10:0", tick))
	in.Add(inboxTestItem(InboxLeaderReport, "s:9:0", tick))
	if got, want := ids(in.ResolveKind(InboxAskUser, nil)), "ask_user:q-late,ask_user:q-early"; strings.Join(got, ",") != want {
		t.Fatalf("ResolveKind(ask_user) = %v, want insertion order %v", got, want)
	}
	if got, want := ids(in.ResolveKind(InboxLeaderReport, nil)), "leader_report:s:10:0,leader_report:s:9:0"; strings.Join(got, ",") != want {
		t.Fatalf("ResolveKind(leader_report) = %v, want insertion order %v", got, want)
	}
	if in.Len() != 0 {
		t.Fatalf("both kinds resolved, len = %d", in.Len())
	}
	// Across kinds the priority leads (removeAll is what ResolveKind ends
	// in): approval first, then ask_user in insertion order, whatever order
	// the caller listed them in.
	in.Add(inboxTestItem(InboxAskUser, "y", base))
	in.Add(inboxTestItem(InboxApproval, "x", base))
	in.Add(inboxTestItem(InboxAskUser, "z", base.Add(time.Microsecond)))
	listed := []InboxItem{inboxTestItem(InboxAskUser, "z", base), inboxTestItem(InboxApproval, "x", base), inboxTestItem(InboxAskUser, "y", base)}
	if got, want := ids(in.removeAll(listed)), "approval:x,ask_user:y,ask_user:z"; strings.Join(got, ",") != want {
		t.Fatalf("removeAll across kinds = %v, want %v", got, want)
	}
	if in.Len() != 0 {
		t.Fatalf("removeAll left %d item(s)", in.Len())
	}
	// An item resolved by its producer in the meantime is still skipped and
	// an item that is not pending is not reported.
	in.Add(inboxTestItem(InboxCronResult, "a", base))
	in.Add(inboxTestItem(InboxCronResult, "b", base))
	in.Resolve("cron_result:a")
	if got := ids(in.removeAll([]InboxItem{inboxTestItem(InboxCronResult, "a", base), inboxTestItem(InboxCronResult, "b", base), inboxTestItem(InboxCronResult, "ghost", base)})); strings.Join(got, ",") != "cron_result:b" {
		t.Fatalf("removeAll with a since-resolved item = %v, want only b", got)
	}
}

func ids(items []InboxItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// Dedupe: an item with a pending id is left alone (the first one wins).
func TestInboxStoreDedupesByID(t *testing.T) {
	in := newInboxStore()
	first := inboxTestItem(InboxLANDM, "n1:1", time.Now())
	first.Title = "first"
	in.Add(first)
	second := first
	second.Title = "second"
	if in.Add(second) {
		t.Fatal("re-adding a pending id reported true")
	}
	if got, _ := in.Get(first.ID); got.Title != "first" || in.Len() != 1 {
		t.Fatalf("dedupe lost the first item: %+v len=%d", got, in.Len())
	}
	// Once resolved the id is free again (a producer may reuse ids).
	if _, ok := in.Resolve(first.ID); !ok {
		t.Fatal("Resolve of a pending item returned false")
	}
	if in.Add(second) != true || in.Len() != 1 {
		t.Fatal("a resolved id must be addable again")
	}
	if _, ok := in.Resolve(first.ID); !ok {
		t.Fatal("second Resolve returned true for a missing id")
	}
}

// ResolveKind / MarkRead semantics: the badge counts unread items and names
// the top kind among them.
func TestInboxStoreResolveKindAndMarkRead(t *testing.T) {
	in := newInboxStore()
	now := time.Now()
	in.Add(inboxTestItem(InboxLANDM, "a:1", now))
	in.Add(inboxTestItem(InboxLANDM, "b:2", now.Add(time.Second)))
	in.Add(inboxTestItem(InboxCronResult, "job:3", now))
	in.Add(inboxTestItem(InboxApproval, "x", now))
	if !in.MarkRead("approval:x", true) {
		t.Fatal("MarkRead(read) returned false")
	}
	if in.MarkRead("approval:x", true) {
		t.Fatal("MarkRead to the same value reported a change")
	}
	if n, top, ok := in.Unread(); !ok || n != 3 || top != InboxLANDM {
		t.Fatalf("Unread after reading the approval = (%d, %v, %v), want 3 with lan_dm on top", n, top, ok)
	}
	resolved := in.ResolveKind(InboxLANDM, func(it InboxItem) bool { return it.ID == "lan_dm:a:1" })
	if len(resolved) != 1 || resolved[0].ID != "lan_dm:a:1" || in.Len() != 3 {
		t.Fatalf("ResolveKind(match) = %v, want only a:1 resolved; len=%d", ids(resolved), in.Len())
	}
	resolved = in.ResolveKind(InboxLANDM, nil)
	if len(resolved) != 1 || resolved[0].ID != "lan_dm:b:2" {
		t.Fatalf("ResolveKind(nil) = %v, want b:2", ids(resolved))
	}
	if in.ResolveKind(InboxLeaderReport, nil) != nil {
		t.Fatal("ResolveKind of an absent kind must return nil")
	}
	if n, top, ok := in.Unread(); !ok || n != 1 || top != InboxCronResult {
		t.Fatalf("Unread at the end = (%d, %v, %v), want the cron result only", n, top, ok)
	}
	// The revision moves on every mutation: the /inbox panel's live poll
	// refreshes on it, so a missed bump is a stale panel.
	rev := in.Revision()
	if rev != 4+1+2 { // 4 adds, 1 mark-read, 2 resolves
		t.Fatalf("Revision = %d, want %d", rev, 4+1+2)
	}
	in.Add(inboxTestItem(InboxAskUser, "rev", time.Now()))
	if in.Revision() != rev+1 {
		t.Fatal("Add must bump the revision")
	}
	in.MarkRead("ask_user:rev", true)
	if in.Revision() != rev+2 {
		t.Fatal("MarkRead must bump the revision")
	}
	in.ResolveKind(InboxCronResult, nil)
	if in.Revision() != rev+3 {
		t.Fatal("ResolveKind must bump the revision")
	}
}

// ResolveKind never runs the caller's match under the store's lock: a match
// that reads the store (a producer comparing against the pending set) must
// not deadlock on the non-reentrant mutex, and an item its producer resolves
// while match runs is not reported a second time.
func TestInboxStoreResolveKindMatchRunsOutsideLock(t *testing.T) {
	in := newInboxStore()
	now := time.Now()
	in.Add(inboxTestItem(InboxLANDMApproval, "m1", now))
	in.Add(inboxTestItem(InboxLANDMApproval, "m2", now.Add(time.Second)))
	resolved := in.ResolveKind(InboxLANDMApproval, func(it InboxItem) bool {
		_, still := in.Get(it.ID) // takes the lock
		return still && in.Len() == 2 && it.ID == "lan_dm_approval:m1"
	})
	if len(resolved) != 1 || resolved[0].ID != "lan_dm_approval:m1" || in.Len() != 1 {
		t.Fatalf("ResolveKind with a store-reading match = %v, len=%d", ids(resolved), in.Len())
	}
	// The producer resolves an item while match runs: the later removal
	// skips it (that resolution already fired its own event).
	in.Add(inboxTestItem(InboxLANDMApproval, "m3", now))
	resolved = in.ResolveKind(InboxLANDMApproval, func(it InboxItem) bool {
		if it.ID == "lan_dm_approval:m2" {
			in.Resolve("lan_dm_approval:m2")
		}
		return true
	})
	if len(resolved) != 1 || resolved[0].ID != "lan_dm_approval:m3" || in.Len() != 0 {
		t.Fatalf("ResolveKind after a producer resolved mid-match = %v, want only m3; len=%d", ids(resolved), in.Len())
	}
}

// Thread confinement: producers on other goroutines (the LAN hub callbacks,
// the idle digest) add while the UI thread lists; run under -race.
func TestInboxStoreConcurrentAddsAreRaceFree(t *testing.T) {
	in := newInboxStore()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				in.Add(inboxTestItem(InboxKind(g%len(inboxKindNames)), fmt.Sprintf("g%d:%d", g, i), time.Now()))
				in.List()
			}
		}(g)
	}
	wg.Wait()
	if in.Len() != 200 {
		t.Fatalf("Len = %d, want 200", in.Len())
	}
	// The list is fully ordered by priority after concurrent inserts.
	prev := InboxKind(-1)
	for _, it := range in.List() {
		if it.Kind < prev {
			t.Fatalf("list out of order at %s", it.ID)
		}
		prev = it.Kind
	}
}

func TestInboxKindNames(t *testing.T) {
	for k, want := range map[InboxKind]string{
		InboxApproval: "approval", InboxAskUser: "ask_user", InboxLANDMApproval: "lan_dm_approval", InboxLANDM: "lan_dm",
		InboxCronResult: "cron_result", InboxSubagentDone: "subagent_done", InboxLeaderReport: "leader_report",
	} {
		if got := k.String(); got != want {
			t.Errorf("kind %d = %q, want %q", k, got, want)
		}
	}
	if got := InboxKind(99).String(); got != "unknown" {
		t.Errorf("unknown kind = %q", got)
	}
}
