package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/intentions"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// S6#38 (D5): under the default TUI the `intention` tool (the #5260
// prospective intention layer) must be on the shell's registry - before this
// wiring stored intentions were invisible to the model under tui2 and a cue
// that matched never surfaced. The engine's emit must reach the shell through
// SubmitCron: the session cron scheduler runOpenTUI builds carries a nil
// enqueue until installOpenTUICronEnqueue installs the cron path, so a bare
// cronScheduler.Emit (the daemon's binding) fires nothing here.
//
// The tests run the production wiring on a real shell (newNotifyShell) under
// a temporary HOME, so the store resolves to
// <tmp>/.ggcode/intentions/intentions.json and never touches the user's file.

// intentionShell builds a real shell whose backend records every prompt the
// engine pushes into the session (runFn sees each one) and counts the turns.
func intentionShell(t *testing.T, runFn func(prompt string)) (*tui2.Shell, *int32) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	var count int32
	turns := &count
	backend := &notifyTestBackend{runFn: func(_ context.Context, prompt string, _ tui2.TurnRequest) error {
		atomic.AddInt32(turns, 1)
		if runFn != nil {
			runFn(prompt)
		}
		return nil
	}}
	n, _ := newTestNotifier(&notifyRecorder{}, newLiveConfig("off", 0), time.Hour)
	return newNotifyShell(t, backend, n, nil), turns
}

func intentionTool(t *testing.T, registry *toolpkg.Registry) toolpkg.IntentionTool {
	t.Helper()
	tl, ok := registry.Get("intention")
	if !ok {
		t.Fatal("intention tool not registered")
	}
	it, isIntention := tl.(toolpkg.IntentionTool)
	if !isIntention {
		t.Fatalf("intention tool = %T, want tool.IntentionTool", tl)
	}
	return it
}

func runIntention(t *testing.T, it toolpkg.IntentionTool, args string) string {
	t.Helper()
	res, err := it.Execute(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatalf("intention %s: %v", args, err)
	}
	if res.IsError {
		t.Fatalf("intention %s = error result %q", args, res.Content)
	}
	return res.Content
}

// The wiring registers the single `intention` tool with the engine attached,
// and an empty store lists as "no active intentions".
func TestWireOpenTUIIntentionsRegistersTheTool(t *testing.T) {
	sh, _ := intentionShell(t, nil)
	registry := toolpkg.NewRegistry()
	stop := wireOpenTUIIntentions(sh, registry, t.TempDir())
	if stop == nil {
		t.Fatal("a shell and a registry must start the engine")
	}
	defer stop()

	it := intentionTool(t, registry)
	if it.Store == nil || it.Engine == nil {
		t.Fatalf("the tool must carry the store and the engine, got %+v", it)
	}
	if got := runIntention(t, it, `{"action":"list"}`); got != "no active intentions" {
		t.Fatalf("empty store list = %q, want \"no active intentions\"", got)
	}
}

// No shell or no registry: nothing is registered and nothing starts.
func TestWireOpenTUIIntentionsNoopWithoutShellOrRegistry(t *testing.T) {
	sh, _ := intentionShell(t, nil)
	registry := toolpkg.NewRegistry()
	if stop := wireOpenTUIIntentions(nil, registry, t.TempDir()); stop != nil {
		t.Fatal("without a shell nothing may start")
	}
	if _, ok := registry.Get("intention"); ok {
		t.Fatal("without a shell the tool must not be invented")
	}
	if stop := wireOpenTUIIntentions(sh, nil, t.TempDir()); stop != nil {
		t.Fatal("without a registry nothing may start")
	}
}

// A stored intention is visible to the model through the tool: one written
// through the store API (the daemon's path, same file the wiring resolves)
// lists with id/statement/cue, and a put through the tool returns the capture
// receipt and lands in that same store.
func TestOpenTUIIntentionToolListsAStoredIntention(t *testing.T) {
	sh, _ := intentionShell(t, nil)
	registry := toolpkg.NewRegistry()
	stop := wireOpenTUIIntentions(sh, registry, t.TempDir())
	defer stop()
	it := intentionTool(t, registry)

	store := intentions.NewStore(intentions.DefaultStorePath(), "")
	in, err := store.Put(intentions.Intention{
		Statement:     "continue the release for #5257",
		CueFamily:     intentions.CueEvent,
		CuePattern:    "CI green on #5257",
		OriginExcerpt: "when CI is green on #5257, continue the release",
	})
	if err != nil {
		t.Fatalf("store put: %v", err)
	}
	got := runIntention(t, it, `{"action":"list"}`)
	for _, want := range []string{in.ID, in.Statement, "event:", in.CuePattern} {
		if !strings.Contains(got, want) {
			t.Fatalf("list must contain %q, got:\n%s", want, got)
		}
	}

	receipt := runIntention(t, it, `{"action":"put","statement":"re-run the eval suite","cue_family":"time","cue_pattern":"0 9 * * *","origin_excerpt":"every morning, re-run the eval suite"}`)
	if !strings.Contains(receipt, "intention captured: id=") {
		t.Fatalf("put must return the capture receipt, got %q", receipt)
	}
	if n := len(store.List(false)); n != 2 {
		t.Fatalf("the store holds %d active intentions after the tool's put, want 2 (the tool must write to the shared store)", n)
	}
}

// The emit pin: a fired intention reaches the shell as a cron-style turn. The
// observation is delivered through the real tool on the real shell, and the
// backend (= the model turn) receives the fired prompt with its provenance.
func TestOpenTUIFiredIntentionReachesTheShell(t *testing.T) {
	got := make(chan string, 4)
	sh, turns := intentionShell(t, func(prompt string) { got <- prompt })
	registry := toolpkg.NewRegistry()
	stop := wireOpenTUIIntentions(sh, registry, t.TempDir())
	defer stop()
	it := intentionTool(t, registry)

	runIntention(t, it, `{"action":"put","statement":"continue the release for #5257","cue_family":"event","cue_pattern":"CI green on #5257","origin_excerpt":"when CI is green on #5257, continue the release"}`)
	runIntention(t, it, `{"action":"observe","kind":"tool_result","text":"CI checks passed: CI green on #5257"}`)

	select {
	case prompt := <-got:
		if !strings.HasPrefix(prompt, "[intention ") {
			t.Fatalf("the turn must start with the fired intention, got %q", prompt)
		}
		for _, want := range []string{"continue the release for #5257", "when CI is green on #5257, continue the release"} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("the fired prompt must carry %q, got %q", want, prompt)
			}
		}
		if !strings.Contains(prompt, "[Reminder]") {
			t.Fatalf("a fired intention must take the cron turn path (doc-sync reminder appended), got %q", prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the fired intention never reached the shell")
	}
	waitForTUI2Idle(t, sh)
	// Fire-once: the engine moved the intention to `fired` (one fire), so it
	// is no longer active and a later observation cannot re-fire it.
	items := it.Store.List(false)
	if len(items) != 1 || items[0].State != intentions.StateFired || items[0].FireCount != 1 || items[0].Active() {
		t.Fatalf("intention after firing = %+v, want fired once and inactive", items)
	}
	runIntention(t, it, `{"action":"observe","kind":"tool_result","text":"CI green on #5257 again"}`)
	if _, running := inboxState(sh); running {
		t.Fatal("a fired fire-once intention must not start a second turn")
	}
	if n := atomic.LoadInt32(turns); n != 1 {
		t.Fatalf("turns started by the engine = %d, want exactly the one firing", n)
	}
}

// Empty store, zero cost: more than a poll interval passes with no turn
// started and no store file created (the store is written lazily on put).
func TestOpenTUIIntentionsEmptyStoreIsFree(t *testing.T) {
	sh, turns := intentionShell(t, nil)
	registry := toolpkg.NewRegistry()
	stop := wireOpenTUIIntentions(sh, registry, t.TempDir())
	if stop == nil {
		t.Fatal("a shell and a registry must start the engine")
	}
	defer stop()
	path := intentions.DefaultStorePath()

	time.Sleep(2500 * time.Millisecond) // > the engine's 2 s poll interval
	if n := atomic.LoadInt32(turns); n != 0 {
		t.Fatalf("an empty store started %d turns", n)
	}
	if _, running := inboxState(sh); running {
		t.Fatal("no turn may run from an empty store")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("an empty store must not create %s: %v", path, err)
	}
}

// The wiring must live in runOpenTUI itself, right after the cron enqueue is
// installed on the shell: a helper nobody calls leaves stored intentions
// invisible again, and a call before the shell's enqueue exists would bind
// the engine to a scheduler whose Emit is a no-op (#6229).
func TestOpenTUIWiresIntentionsIntoTheShellRegistry(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	head := "func runOpenTUI("
	run := strings.Index(string(src), head)
	if run < 0 {
		t.Fatal("runOpenTUI not found")
	}
	body := string(src[run:])
	if end := strings.Index(body[len(head):], "\nfunc "); end > 0 {
		body = body[:end+len(head)]
	}
	cron := strings.Index(body, "installOpenTUICronEnqueue(sh, cronScheduler)")
	wire := strings.Index(body, "wireOpenTUIIntentions(sh, registry, workingDir)")
	if cron < 0 || wire < cron {
		t.Fatalf("runOpenTUI must call wireOpenTUIIntentions(sh, registry, workingDir) after installOpenTUICronEnqueue (cron at %d, wire at %d)", cron, wire)
	}
	if stopAt := strings.Index(body[wire:], "defer stop()"); stopAt < 0 || stopAt > 160 {
		t.Fatal("runOpenTUI must defer the engine's stop function next to the call")
	}
}
