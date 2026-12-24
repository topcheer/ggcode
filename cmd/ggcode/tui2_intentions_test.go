package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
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
// that matched never surfaced. The engine's emit reaches the shell through
// SubmitCronJob with the intention's turn info: the session cron scheduler
// runOpenTUI builds starts with a nil enqueue (the Emit that drops) and only
// gains one when installOpenTUICronEnqueue runs just before the wiring - Emit
// delivers after that, but as a plain cron turn without the turn info the
// intention's row and inbox label need.
//
// The tests run the production wiring on a real shell (newNotifyShell) under
// a temporary HOME, so the store resolves to
// <tmp>/.ggcode/intentions/intentions.json and never touches the user's file.

// intentionShell builds a real shell whose backend records every prompt the
// engine pushes into the session (runFn sees each one) and counts the turns.
func intentionShell(t *testing.T, runFn func(prompt string)) (*tui2.Shell, *int32) {
	t.Helper()
	return intentionShellWith(t, func(prompt string) error {
		if runFn != nil {
			runFn(prompt)
		}
		return nil
	})
}

// intentionShellWith is intentionShell for a backend whose turn may fail
// (runFn's error is the turn's result, exactly like a model error).
func intentionShellWith(t *testing.T, runFn func(prompt string) error) (*tui2.Shell, *int32) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	var count int32
	turns := &count
	backend := &notifyTestBackend{runFn: func(_ context.Context, prompt string, _ tui2.TurnRequest) error {
		atomic.AddInt32(turns, 1)
		if runFn != nil {
			return runFn(prompt)
		}
		return nil
	}}
	n, _ := newTestNotifier(&notifyRecorder{}, newLiveConfig("off", 0), time.Hour)
	return newNotifyShell(t, backend, n, nil), turns
}

// wireIntentions runs the production wiring on sh and stops the engine with
// the test; it returns the registered tool.
func wireIntentions(t *testing.T, sh *tui2.Shell, registry *toolpkg.Registry) toolpkg.IntentionTool {
	t.Helper()
	stop := wireOpenTUIIntentions(sh, registry, t.TempDir())
	if stop == nil {
		t.Fatal("a shell and a registry must start the engine")
	}
	t.Cleanup(stop)
	return intentionTool(t, registry)
}

// putIntention captures an event-cued intention through the tool and returns
// its id.
func putIntention(t *testing.T, it toolpkg.IntentionTool) string {
	t.Helper()
	receipt := runIntention(t, it, `{"action":"put","statement":"continue the release for #5257","cue_family":"event","cue_pattern":"CI green on #5257","origin_excerpt":"when CI is green on #5257, continue the release"}`)
	_, rest, ok := strings.Cut(receipt, "intention captured: id=")
	if !ok {
		t.Fatalf("put receipt = %q", receipt)
	}
	id, _, _ := strings.Cut(rest, " ")
	if id == "" {
		t.Fatalf("put receipt carries no id: %q", receipt)
	}
	return id
}

// transcriptOf renders the shell's transcript (system rows included) on the
// UI thread.
func transcriptOf(t *testing.T, sh *tui2.Shell) string {
	t.Helper()
	md := sh.TranscriptMarkdownSync()
	if md == "" {
		t.Fatal("the transcript snapshot timed out")
	}
	return md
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

// The wiring registers the single `intention` tool with the engine attached
// (and started - the poll loop is what surfaces file and time cues), and an
// empty store lists as "no active intentions".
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
	if !it.Engine.Started() {
		t.Fatal("the wiring must start the engine's poll loop")
	}
	stop()
	if it.Engine.Started() {
		t.Fatal("Started() must be false once the engine is stopped")
	}
	if got := runIntention(t, it, `{"action":"list"}`); got != "no active intentions" {
		t.Fatalf("empty store list = %q, want \"no active intentions\"", got)
	}
}

// No shell or no registry: nothing is registered and nothing starts (the
// wiring returns no stop, no tool carries an engine, and an engine nobody
// started does not report Started).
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
	fresh := intentions.NewEngine(intentions.NewStore(intentions.DefaultStorePath(), ""), t.TempDir(), func(string, bool) {})
	if fresh.Started() {
		t.Fatal("an engine that was never started must not report Started")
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

// D5 follow-up: a fired intention is not a cron job. The transcript's system
// row reads "[intention] firing" - never "[cron] firing" - whether the turn
// starts at once or is queued behind a busy agent ("[intention] firing
// (queued)"), and a turn that fails files an inbox item titled
// "Intention <id> failed" - never "Cron job".
func TestIntentionFiringRowAndFailureLabelAreNotCron(t *testing.T) {
	t.Run("firing row", func(t *testing.T) {
		got := make(chan string, 4)
		sh, _ := intentionShell(t, func(prompt string) { got <- prompt })
		it := wireIntentions(t, sh, toolpkg.NewRegistry())
		id := putIntention(t, it)
		runIntention(t, it, `{"action":"observe","kind":"tool_result","text":"CI checks passed: CI green on #5257"}`)
		select {
		case prompt := <-got:
			if !strings.HasPrefix(prompt, "[intention "+id+"]") {
				t.Fatalf("the turn must start with the fired intention, got %q", prompt)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the fired intention never reached the shell")
		}
		waitForTUI2Idle(t, sh)
		md := transcriptOf(t, sh)
		if !strings.Contains(md, "[intention] firing (") {
			t.Fatalf("the transcript must carry an [intention] firing row:\n%s", md)
		}
		if strings.Contains(md, "[cron]") {
			t.Fatalf("a fired intention must not be announced as a cron firing:\n%s", md)
		}
	})

	t.Run("queued row", func(t *testing.T) {
		hold := make(chan struct{})
		var mu sync.Mutex
		var seen []string
		sh, _ := intentionShellWith(t, func(prompt string) error {
			if strings.HasPrefix(prompt, "hold") {
				<-hold
				return nil
			}
			mu.Lock()
			seen = append(seen, prompt)
			mu.Unlock()
			return nil
		})
		it := wireIntentions(t, sh, toolpkg.NewRegistry())
		sh.SubmitExternal("hold the line")
		waitForTUI2Running(t, sh)
		id := putIntention(t, it)
		runIntention(t, it, `{"action":"observe","kind":"tool_result","text":"CI green on #5257"}`)

		md := waitForTranscript(t, sh, "[intention] firing (queued) (", 1)
		if strings.Contains(md, "[cron]") {
			t.Fatalf("a queued intention must not be announced as a cron firing:\n%s", md)
		}
		close(hold)
		waitForTUI2Idle(t, sh)
		// The queued prompt is announced again when its turn really starts: one
		// "(queued)" row plus exactly one plain "[intention] firing" row.
		md = waitForTranscript(t, sh, "[intention] firing (", 2)
		queued := strings.Count(md, "[intention] firing (queued) (")
		if plain := strings.Count(md, "[intention] firing (") - queued; plain != 1 || queued != 1 {
			t.Fatalf("want one queued row and one plain [intention] firing row, got %d queued / %d plain:\n%s", queued, plain, md)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != 1 || !strings.HasPrefix(seen[0], "[intention "+id+"]") {
			t.Fatalf("the backend must receive the queued intention once, got %q", seen)
		}
	})
	t.Run("failure label", func(t *testing.T) {
		sh, _ := intentionShellWith(t, func(string) error { return errors.New("401 invalid api key") })
		it := wireIntentions(t, sh, toolpkg.NewRegistry())
		id := putIntention(t, it)
		runIntention(t, it, `{"action":"observe","kind":"tool_result","text":"CI green on #5257"}`)
		waitForTUI2Inbox(t, sh, 1)
		items, _ := inboxState(sh)
		if len(items) != 1 || items[0].Kind != tui2.InboxCronResult {
			t.Fatalf("inbox items = %+v, want exactly one result item", items)
		}
		if want := "Intention " + id + " failed"; items[0].Title != want {
			t.Fatalf("inbox title = %q, want %q (never \"Cron job\")", items[0].Title, want)
		}
		if items[0].Detail == "" {
			t.Fatal("the item must carry the turn's error")
		}
	})
}

// waitForTUI2Running waits until the shell reports a turn in flight.
func waitForTUI2Running(t *testing.T, sh *tui2.Shell) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, running := inboxState(sh); running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the turn never started")
}

// waitForTranscript polls the transcript until it contains want at least n
// times, then returns it.
func waitForTranscript(t *testing.T, sh *tui2.Shell, want string, n int) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		md := sh.TranscriptMarkdownSync()
		if strings.Count(md, want) >= n {
			return md
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the transcript never showed %q x%d:\n%s", want, n, sh.TranscriptMarkdownSync())
	return ""
}

// The poll loop pin (the observe path above is push-based and never touches
// it): a time cue captured through the tool on the wired store, due now, is
// picked up by the 2 s poll loop and delivered to the backend as a
// "[intention " prompt with its provenance - the first test that exercises
// the loop through the wiring rather than Engine.Poll by hand.
func TestOpenTUIIntentionPollLoopDeliversADueTimeCue(t *testing.T) {
	got := make(chan string, 4)
	sh, _ := intentionShell(t, func(prompt string) { got <- prompt })
	it := wireIntentions(t, sh, toolpkg.NewRegistry())
	if !it.Engine.Started() {
		t.Fatal("the poll loop must be running")
	}
	receipt := runIntention(t, it, `{"action":"put","statement":"re-run the eval suite","cue_family":"time","cue_pattern":"0 9 * * *","origin_excerpt":"every morning, re-run the eval suite"}`)
	_, rest, ok := strings.Cut(receipt, "intention captured: id=")
	if !ok {
		t.Fatalf("put receipt = %q", receipt)
	}
	id, _, _ := strings.Cut(rest, " ")
	// A cron expression has minute granularity; the hook makes the cue due
	// now so the next poll (<= 2 s) fires it.
	it.Engine.SetNextFireForTest(id, time.Now().Add(-time.Second))

	select {
	case prompt := <-got:
		if !strings.HasPrefix(prompt, "[intention "+id+"]") {
			t.Fatalf("the turn must start with the fired intention, got %q", prompt)
		}
		if !strings.Contains(prompt, "re-run the eval suite") {
			t.Fatalf("the fired prompt must carry the statement, got %q", prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the poll loop never delivered the due time cue")
	}
	waitForTUI2Idle(t, sh)
	items := it.Store.List(false)
	if len(items) != 1 || items[0].ID != id || items[0].FireCount != 1 {
		t.Fatalf("the time cue must have fired exactly once, got %+v", items)
	}
}

// The wiring must live in runOpenTUI itself, right after the cron enqueue is
// installed on the shell: a helper nobody calls leaves stored intentions
// invisible again, and the engine must not be able to emit before the shell's
// own scheduler wiring is complete.
func TestOpenTUIWiresIntentionsIntoTheShellRegistry(t *testing.T) {
	body := runOpenTUIBody(t)
	cron := strings.Index(body, "installOpenTUICronEnqueue(sh, cronScheduler)")
	wire := strings.Index(body, "wireOpenTUIIntentions(sh, registry, workingDir)")
	if cron < 0 || wire < cron {
		t.Fatalf("runOpenTUI must call wireOpenTUIIntentions(sh, registry, workingDir) after installOpenTUICronEnqueue (cron at %d, wire at %d)", cron, wire)
	}
	if stopAt := strings.Index(body[wire:], "defer stop()"); stopAt < 0 || stopAt > 160 {
		t.Fatal("runOpenTUI must defer the engine's stop function next to the call")
	}
}

// D5 follow-up: the engine must stop the moment the UI loop ends - the first
// statement after `err := sh.Run()` is stop() (comments aside), ahead of the
// exit cleanup that tears the shell down - so a cue firing in the exit
// window is neither delivered to a closing shell nor marked fired for an
// emit that shell drops. The deferred stop next to the wiring stays for the
// early-return paths (Stop is idempotent).
func TestRunOpenTUIStopsTheIntentionsEngineRightAfterRun(t *testing.T) {
	body := runOpenTUIBody(t)
	run := "\n\terr := sh.Run()\n"
	at := strings.Index(body, run)
	if at < 0 {
		t.Fatal("runOpenTUI must call err := sh.Run()")
	}
	wire := strings.Index(body, "wireOpenTUIIntentions(sh, registry, workingDir)")
	if wire < 0 || wire > at {
		t.Fatal("the intentions engine must be wired before sh.Run()")
	}
	if stopAt := strings.Index(body[wire:at], "defer stop()"); stopAt < 0 || stopAt > 160 {
		t.Fatal("runOpenTUI must keep the deferred engine stop next to the wiring")
	}
	for _, line := range strings.Split(body[at+len(run):], "\n") {
		stmt := strings.TrimSpace(line)
		if stmt == "" || strings.HasPrefix(stmt, "//") {
			continue
		}
		if stmt != "stop()" {
			t.Fatalf("the first statement after err := sh.Run() must be stop() (the intentions engine), got %q", stmt)
		}
		return
	}
	t.Fatal("runOpenTUI has no statement after err := sh.Run()")
}

// runOpenTUIBody returns the source of runOpenTUI (up to the next top-level
// func) for the source pins.
func runOpenTUIBody(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	head := "func runOpenTUI("
	at := strings.Index(string(src), head)
	if at < 0 {
		t.Fatal("runOpenTUI not found")
	}
	body := string(src[at:])
	if end := strings.Index(body[len(head):], "\nfunc "); end > 0 {
		body = body[:end+len(head)]
	}
	return body
}
