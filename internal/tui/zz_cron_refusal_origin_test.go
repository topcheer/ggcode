package tui

import "testing"

// A cron prompt is agent-authored text. Queued while busy, it must carry the
// non-keyboard origin so submitPendingSubmissionCmd inhibits the refusal
// ledger for that turn - otherwise a decision sentence inside the prompt
// ("do not delete v1.3.299's submission") becomes a persisted user refusal
// (2026-12-01: it then blocked the Windows store-submission dispatch).

func TestPendingQueueHiddenRemoteKeepsOriginAcrossRequeue(t *testing.T) {
	q := &pendingQueue{}
	q.enqueueHiddenRemote("tick A")
	q.enqueue("typed by human")
	if q.count() != 2 {
		t.Fatalf("expected 2 items, got %d", q.count())
	}

	// re-sync path (the queue re-materialises items) must preserve the flag
	q.visibleTexts()
	first, hidden, _, _, remote := q.consumeDetailed()
	if first != "tick A" || !hidden || !remote {
		t.Fatalf("first item must be the hidden remote cron prompt, got text=%q hidden=%v remote=%v", first, hidden, remote)
	}
	second, hidden2, _, _, remote2 := q.consumeDetailed()
	if second != "typed by human" || hidden2 || remote2 {
		t.Fatalf("keyboard item must stay local, got text=%q hidden=%v remote=%v", second, hidden2, remote2)
	}
}

// A cron prompt is agent-authored text. Queued while busy, it must carry the
// non-keyboard origin so submitPendingSubmissionCmd inhibits the refusal
// ledger for that turn - otherwise a decision sentence inside the prompt
// ("do not delete v1.3.299's submission") becomes a persisted user refusal
// (2026-12-01: it then blocked the Windows store-submission dispatch).
func TestCronPromptQueuedCarriesRemoteOrigin(t *testing.T) {
	m := newTestModel()
	m.loading = true
	m.activeAgentRunID = 1

	next, _ := m.Update(cronPromptMsg{Prompt: "daily retry; do not delete v1.3.299's submission", QueueIfBusy: true})
	m2 := next.(Model)

	text, hidden, _, _, remote := m2.pending.consumeDetailed()
	if text == "" || !hidden {
		t.Fatalf("cron prompt must be queued hidden, got text=%q hidden=%v", text, hidden)
	}
	if !remote {
		t.Fatal("queued cron prompt must be marked remote-origin so the refusal ledger is inhibited")
	}
}
