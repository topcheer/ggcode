package tui2

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

// The palette's "Quit ggcode" entry must take Shell.Quit, the one graceful-exit
// path shared by Ctrl+Q, /quit and SIGHUP: the in-flight turn is cancelled first
// so the runtime's exit cleanup (WaitTurnDone, then the final session sync)
// completes within its grace period. It used to bind app.Quit directly, which
// stopped the loop while the agent goroutine kept writing to the session.
func TestPaletteQuitCancelsRun(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	cancelled := make(chan struct{}, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		cancelled <- struct{}{}
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "palette-quit", Backend: backend})
	errCh := make(chan error, 1)
	go func() { errCh <- sh.Run() }()
	select {
	case <-app.Ready():
	case err := <-errCh:
		t.Fatalf("app exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("app not ready")
	}
	t.Cleanup(func() { app.Quit() })
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "long task")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	// Open the palette and run its quit entry on the UI thread, exactly as
	// runSelectedPalette does. cancelRequested is read in the same callback:
	// CancelRun sets it synchronously, and the loop is gone afterwards.
	cancelRequested := uiEval(t, app, func() bool {
		sh.OpenPalette()
		sh.runPalette("app.quit")
		return sh.cancelRequested
	})
	if !cancelRequested {
		t.Fatal("palette quit must go through Shell.Quit and cancel the running turn")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("palette quit did not cancel the running turn")
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the palette quit")
	}
	// Ordering note as in TestRequestQuitCancelsRunAndStopsLoop: whether
	// finishTurn ran before the loop stopped is not deterministic.
	if !sh.WaitTurnDone(2 * time.Second) {
		t.Fatal("WaitTurnDone did not observe the cancelled turn returning")
	}
}

// blockingBackend is a fake whose every turn blocks until its context is
// cancelled, counting runs and recording prompts.
type blockingBackend struct {
	fakeBackend
	runs    atomic.Int32
	mu      sync.Mutex
	prompts []string
}

func newBlockingBackend() *blockingBackend {
	b := &blockingBackend{}
	b.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		b.runs.Add(1)
		b.mu.Lock()
		b.prompts = append(b.prompts, prompt)
		b.mu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	return b
}

func (b *blockingBackend) promptsSnapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.prompts...)
}

// waitRunInProgressToast waits until the newest toast is the running guard's.
func waitRunInProgressToast(t *testing.T, app *opentui.App, sh *Shell, what string) {
	t.Helper()
	waitForUI(t, app, what+" refused with the running toast", func() bool {
		h := sh.toastHistorySnapshot()
		return len(h) > 0 && strings.Contains(h[0].Message, "Run in progress")
	})
}

// /init is dispatched before Submit's running check (shell.go Submit) and used
// to call startTurn unconditionally: a second concurrent turn whose
// startTurnAs overwrote s.cancel and activeTurn, dropping the first turn's
// finish. It must refuse like /retry, /regen and /branch do.
func TestInitSlashRefusedWhileRunning(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := newBlockingBackend()
	var initCalls atomic.Int32
	sh := New(Options{
		App: app, SessionName: "init-guard", Backend: backend,
		OnInitProject: func() (string, error) {
			initCalls.Add(1)
			return "Analyze this repository and write AGENTS.md", nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "first")
	waitForUI(t, app, "turn running", func() bool { return sh.running })
	firstTurn := uiEval(t, app, func() int64 { return sh.activeTurn.Load() })

	typeAndEnter(sim, "/init")
	waitRunInProgressToast(t, app, sh, "/init")
	if got := initCalls.Load(); got != 0 {
		t.Fatalf("/init must be refused while a turn runs; OnInitProject called %d time(s)", got)
	}
	if got := uiEval(t, app, func() int64 { return sh.activeTurn.Load() }); got != firstTurn {
		t.Fatalf("/init started a second turn: activeTurn %d, want %d", got, firstTurn)
	}
	if n := sh.queuedCount(); n != 0 {
		t.Fatalf("/init must not be queued as a follow-up either, queued = %d", n)
	}
	if echoed := uiEval(t, app, func() bool {
		return strings.Contains(strings.Join(entriesText(sh), "\n"), "/init")
	}); echoed {
		t.Fatal("/init must not be echoed into the transcript while refused")
	}

	// Cancelling the first turn must not start anything else either.
	uiEval(t, app, func() bool { sh.CancelRun(); return true })
	waitForUI(t, app, "cancelled turn settles", func() bool { return !sh.running })
	if got := backend.runs.Load(); got != 1 {
		t.Fatalf("backend ran %d time(s), want exactly the first turn", got)
	}

	// Idle, /init starts its turn as before.
	typeAndEnter(sim, "/init")
	waitForUI(t, app, "idle /init starts a turn", func() bool { return initCalls.Load() == 1 && sh.running })
	if got := backend.runs.Load(); got != 2 {
		t.Fatalf("idle /init must start a turn: backend ran %d time(s), want 2", got)
	}
}

// /branch-switch is a slash command, so it runs before Submit's running check.
// The in-list path was covered by selectSession's own guard, but the direct
// OnSessionSelect call for a branch outside the sidebar list (and the branches
// panel's selection) would DetachSession + ag.Clear() under a running backend.
func TestBranchSwitchRefusedWhileRunning(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := newBlockingBackend()
	var mu sync.Mutex
	var opened []string
	selects := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), opened...)
	}
	sh := New(Options{
		App: app, SessionName: "orig", Backend: backend,
		Sessions:        []SessionSummary{{ID: "orig", Title: "Original"}, {ID: "listed", Title: "Listed"}},
		ActiveSessionID: "orig",
		OnSessionBranches: func() []BranchInfo {
			return []BranchInfo{{ID: "child", Title: "Child branch", Detail: "forked at msg 4", Relation: "child"}}
		},
		OnSessionSelect: func(id string) error {
			mu.Lock()
			opened = append(opened, id)
			mu.Unlock()
			return nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	assertRefused := func(what string) {
		t.Helper()
		waitRunInProgressToast(t, app, sh, what)
		if got := selects(); len(got) != 0 {
			t.Fatalf("%s must not switch sessions while a turn runs; OnSessionSelect got %v", what, got)
		}
		if got := uiEval(t, app, func() string { return sh.activeSess }); got != "orig" {
			t.Fatalf("%s moved the active session to %q", what, got)
		}
		if got := backend.runs.Load(); got != 1 {
			t.Fatalf("%s disturbed the running turn: backend ran %d time(s)", what, got)
		}
	}

	typeAndEnter(sim, "first")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	// Direct path: the branch is not in the sidebar list.
	typeAndEnter(sim, "/branch-switch child")
	assertRefused("/branch-switch <unlisted>")

	// In-list path: selectSession's guard and the new one agree.
	typeAndEnter(sim, "/branch-switch listed")
	assertRefused("/branch-switch <listed>")

	// Panel path: the branches panel opens during a run; its selection must be
	// refused too, and the panel stays open for the user to back out.
	typeAndEnter(sim, "/branches")
	waitForUI(t, app, "branches panel open", func() bool { return sh.branchesPanel != nil })
	uiEval(t, app, func() bool {
		sh.switchBranchFromPanel(sh.branchesPanel, widgets.SelectItem{ID: "child", Label: "Child branch"})
		return true
	})
	assertRefused("branches panel selection")
	if open := uiEval(t, app, func() bool { return sh.branchesPanel != nil }); !open {
		t.Fatal("a refused panel selection must leave the branches panel open")
	}
	uiEval(t, app, func() bool {
		if sh.branchesPanel != nil {
			sh.branchesPanel.close()
		}
		return true
	})

	// Idle again: the same direct switch goes through.
	uiEval(t, app, func() bool { sh.CancelRun(); return true })
	waitForUI(t, app, "cancelled turn settles", func() bool { return !sh.running })
	uiEval(t, app, func() bool { sh.switchBranchByID("child"); return true })
	if got := selects(); len(got) != 1 || got[0] != "child" {
		t.Fatalf("idle /branch-switch must switch, OnSessionSelect got %v", got)
	}
}

// sessionQueueFixture drives one cancelled turn, then completing turns.
type sessionQueueFixture struct {
	backend *fakeBackend
	runs    atomic.Int32
	mu      sync.Mutex
	prompts []string
}

func (f *sessionQueueFixture) recordedPrompts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.prompts...)
}

// newTwoSessionShell builds sessions "a" (active) and "b" whose first turn
// blocks until cancelled and whose later turns complete at once.
func newTwoSessionShell(t *testing.T) (*Shell, *opentui.App, tcell.SimulationScreen, *sessionQueueFixture) {
	t.Helper()
	fx := &sessionQueueFixture{backend: &fakeBackend{}}
	fx.backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if n := fx.runs.Add(1); n == 1 {
			<-ctx.Done()
			return ctx.Err()
		}
		fx.mu.Lock()
		fx.prompts = append(fx.prompts, prompt)
		fx.mu.Unlock()
		return nil
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "a", Backend: fx.backend,
		Sessions:        []SessionSummary{{ID: "a", Title: "Session A"}, {ID: "b", Title: "Session B"}},
		ActiveSessionID: "a",
		OnSessionSelect: func(string) error { return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// Turn 1: cancelled with a hidden cron prompt queued behind it.
	typeAndEnter(sim, "first")
	waitForUI(t, app, "turn running", func() bool { return sh.running })
	sh.SubmitCronJob("scheduled digest", true, CronTurnInfo{})
	waitForUI(t, app, "hidden prompt queued", func() bool { return sh.queuedCount() == 1 })
	if stamped := uiEval(t, app, func() string {
		sh.queuedMu.Lock()
		defer sh.queuedMu.Unlock()
		return sh.queued[0].session
	}); stamped != "a" {
		t.Fatalf("hidden prompt must be stamped with the queuing session, got %q", stamped)
	}
	uiEval(t, app, func() bool { sh.CancelRun(); return true })
	waitForUI(t, app, "cancelled turn settles", func() bool { return !sh.running })
	if n := sh.queuedCount(); n != 1 {
		t.Fatalf("hidden prompt must survive the cancel (pinned behaviour), queued = %d", n)
	}
	return sh, app, sim, fx
}

// A hidden (scheduler-written) prompt survives a cancel by design, but it
// belongs to the session it was queued in: after a session switch it must not
// fire in the new session's next turn, nor persist there.
func TestHiddenQueueDoesNotCrossSessions(t *testing.T) {
	sh, app, sim, fx := newTwoSessionShell(t)
	if ok := uiEval(t, app, func() bool { return sh.SelectSession("b") }); !ok {
		t.Fatal("switch to session b failed")
	}
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "hello turn finished in session b", func() bool { return !sh.running && fx.runs.Load() == 2 })
	if n := sh.queuedCount(); n != 0 {
		t.Fatalf("session a's hidden prompt must be dropped at session b's turn boundary, queued = %d", n)
	}
	for _, p := range fx.recordedPrompts() {
		if strings.Contains(p, "scheduled digest") {
			t.Fatalf("session a's scheduled prompt ran in session b: %q", p)
		}
	}
	if fired := uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "firing (") && !strings.Contains(e.Text, "(queued)") {
				return true
			}
		}
		return false
	}); fired {
		t.Fatal("the stale scheduled prompt must not be announced as firing in session b")
	}
}

// The drop is session-scoped only: in the session it was queued in, the
// surviving hidden prompt still fires at the next turn boundary, as before.
func TestHiddenQueueFiresInItsOwnSession(t *testing.T) {
	sh, app, sim, fx := newTwoSessionShell(t)
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "hello then the queued prompt ran", func() bool { return !sh.running && fx.runs.Load() == 3 })
	if n := sh.queuedCount(); n != 0 {
		t.Fatalf("queue must be drained after the queued prompt ran, queued = %d", n)
	}
	var saw bool
	for _, p := range fx.recordedPrompts() {
		if strings.Contains(p, "scheduled digest") {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("the hidden prompt must still fire in its own session; backend got %v", fx.recordedPrompts())
	}
}

// Mirror pin for the never-drop invariant in startNextQueued: the stale
// filter drops only entries STAMPED with another session. An entry queued
// while no session was active has no stamp (queuedPrompt.session == "") and
// must survive the same turn boundary and still be delivered. The two tests
// above pin the stamped half; a mutation that dropped unstamped entries too
// passed the whole suite before this one.
func TestUnstampedQueueEntriesSurviveSessionSwitch(t *testing.T) {
	sh, app, sim, fx := newTwoSessionShell(t)
	// Two unstamped entries behind the stamped hidden prompt: a hidden
	// (scheduler-style) one and a visible follow-up row, both unscoped.
	row := uiEval(t, app, func() *Entry {
		row := sh.appendEntry(&Entry{Kind: EntryUser, Text: "unstamped follow-up", Queued: true}, true)
		sh.queued = append(sh.queued,
			queuedPrompt{text: "unstamped digest", hidden: true},
			queuedPrompt{text: "unstamped follow-up", entry: row})
		return row
	})
	for i, q := range uiEval(t, app, func() []queuedPrompt {
		sh.queuedMu.Lock()
		defer sh.queuedMu.Unlock()
		return append([]queuedPrompt(nil), sh.queued...)
	}) {
		want := ""
		if i == 0 {
			want = "a" // the hidden prompt newTwoSessionShell queued in session a
		}
		if q.session != want {
			t.Fatalf("queued entry %d stamped %q, want %q", i, q.session, want)
		}
	}
	if ok := uiEval(t, app, func() bool { return sh.SelectSession("b") }); !ok {
		t.Fatal("switch to session b failed")
	}
	typeAndEnter(sim, "hello")
	// Session b's turn boundary drops the stamped entry, then promotes the two
	// unstamped ones in order as turns 3 and 4.
	waitForUI(t, app, "unstamped entries delivered after the switch", func() bool { return !sh.running && fx.runs.Load() == 4 })
	if n := sh.queuedCount(); n != 0 {
		t.Fatalf("both unstamped entries must have been delivered, queued = %d", n)
	}
	if uiEval(t, app, func() bool { return row.Queued || row.Cancelled }) {
		t.Fatal("the unstamped visible row must be delivered, not left queued or cancelled")
	}
	var sawDigest, sawFollowUp bool
	for _, p := range fx.recordedPrompts() {
		if strings.Contains(p, "scheduled digest") {
			t.Fatalf("the stamped entry must still be dropped in session b: %q", p)
		}
		sawDigest = sawDigest || strings.Contains(p, "unstamped digest")
		sawFollowUp = sawFollowUp || strings.Contains(p, "unstamped follow-up")
	}
	if !sawDigest || !sawFollowUp {
		t.Fatalf("unstamped entries not delivered: digest=%v follow-up=%v; backend got %q", sawDigest, sawFollowUp, fx.recordedPrompts())
	}
}
