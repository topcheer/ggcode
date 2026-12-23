package tui2

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

// TestTranscriptTailReturnsBoundedFilteredRows pins what a late-joining
// phone receives from the terminal transcript (D4, S4#43): the newest
// user/assistant/reasoning/system/error rows within the bounds, with tool,
// sub-agent, image, shell and chat rows, queued/cancelled prompts and
// transient notices left out and share credentials redacted.
func TestTranscriptTailReturnsBoundedFilteredRows(t *testing.T) {
	sh, app, _, stop := newModeTestShell(t, nil)
	defer stop()

	uiEval(t, app, func() bool {
		for i := 1; i <= 12; i++ {
			sh.appendEntry(&Entry{Kind: EntryUser, Text: fmt.Sprintf("question %d", i)}, true)
			sh.appendEntry(&Entry{Kind: EntryAssistant, Text: fmt.Sprintf("answer %d", i)}, true)
		}
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{Name: "read_file", Result: "tool body"}}, true)
		sh.appendEntry(&Entry{Kind: EntrySubagent, Text: "agent body"}, true)
		sh.appendEntry(&Entry{Kind: EntryImage}, true)
		sh.appendEntry(&Entry{Kind: EntryImageAlias}, true)
		sh.appendEntry(&Entry{Kind: EntryShell, ShellCommand: "ls", ShellOutput: "shell body"}, true)
		sh.appendEntry(&Entry{Kind: EntryChat, Text: "lan chat body"}, true)
		sh.appendEntry(&Entry{Kind: EntryUser, Text: "queued prompt", Queued: true}, true)
		sh.appendEntry(&Entry{Kind: EntryUser, Text: "cancelled prompt", Cancelled: true}, true)
		sh.appendSystemNotice("transient notice")
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: "Share URL: https://relay.example/x?auth_ticket=SECRET&kx_pub=PUBKEY copied"}, true)
		sh.appendEntry(&Entry{Kind: EntryError, Text: "boom"}, true)
		return true
	})

	all := sh.TranscriptTail(0, 0)
	if len(all) != 26 {
		t.Fatalf("unbounded tail has %d rows, want 26 (12 question/answer pairs + system + error): %+v", len(all), all)
	}
	for _, item := range all {
		switch item.Role {
		case "user", "assistant", "reasoning", "system", "error":
		default:
			t.Fatalf("row with unexpected role %q: %+v", item.Role, item)
		}
		if strings.Contains(item.Text, "tool body") || strings.Contains(item.Text, "agent body") || strings.Contains(item.Text, "shell body") || strings.Contains(item.Text, "lan chat body") {
			t.Fatalf("a non-transcript row leaked into the tail: %+v", item)
		}
		if strings.Contains(item.Text, "queued prompt") || strings.Contains(item.Text, "cancelled prompt") || strings.Contains(item.Text, "transient notice") {
			t.Fatalf("a queued/cancelled/notice row leaked into the tail: %+v", item)
		}
	}
	if all[0] != (TranscriptTailItem{Role: "user", Text: "question 1"}) || all[23] != (TranscriptTailItem{Role: "assistant", Text: "answer 12"}) {
		t.Fatalf("tail is not the transcript in order: first=%+v row24=%+v", all[0], all[23])
	}
	shareRow := all[24]
	if shareRow.Role != "system" || !strings.HasPrefix(shareRow.Text, "Share URL: ") || !strings.Contains(shareRow.Text, "<redacted>") {
		t.Fatalf("share URL row not redacted in the tail: %+v", shareRow)
	}
	denylist := regexp.MustCompile(`auth_ticket=|renew_token=|kx_pub=|#token=`)
	for _, item := range all {
		if denylist.MatchString(item.Text) {
			t.Fatalf("denylisted credential key in projected row %q", item.Text)
		}
	}
	if all[25] != (TranscriptTailItem{Role: "error", Text: "boom"}) {
		t.Fatalf("newest row = %+v, want the error row", all[25])
	}

	// Newest-first selection with the entry bound.
	five := sh.TranscriptTail(5, 0)
	wantFive := []TranscriptTailItem{
		{Role: "assistant", Text: "answer 11"},
		{Role: "user", Text: "question 12"},
		{Role: "assistant", Text: "answer 12"},
		shareRow,
		{Role: "error", Text: "boom"},
	}
	if len(five) != len(wantFive) {
		t.Fatalf("TranscriptTail(5, 0) returned %d rows, want %d: %+v", len(five), len(wantFive), five)
	}
	for i := range wantFive {
		if five[i] != wantFive[i] {
			t.Fatalf("TranscriptTail(5, 0)[%d] = %+v, want %+v", i, five[i], wantFive[i])
		}
	}

	// The byte budget keeps the newest rows that fit.
	budget := len(shareRow.Text) + len("boom")
	two := sh.TranscriptTail(100, budget)
	if len(two) != 2 || two[0] != shareRow || two[1] != (TranscriptTailItem{Role: "error", Text: "boom"}) {
		t.Fatalf("TranscriptTail(100, %d) = %+v, want the two newest rows", budget, two)
	}
	one := sh.TranscriptTail(100, 1)
	if len(one) != 1 || one[0].Text != "boom" {
		t.Fatalf("an oversized newest row must be delivered alone, got %+v", one)
	}

	// Nothing on the UI side changed: the rows are copies, the transcript is intact.
	if n := uiEval(t, app, func() int { return len(sh.entries) }); n != 35 {
		t.Fatalf("transcript has %d entries after TranscriptTail, want 35 untouched", n)
	}
}

func TestTranscriptTailOnNilShellIsEmpty(t *testing.T) {
	var sh *Shell
	if items := sh.TranscriptTail(10, 10); len(items) != 0 {
		t.Fatalf("nil shell tail = %+v, want none", items)
	}
}

// tailTestShell returns a shell with a running UI loop and two transcript rows.
func tailTestShell(t *testing.T) (*Shell, *opentui.App) {
	t.Helper()
	sh, app, _, stop := newModeTestShell(t, nil)
	t.Cleanup(stop)
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntryUser, Text: "question one"}, true)
		sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "answer one"}, true)
		return true
	})
	return sh, app
}

// blockUILoop keeps the UI goroutine busy for d, so a hand-over to it cannot
// complete before d has passed.
func blockUILoop(t *testing.T, app *opentui.App, d time.Duration) {
	t.Helper()
	started := make(chan struct{})
	app.Post(func() {
		close(started)
		time.Sleep(d)
	})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("UI loop did not pick up the blocking closure")
	}
}

func readTail(t *testing.T, sh *Shell) (items []TranscriptTailItem, took time.Duration) {
	t.Helper()
	start := time.Now()
	items = sh.TranscriptTail(10, 1<<20)
	return items, time.Since(start)
}

// #6233 review: the share's snapshot provider reads the tail from broker
// goroutines while the UI goroutine may be blocked on the broker. A fresh
// cache is served without asking the UI goroutine at all.
func TestTranscriptTailFreshCacheIsServedWithoutTheUILoop(t *testing.T) {
	sh, app := tailTestShell(t)
	if items, _ := readTail(t, sh); len(items) != 2 {
		t.Fatalf("first read = %+v, want the two rows", items)
	}
	blockUILoop(t, app, 800*time.Millisecond)
	items, took := readTail(t, sh)
	if took >= TranscriptTailHopTimeout {
		t.Fatalf("fresh-cache read took %v, want it served without the UI loop (< %v)", took, TranscriptTailHopTimeout)
	}
	if len(items) != 2 || items[1].Text != "answer one" {
		t.Fatalf("fresh-cache read = %+v, want the two rows", items)
	}
}

// A cache older than TranscriptTailFreshFor is refreshed through the UI
// goroutine; when that loop cannot answer within TranscriptTailHopTimeout the
// cached tail is served instead of stalling the reader (and, transitively,
// the terminal) for seconds.
func TestTranscriptTailStaleCacheFallsBackWhenTheUILoopIsBusy(t *testing.T) {
	sh, app := tailTestShell(t)
	if _, _ = readTail(t, sh); len(sh.TranscriptTail(10, 1<<20)) != 2 {
		t.Fatal("warm-up read failed")
	}
	time.Sleep(2 * TranscriptTailFreshFor)
	blockUILoop(t, app, 1200*time.Millisecond)
	items, took := readTail(t, sh)
	if took >= 600*time.Millisecond {
		t.Fatalf("stale-cache read took %v, want the %v hop bound + margin", took, TranscriptTailHopTimeout)
	}
	if len(items) != 2 || items[0].Text != "question one" {
		t.Fatalf("fallback read = %+v, want the cached two rows rather than nothing", items)
	}
}

// A caller ON the UI goroutine cannot wait for its own loop: the seed makes
// the read a copy on the spot.
func TestTranscriptTailSeedOnTheUIGoroutineIsServedAtOnce(t *testing.T) {
	sh, app := tailTestShell(t)
	time.Sleep(2 * TranscriptTailFreshFor)
	got := make(chan []TranscriptTailItem, 1)
	app.Post(func() {
		sh.SeedTranscriptTail(10, 1<<20)
		start := time.Now()
		items := sh.TranscriptTail(10, 1<<20)
		if time.Since(start) >= TranscriptTailHopTimeout {
			items = nil
		}
		got <- items
	})
	select {
	case items := <-got:
		if len(items) != 2 || items[1].Text != "answer one" {
			t.Fatalf("seeded read on the UI goroutine = %+v, want the two rows at once", items)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("seeded read did not return")
	}
}

// A wholesale transcript replacement drops the cache, so a fallback never
// hands out the previous transcript.
func TestClearTranscriptDropsTheTailCache(t *testing.T) {
	sh, app := tailTestShell(t)
	if _, _ = readTail(t, sh); len(sh.TranscriptTail(10, 1<<20)) != 2 {
		t.Fatal("warm-up read failed")
	}
	uiEval(t, app, func() bool {
		sh.ClearTranscript()
		return true
	})
	blockUILoop(t, app, 800*time.Millisecond)
	if items, _ := readTail(t, sh); len(items) != 0 {
		t.Fatalf("read after ClearTranscript = %+v, want nothing (the cache must not outlive the transcript)", items)
	}
}
