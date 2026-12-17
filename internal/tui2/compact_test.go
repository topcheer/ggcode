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
