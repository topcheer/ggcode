package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// cronTestBackend builds a fake backend whose compaction blocks on a channel
// and whose turns report their prompt on a channel.
func cronTestBackend() (*fakeBackend, <-chan struct{}, chan<- struct{}, <-chan string) {
	fake := &fakeBackend{compactBefore: 100, compactAfter: 40}
	begun := make(chan struct{}, 1)
	block := make(chan struct{})
	prompts := make(chan string, 4)
	fake.compactBegun = begun
	fake.compactBlock = block
	fake.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		prompts <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	return fake, begun, block, prompts
}

func entryTexts(sh *Shell, kind EntryKind) []string {
	var out []string
	for _, e := range sh.entries {
		if e.Kind == kind {
			out = append(out, e.Text)
		}
	}
	return out
}

func containsEntry(texts []string, want string) bool {
	for _, t := range texts {
		if strings.Contains(t, want) {
			return true
		}
	}
	return false
}

// A cron prompt arriving while a context compaction is running must not start
// a concurrent turn; it is queued and starts once the compaction is done.
func TestSubmitCronDuringCompactionQueuesThenRuns(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fake, begun, block, prompts := cronTestBackend()
	sh := New(Options{App: app, SessionName: "cron-compact", Backend: fake})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/compact")
	select {
	case <-begun:
	case <-time.After(3 * time.Second):
		t.Fatal("compaction did not start")
	}
	waitForUI(t, app, "compacting flag", func() bool { return sh.compacting })

	sh.SubmitCron("cron-during-compact", true)
	if prompts := uiEval(t, app, func() []string { return entryTexts(sh, EntrySystem) }); !containsEntry(prompts, "[cron] firing (queued)") {
		t.Fatalf("cron should be queued during compaction, system rows: %q", prompts)
	}
	select {
	case p := <-prompts:
		t.Fatalf("cron started a turn during compaction: %q", p)
	case <-time.After(200 * time.Millisecond):
	}

	block <- struct{}{}
	waitForUI(t, app, "compaction finished", func() bool { return !sh.compacting })
	select {
	case p := <-prompts:
		if !strings.Contains(p, "cron-during-compact") {
			t.Fatalf("queued cron ran %q", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued cron did not start after the compaction finished")
	}
}

func TestSubmitCronWithoutQueueingIsSkippedDuringCompaction(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fake, begun, block, prompts := cronTestBackend()
	sh := New(Options{App: app, SessionName: "cron-skip", Backend: fake})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/compact")
	<-begun
	waitForUI(t, app, "compacting flag", func() bool { return sh.compacting })
	sh.SubmitCron("cron-skip", false)
	if rows := uiEval(t, app, func() []string { return entryTexts(sh, EntrySystem) }); !containsEntry(rows, "[cron] skipped (agent busy)") {
		t.Fatalf("cron should be skipped, system rows: %q", rows)
	}
	block <- struct{}{}
	waitForUI(t, app, "compaction finished", func() bool { return !sh.compacting })
	select {
	case p := <-prompts:
		t.Fatalf("skipped cron must not run: %q", p)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSubmitCronWithoutBackendIsSkipped(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "cron-nobackend", OnSubmit: func(string) {}})
	sh.SubmitCron("cron-no-backend", true)
	rows := entryTexts(sh, EntrySystem)
	if !containsEntry(rows, "[cron] skipped (no model attached)") {
		t.Fatalf("cron without a backend should be skipped, system rows: %q", rows)
	}
}

// Remote senders are told why their prompt was dropped instead of silence.
func TestSubmitExternalFromResultDuringCompaction(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fake, begun, block, prompts := cronTestBackend()
	submitted := make(chan string, 4)
	sh := New(Options{App: app, SessionName: "ext-compact", Backend: fake, OnUserPrompt: func(text, _ string) { submitted <- text }})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/compact")
	<-begun
	waitForUI(t, app, "compacting flag", func() bool { return sh.compacting })
	if reason := sh.SubmitExternalFromResult("ggcode03", "hello during compaction"); reason == "" {
		t.Fatal("a prompt dropped during compaction must return a reason for the remote sender")
	}
	// The "/compact" slash command itself went through OnUserPrompt; drain it.
	select {
	case <-submitted:
	case <-time.After(time.Second):
	}
	if got := uiEval(t, app, func() string {
		select {
		case p := <-submitted:
			return p
		default:
			return ""
		}
	}); got != "" {
		t.Fatalf("prompt must not be submitted during compaction: %q", got)
	}
	block <- struct{}{}
	waitForUI(t, app, "compaction finished", func() bool { return !sh.compacting })
	if reason := sh.SubmitExternalFromResult("ggcode03", "hello after compaction"); reason != "" {
		t.Fatalf("accepted prompt returned a reason: %q", reason)
	}
	select {
	case <-prompts:
	case <-time.After(3 * time.Second):
		t.Fatal("prompt after compaction never reached the backend")
	}
}

// A backend that panics mid-turn must not leave the shell "running": the
// turn finishes with an error row and safego still records the panic.
func TestBackendTurnPanicFinishesTurn(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	panics := captureSafegoPanics(t)
	fake := &fakeBackend{}
	fake.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		panic("boom-run-turn")
	}
	sh := New(Options{App: app, SessionName: "turn-panic", Backend: fake})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "boom")
	waitSafegoPanic(t, panics, "tui2-backend-turn", "boom-run-turn")
	waitForUI(t, app, "turn finished after the panic", func() bool { return !sh.running })
	if !uiEval(t, app, func() bool { return containsEntry(entryTexts(sh, EntryError), "run panicked") }) {
		t.Fatal("the panicked turn should surface as an error row")
	}
}
