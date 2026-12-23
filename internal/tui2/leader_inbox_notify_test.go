package tui2

import (
	"strings"
	"testing"
	"time"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

const leaderWakeTestSession = "sess-leader-wake"

func newLeaderWakeShell(t *testing.T) (*Shell, *idleWakeBackend, *toolpkg.LeaderInboxStore) {
	t.Helper()
	sh, backend := newIdleWakeShell(t)
	store := toolpkg.NewLeaderInboxStore()
	sh.StartLeaderInboxIdleWake(store, func() string { return leaderWakeTestSession })
	return sh, backend, store
}

func pushLeaderInbox(t *testing.T, store *toolpkg.LeaderInboxStore, from, kind, summary, content string) {
	t.Helper()
	if _, err := store.Push(leaderWakeTestSession, from, kind, summary, content); err != nil {
		t.Fatalf("push %s: %v", from, err)
	}
}

func waitIdle(t *testing.T, sh *Shell) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !uiEval(t, sh.app, func() bool { return sh.running }) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("shell stayed running")
}

// US3-1/2: reports pushed while the leader is idle wake it exactly once and
// arrive as ONE batched digest with from/kind/summary and the content verbatim.
func TestLeaderInboxIdleWakeBatchesReportsIntoOneDigestTurn(t *testing.T) {
	sh, backend, store := newLeaderWakeShell(t)

	longBody := strings.Repeat("a", 900) + "TAIL-MARKER"
	pushLeaderInbox(t, store, "tm-1", "teammate", "review requested", "please re-check the parser")
	pushLeaderInbox(t, store, "agent-2", "subagent", "found a leak", longBody)

	waitPrompts(t, backend, 1)
	time.Sleep(100 * time.Millisecond)
	if got := backend.PromptCount(); got != 1 {
		t.Fatalf("prompt count = %d, want exactly 1 batched digest turn", got)
	}
	digest := backend.Prompt(0)
	for _, want := range []string{
		"2 worker reports arrived in your leader inbox while you were idle",
		"tm-1 (teammate): review requested",
		"please re-check the parser",
		"agent-2 (subagent): found a leak",
		// The body goes in whole: a truncated note sent the leader to the
		// worker's result channel for the rest, i.e. another turn.
		"TAIL-MARKER",
	} {
		if !strings.Contains(digest, want) {
			t.Errorf("digest missing %q:\n%s", want, digest)
		}
	}
	if strings.Contains(digest, "leader_inbox will not return them again") == false {
		t.Errorf("digest missing consume-once notice:\n%s", digest)
	}
	if got := store.Len(leaderWakeTestSession); got != 0 {
		t.Fatalf("inbox len after digest = %d, want 0 (consume-once)", got)
	}
	// U2: each drained report is also a leader_report inbox item whose open
	// target is the digest row; the digest turn filed them exactly once.
	items := sh.inbox.List()
	if len(items) != 2 || items[0].Title != "tm-1 (teammate)" || items[0].Detail != "review requested" ||
		items[1].Title != "agent-2 (subagent)" || items[1].Kind != InboxLeaderReport {
		t.Fatalf("leader_report items = %+v", items)
	}
	if it, _ := sh.inbox.Get("leader:" + leaderWakeTestSession + ":1:0"); it.Open == nil {
		t.Fatal("the first report item must open its digest row")
	}
}

// US3-3: no idle wake while a turn is running; the reports stay queued and
// are delivered by the next wake after the run ends.
func TestLeaderInboxIdleWakeDoesNotFireWhileRunning(t *testing.T) {
	sh, backend, store := newLeaderWakeShell(t)
	uiEval(t, sh.app, func() bool { sh.running = true; return true })

	pushLeaderInbox(t, store, "tm-1", "teammate", "", "mid-run report")
	time.Sleep(150 * time.Millisecond)
	if got := backend.PromptCount(); got != 0 {
		t.Fatalf("prompt count = %d, want 0 while running", got)
	}
	if got := store.Len(leaderWakeTestSession); got != 1 {
		t.Fatalf("report len = %d, want 1 (kept for the in-run feed)", got)
	}

	uiEval(t, sh.app, func() bool { sh.running = false; return true })
	pushLeaderInbox(t, store, "tm-2", "teammate", "", "second report")
	waitPrompts(t, backend, 1)
	digest := backend.Prompt(0)
	if !strings.Contains(digest, "mid-run report") || !strings.Contains(digest, "second report") {
		t.Fatalf("digest must carry both queued reports:\n%s", digest)
	}
}

// US3-4/5: CancelRun silences the wake (no late self-wake); the next Submit
// re-arms it and queued reports are never dropped.
func TestLeaderInboxIdleWakeCancelSilenceUntilNextSubmit(t *testing.T) {
	sh, backend, store := newLeaderWakeShell(t)

	uiEval(t, sh.app, func() bool {
		sh.running = true
		sh.cancel = func() {}
		sh.CancelRun()
		return true
	})
	pushLeaderInbox(t, store, "tm-1", "teammate", "", "arrived during cancel")
	time.Sleep(150 * time.Millisecond)
	if got := backend.PromptCount(); got != 0 {
		t.Fatalf("prompt count = %d after cancel, want 0", got)
	}
	if got := store.Len(leaderWakeTestSession); got != 1 {
		t.Fatalf("cancel must keep the report queued, len = %d", got)
	}

	uiEval(t, sh.app, func() bool { sh.running = false; return true })
	uiEval(t, sh.app, func() bool { sh.Submit("next question"); return true })
	waitPrompts(t, backend, 1)
	if got := backend.Prompt(0); got != "next question" {
		t.Fatalf("first prompt = %q, want the user submission", got)
	}
	if got := store.Len(leaderWakeTestSession); got != 1 {
		t.Fatalf("the user turn must not consume the report, len = %d", got)
	}

	waitIdle(t, sh)
	pushLeaderInbox(t, store, "tm-2", "teammate", "", "after re-arm")
	waitPrompts(t, backend, 2)
	digest := backend.Prompt(1)
	if !strings.Contains(digest, "arrived during cancel") || !strings.Contains(digest, "after re-arm") {
		t.Fatalf("re-armed digest must carry both reports:\n%s", digest)
	}
}

// FormatLeaderInboxDigest is also the model-facing shape: single vs many,
// missing from/kind defaults, and summary/content deduplication.
func TestFormatLeaderInboxDigest(t *testing.T) {
	if got := FormatLeaderInboxDigest(nil); got != "" {
		t.Fatalf("empty digest = %q, want empty", got)
	}
	single := FormatLeaderInboxDigest([]toolpkg.InboxMessage{{
		Seq: 7, From: "", Kind: "", Summary: "same",
	}})
	if !strings.Contains(single, "A worker report arrived") {
		t.Errorf("single digest header missing: %s", single)
	}
	if !strings.Contains(single, "[#7] worker (worker): same") {
		t.Errorf("missing default from/kind or seq: %s", single)
	}
	multi := FormatLeaderInboxDigest([]toolpkg.InboxMessage{
		{Seq: 1, From: "tm-1", Kind: "teammate", Summary: "done", Content: "done"},
		{Seq: 2, From: "agent-1", Kind: "subagent", Content: "line one\nline two"},
	})
	if !strings.Contains(multi, "2 worker reports arrived") {
		t.Errorf("multi digest header missing: %s", multi)
	}
	if strings.Count(multi, "done") != 1 {
		t.Errorf("summary equal to content must not be repeated: %s", multi)
	}
	if !strings.Contains(multi, "line one\n  line two") {
		t.Errorf("multi-line content must stay indented: %s", multi)
	}
}
