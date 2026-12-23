package tui2

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

// /branch replaces the transcript with the branched session's messages and
// only then runs the host's post-load hook (the share rebind snapshots the
// tail as the new session's History): the hook must see the branched rows,
// never the rows of the session that was left (#6233 review round 2).
func TestBranchSessionLoadsTranscriptBeforeBranchLoadedHook(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	hookRan := 0
	var hookRows []string
	var sh *Shell
	sh = New(Options{
		App: app, SessionName: "Original", Backend: &fakeBackend{},
		Sessions:        []SessionSummary{{ID: "orig", Title: "Original", Detail: "demo · now"}},
		ActiveSessionID: "orig",
		OnSessionBranch: func(dropRounds int, rewind bool) (BranchResult, error) {
			return BranchResult{
				Summary: SessionSummary{ID: "br1", Title: "Branch (-2 turns): Original", Detail: "demo · current"},
				Messages: []Message{
					{Role: "user", Text: "NEWSESSION-B question"},
					{Role: "assistant", Text: "NEWSESSION-B answer"},
				},
			}, nil
		},
		OnSessionBranchLoaded: func() {
			mu.Lock()
			defer mu.Unlock()
			hookRan++
			hookRows = hookRows[:0]
			for _, e := range sh.entries {
				hookRows = append(hookRows, e.Text)
			}
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool {
		sh.AppendMessage(Message{Role: "user", Text: "OLDSESSION-A question"})
		sh.AppendMessage(Message{Role: "assistant", Text: "OLDSESSION-A answer"})
		return true
	})
	typeAndEnter(sim, "/branch 2")
	waitForUI(t, app, "branch applied", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return hookRan == 1 && sh.activeSess == "br1"
	})
	mu.Lock()
	rows := append([]string(nil), hookRows...)
	mu.Unlock()
	if len(rows) != 2 || rows[0] != "NEWSESSION-B question" || rows[1] != "NEWSESSION-B answer" {
		t.Fatalf("the post-load hook saw %q, want the branched session's two rows", rows)
	}
	for _, r := range rows {
		if strings.Contains(r, "OLDSESSION-A") {
			t.Fatalf("the post-load hook ran before the transcript reload: %q", rows)
		}
	}
}

// Replacing the transcript wholesale drops the transcript-tail cache: a
// share that reads the tail afterwards never gets the previous transcript's
// rows (mutation: SetMessages keeps the cache -> the old rows come back).
func TestSetMessagesDropsTheTailCache(t *testing.T) {
	sh, app := tailTestShell(t)
	if _, _ = readTail(t, sh); len(sh.TranscriptTail(10, 1<<20)) != 2 {
		t.Fatal("warm-up read failed")
	}
	uiEval(t, app, func() bool {
		sh.SetMessages([]Message{
			{Role: "user", Text: "replacement question"},
			{Role: "assistant", Text: "replacement answer"},
		})
		return true
	})
	time.Sleep(2 * TranscriptTailFreshFor)
	blockUILoop(t, app, 1200*time.Millisecond)
	items, _ := readTail(t, sh)
	for _, it := range items {
		if it.Text == "question one" || it.Text == "answer one" {
			t.Fatalf("SetMessages kept the old tail cache: %+v", items)
		}
	}
}

// /regen truncates the transcript from the last user prompt onward: the
// transcript-tail cache goes with it, so a share never seeds the dropped rows
// (#6233 review round 3; mutation: invalidation removed -> the rows come back).
func TestDropEntriesFromLastUserDropsTheTailCache(t *testing.T) {
	sh, app := tailTestShell(t)
	if _, _ = readTail(t, sh); len(sh.TranscriptTail(10, 1<<20)) != 2 {
		t.Fatal("warm-up read failed")
	}
	uiEval(t, app, func() bool {
		sh.dropEntriesFromLastUser()
		return true
	})
	time.Sleep(2 * TranscriptTailFreshFor)
	blockUILoop(t, app, 1200*time.Millisecond)
	items, _ := readTail(t, sh)
	for _, it := range items {
		if it.Text == "question one" || it.Text == "answer one" {
			t.Fatalf("the regen truncation kept the tail cache: %+v", items)
		}
	}
}
