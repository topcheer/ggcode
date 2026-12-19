package tui2

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// newNoticeShell returns a shell whose app loop is NOT started: every ui()
// callback then runs inline on the test goroutine, so the tests below may
// read sh.entries directly without racing the UI thread.
func newNoticeShell(t *testing.T) *Shell {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	return New(Options{App: app, SessionName: "notices", Backend: &fakeBackend{}})
}

func systemNoticeRows(sh *Shell) []string {
	var rows []string
	for _, e := range sh.entries {
		if e.Kind == EntrySystem {
			rows = append(rows, e.Text)
		}
	}
	return rows
}

func sysEvent(text string) provider.StreamEvent {
	return provider.StreamEvent{Type: provider.StreamEventSystem, Text: text}
}

// A retry storm (provider backoff, stream stall, agent rate-limit) must render
// as one row that keeps updating, not one row per attempt.
func TestSystemNoticesCoalesceIntoOneRow(t *testing.T) {
	sh := newNoticeShell(t)
	sh.activeTurn.Store(1)
	storm := []string{
		"[Retry 1/20, waiting 880.08ms...] ",
		"[Retry 2/20, waiting 2.2s...] ",
		"[Retry 3/20, waiting 4s...] ",
		"stream stall: no data for 30s, connection may be degraded",
		"[Retry 7/20, waiting 29.49s...] ",
		"[Still rate limited - retry 2 in 2s...]",
	}
	for _, text := range storm {
		sh.onBackendEvent(1, sysEvent(text))
	}
	rows := systemNoticeRows(sh)
	if len(rows) != 1 {
		t.Fatalf("retry storm should share one system row, got %d: %q", len(rows), rows)
	}
	if rows[0] != storm[len(storm)-1] {
		t.Fatalf("shared row should show the latest notice, got %q", rows[0])
	}
	if len(sh.entries) != 1 {
		t.Fatalf("no other rows expected, got %d entries", len(sh.entries))
	}
}

// Any other row (text, tool, error, prompt) between two notices starts a new
// row so the notice stays next to the content it qualifies.
func TestSystemNoticeStartsNewRowAfterOtherContent(t *testing.T) {
	sh := newNoticeShell(t)
	sh.activeTurn.Store(1)
	sh.onBackendEvent(1, sysEvent("[Retry 1/20, waiting 1s...] "))
	sh.onBackendEvent(1, sysEvent("[Retry 2/20, waiting 2s...] "))
	sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "partial answer", Done: false}, false)
	sh.onBackendEvent(1, sysEvent("stream stall: no data for 30s, connection may be degraded"))
	sh.onBackendEvent(1, sysEvent("[Retry 3/20, waiting 4s...] "))

	rows := systemNoticeRows(sh)
	want := []string{"[Retry 2/20, waiting 2s...] ", "[Retry 3/20, waiting 4s...] "}
	if len(rows) != len(want) {
		t.Fatalf("system rows = %q, want %q", rows, want)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Fatalf("system rows = %q, want %q", rows, want)
		}
	}
	last := sh.entries[len(sh.entries)-1]
	if last != sh.systemStatusEntry || last.Text != want[1] {
		t.Fatalf("latest notice should be the last transcript row, got %+v", last)
	}
}

// Notices from a superseded turn are dropped and must not touch the live
// turn's row.
func TestSystemNoticeIgnoresStaleTurn(t *testing.T) {
	sh := newNoticeShell(t)
	sh.activeTurn.Store(2)
	sh.onBackendEvent(1, sysEvent("[Retry 1/20, waiting 1s...] "))
	if rows := systemNoticeRows(sh); len(rows) != 0 {
		t.Fatalf("stale turn notice should be dropped, got %q", rows)
	}
}
