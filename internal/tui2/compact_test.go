package tui2

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

func TestSlashCompactReportsSavings(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{
		info:          SessionInfo{Model: "demo", Mode: "supervised", ContextUsed: 30000, ContextWindow: 100000},
		compactBefore: 30000,
		compactAfter:  8192,
	}
	sh := New(Options{App: app, SessionName: "compact", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/compact")
	waitForUI(t, app, "compact system row", func() bool {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem && strings.Contains(sh.entries[i].Text, "Context compacted:") {
				return sh.entries[i].Text == "Context compacted: 30k \u2192 8.2k tokens (saved 21.8k)"
			}
		}
		return false
	})
	waitForUI(t, app, "compact finished", func() bool { return !sh.compacting })
	waitText(t, app, sim, "saved 21.8k")
	waitForUI(t, app, "composer focused after compact", func() bool {
		return app.Focused() == sh.composer.Node
	})

	// Compaction errors are shown clearly and leave the shell usable.
	backend.mu.Lock()
	backend.compactErr = errors.New("boom")
	backend.mu.Unlock()
	typeAndEnter(sim, "/compact")
	waitText(t, app, sim, "Compact failed: boom")
	waitForUI(t, app, "failed compact clears busy state", func() bool { return !sh.compacting })
	waitForUI(t, app, "composer focused after failed compact", func() bool {
		return app.Focused() == sh.composer.Node
	})
}

func TestCompactGuardsSubmitAndAllowsAfterFinish(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	block := make(chan struct{})
	begun := make(chan struct{}, 1)
	backend := &fakeBackend{
		info:          SessionInfo{Model: "demo", Mode: "supervised", ContextUsed: 30000, ContextWindow: 100000},
		compactBefore: 30000,
		compactAfter:  8000,
		compactBlock:  block,
		compactBegun:  begun,
	}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		return nil
	}
	sh := New(Options{App: app, SessionName: "compact-busy", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/compact")
	select {
	case <-begun:
	case <-time.After(2 * time.Second):
		t.Fatal("compact did not start")
	}
	waitForUI(t, app, "compacting state visible", func() bool { return sh.compacting })
	typeAndEnter(sim, "blocked while compacting")
	waitText(t, app, sim, "Compacting context \u00b7 please wait")
	mu.Lock()
	if len(prompts) != 0 {
		t.Fatalf("prompt ran while compacting: %v", prompts)
	}
	mu.Unlock()
	close(block)
	waitForUI(t, app, "compact done after release", func() bool { return !sh.compacting })
	waitForUI(t, app, "composer focused after compact", func() bool {
		return app.Focused() == sh.composer.Node
	})
	// The rejected prompt is preserved in the composer; clear it before
	// sending the post-compaction prompt.
	uiEval(t, app, func() bool { sh.composer.SetValue(""); return true })
	typeAndEnter(sim, "works after compact")
	waitForUI(t, app, "prompt runs after compact", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(prompts) == 1 && prompts[0] == "works after compact" && !sh.running
	})
}

// An external prompt (LAN approve, queued prompt, cron) that lands during a
// context compaction is queued like a follow-up typed during a run and runs
// once the compaction ends, instead of being dropped with a toast nobody
// reads (L11 / audit follow-up 9). The mirror (OnUserPrompt) still fires.
func TestSubmitExternalDuringCompactionQueuesThenRuns(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	fake, begun, block, prompts := cronTestBackend()
	var mirrorMu sync.Mutex
	var mirrored []string
	sh := New(Options{App: app, SessionName: "external-compact", Backend: fake,
		OnUserPrompt: func(text, _ string) {
			mirrorMu.Lock()
			mirrored = append(mirrored, text)
			mirrorMu.Unlock()
		}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	mirror := func() []string {
		mirrorMu.Lock()
		defer mirrorMu.Unlock()
		var prompts []string
		for _, m := range mirrored {
			if m == "approved-while-compacting" {
				prompts = append(prompts, m)
			}
		}
		return prompts
	}

	typeAndEnter(sim, "/compact")
	select {
	case <-begun:
	case <-time.After(3 * time.Second):
		t.Fatal("compaction did not start")
	}
	waitForUI(t, app, "compacting flag", func() bool { return sh.compacting })

	sh.SubmitExternal("approved-while-compacting")
	waitForUI(t, app, "external prompt queued during compaction", func() bool {
		return len(sh.queued) == 1 && sh.queued[0].text == "approved-while-compacting" && sh.queued[0].entry != nil && sh.queued[0].entry.Queued
	})
	select {
	case p := <-prompts:
		t.Fatalf("external prompt started a turn during compaction: %q", p)
	case <-time.After(200 * time.Millisecond):
	}
	if got := mirror(); len(got) != 1 {
		t.Fatalf("the prompt mirror must fire exactly once for the queued prompt: %q", got)
	}

	block <- struct{}{}
	waitForUI(t, app, "compaction finished", func() bool { return !sh.compacting })
	select {
	case p := <-prompts:
		if p != "approved-while-compacting" {
			t.Fatalf("queued external prompt ran %q", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued external prompt did not start after the compaction finished")
	}
	waitForUI(t, app, "queue drained", func() bool { return len(sh.queued) == 0 && !sh.running })
	if got := mirror(); len(got) != 1 {
		t.Fatalf("the mirror must not fire again when the queued prompt starts: %q", got)
	}
}

func TestSlashCompactWhenNoSavings(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{
		info:          SessionInfo{Model: "demo", Mode: "supervised", ContextUsed: 6800, ContextWindow: 100000},
		compactBefore: 6800,
		compactAfter:  6800,
	}
	sh := New(Options{App: app, SessionName: "compact-none", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/compact")
	waitForUI(t, app, "nothing-to-compact row", func() bool {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem && strings.Contains(sh.entries[i].Text, "Context already compact") {
				return strings.Contains(sh.entries[i].Text, "6.8k tokens")
			}
		}
		return false
	})
	waitForUI(t, app, "nothing-to-compact clears busy", func() bool { return !sh.compacting })
	waitText(t, app, sim, "Nothing to compact")
	waitForUI(t, app, "composer focused after no-op compact", func() bool {
		return app.Focused() == sh.composer.Node
	})
}
