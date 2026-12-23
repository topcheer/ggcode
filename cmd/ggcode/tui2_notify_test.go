package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/notify"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/webui"
	"github.com/topcheer/go-opentui/opentui"
)

// notifyRecorder is the fake sink: every completion / input-needed event is
// recorded with its timestamp and the settings it was evaluated against.
type notifyRecorder struct {
	mu     sync.Mutex
	events []notifyEvent
}

type notifyEvent struct {
	kind     string // "completion" or "input"
	at       time.Time
	mode     string
	failed   bool
	duration time.Duration
	summary  string
}

func (r *notifyRecorder) OnCompletion(cfg config.NotificationConfig, duration time.Duration, failed bool, summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, notifyEvent{kind: "completion", at: time.Now(), mode: cfg.EffectiveMode(), failed: failed, duration: duration, summary: summary})
}

func (r *notifyRecorder) OnInputNeeded(cfg config.NotificationConfig, summary string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, notifyEvent{kind: "input", at: time.Now(), mode: cfg.EffectiveMode(), summary: summary})
}

func (r *notifyRecorder) ofKind(kind string) []notifyEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []notifyEvent
	for _, e := range r.events {
		if e.kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// bellRecorder is the notify.Emitter fake: it records the real delivery calls
// (bell / desktop) so the mode and min_duration rules are tested through the
// production notify.Notifier rather than a stubbed sink.
type bellRecorder struct {
	mu      sync.Mutex
	bells   []time.Time
	desktop []string
}

func (b *bellRecorder) Bell() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bells = append(b.bells, time.Now())
}

func (b *bellRecorder) Desktop(title, body string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.desktop = append(b.desktop, title+"|"+body)
}

func (b *bellRecorder) counts() (int, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.bells), append([]string(nil), b.desktop...)
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

// liveConfig stands in for the *config.Config /notify mutates: in production
// the writes (UI thread) and the notifier's reads (UI thread) are serialized
// by the loop; here a mutex plays that role so -race sees the same ordering.
type liveConfig struct {
	mu sync.Mutex
	n  config.NotificationConfig
}

func newLiveConfig(mode string, minDuration int) *liveConfig {
	return &liveConfig{n: config.NotificationConfig{Mode: mode, MinDuration: minDuration}}
}

func (l *liveConfig) get() config.NotificationConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n
}

func (l *liveConfig) set(fn func(*config.NotificationConfig)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(&l.n)
}

func notifyBoolPtr(b bool) *bool { return &b }

// newTestNotifier builds a notifier whose settings closure reads live and
// whose input bell delay is the given short test delay.
func newTestNotifier(sink notifySink, live *liveConfig, delay time.Duration) (*tui2Notifier, *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	n := newTUI2Notifier(sink, live.get, nil, nil)
	n.now = clock.now
	n.bellDelay = func(config.NotificationConfig) time.Duration { return delay }
	return n, clock
}

// runTurn drives the TurnStarted / TurnFinished pair with a fixed duration.
func runTurn(n *tui2Notifier, clock *fakeClock, ran time.Duration, failed, canceled bool) {
	n.TurnStarted()
	clock.t = clock.t.Add(ran)
	n.TurnFinished(failed, canceled)
}

// Completion rules through the production notify.Notifier: mode gating,
// min_duration boundary (just below is silent, at/above rings), failure path.
func TestTUI2NotifierCompletionHonoursMode(t *testing.T) {
	tests := []struct {
		name      string
		mode      string
		minDur    int
		ran       time.Duration
		failed    bool
		wantBells int
	}{
		{name: "off is silent", mode: "off", ran: time.Hour, wantBells: 0},
		{name: "errors skips a success", mode: "errors", ran: time.Hour, wantBells: 0},
		{name: "errors rings on failure", mode: "errors", ran: 20 * time.Millisecond, failed: true, wantBells: 1},
		{name: "long is silent just below min_duration", mode: "long", minDur: 3, ran: 2999 * time.Millisecond, wantBells: 0},
		{name: "long rings at min_duration", mode: "long", minDur: 3, ran: 3 * time.Second, wantBells: 1},
		{name: "long rings above min_duration", mode: "long", minDur: 3, ran: 90 * time.Second, wantBells: 1},
		{name: "long rings on a fast failure", mode: "long", minDur: 3, ran: 20 * time.Millisecond, failed: true, wantBells: 1},
		{name: "all rings for a fast success", mode: "all", ran: 0, wantBells: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bells := &bellRecorder{}
			n, clock := newTestNotifier(notify.New(bells), newLiveConfig(tt.mode, tt.minDur), 0)
			runTurn(n, clock, tt.ran, tt.failed, false)
			gotBells, desktop := bells.counts()
			if gotBells != tt.wantBells {
				t.Fatalf("bells = %d, want %d", gotBells, tt.wantBells)
			}
			if len(desktop) != 0 {
				t.Fatalf("desktop = %v, want none (desktop off)", desktop)
			}
		})
	}
}

// Failure path carries the legacy failure summary and the measured duration;
// a success reads like the legacy notificationSummary.
func TestTUI2NotifierFailureRingsWithSummary(t *testing.T) {
	rec := &notifyRecorder{}
	n, clock := newTestNotifier(rec, newLiveConfig("errors", 0), 0)
	runTurn(n, clock, 2500*time.Millisecond, true, false)
	events := rec.ofKind("completion")
	if len(events) != 1 || !events[0].failed {
		t.Fatalf("completion events = %+v, want one failed completion", events)
	}
	if events[0].duration != 2500*time.Millisecond {
		t.Errorf("duration = %s, want 2.5s", events[0].duration)
	}
	if want := "Agent run failed with an error."; events[0].summary != want {
		t.Errorf("summary = %q, want %q", events[0].summary, want)
	}
	runTurn(n, clock, 65*time.Second, false, false)
	events = rec.ofKind("completion")
	if len(events) != 2 || events[1].failed {
		t.Fatalf("completion events = %+v, want a successful one after the failure", events)
	}
	if want := "Agent completed after 1m5s."; events[1].summary != want {
		t.Errorf("summary = %q, want %q", events[1].summary, want)
	}
}

// A run the user cancelled is silent (the legacy errMsg(context.Canceled) path
// never rang); a finish that never saw TurnStarted is measured as 0s.
func TestTUI2NotifierCanceledTurnIsSilent(t *testing.T) {
	rec := &notifyRecorder{}
	n, clock := newTestNotifier(rec, newLiveConfig("all", 0), 0)
	runTurn(n, clock, time.Hour, true, true)
	if got := len(rec.ofKind("completion")); got != 0 {
		t.Fatalf("cancelled run produced %d completion events, want 0", got)
	}
	n.TurnFinished(false, false)
	events := rec.ofKind("completion")
	if len(events) != 1 || events[0].duration != 0 {
		t.Fatalf("orphan finish = %+v, want one 0s completion", events)
	}
}

// Settings are live: read when the run finishes, so a /notify change between
// two runs changes the second run's behaviour (mode, min_duration, bell).
func TestTUI2NotifierSettingsReadLive(t *testing.T) {
	bells := &bellRecorder{}
	live := newLiveConfig("off", 0)
	n, clock := newTestNotifier(notify.New(bells), live, 0)
	runTurn(n, clock, time.Hour, false, false)
	if got, _ := bells.counts(); got != 0 {
		t.Fatalf("mode=off rang %d bells", got)
	}
	live.set(func(n *config.NotificationConfig) { n.Mode = "all" })
	runTurn(n, clock, time.Hour, false, false)
	if got, _ := bells.counts(); got != 1 {
		t.Fatalf("after /notify mode all: bells = %d, want 1", got)
	}
	live.set(func(n *config.NotificationConfig) { n.Mode, n.MinDuration = "long", 60 })
	runTurn(n, clock, 30*time.Second, false, false) // below the new threshold: silent
	runTurn(n, clock, 90*time.Second, false, false) // above: rings
	if got, _ := bells.counts(); got != 2 {
		t.Fatalf("after min_duration 60: bells = %d, want 2", got)
	}
	live.set(func(n *config.NotificationConfig) { n.Bell = notifyBoolPtr(false) })
	runTurn(n, clock, time.Hour, false, false)
	if got, _ := bells.counts(); got != 2 {
		t.Fatalf("after /notify bell off: bells = %d, want 2", got)
	}
}

const testBellDelay = 30 * time.Millisecond

func waitForEvents(t *testing.T, rec *notifyRecorder, kind string, want int) []notifyEvent {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ev := rec.ofKind(kind); len(ev) >= want {
			return ev
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d %s event(s); got %+v", want, kind, rec.ofKind(kind))
	return nil
}

// Input bell timing: nothing before the delay, exactly one ring after it while
// the dialog is still pending, and no repeat.
func TestTUI2NotifierInputBellRingsOnceAfterDelay(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("long", 0), testBellDelay)
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	time.Sleep(testBellDelay / 3)
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("rang %d time(s) before the delay", got)
	}
	events := waitForEvents(t, rec, "input", 1)
	if events[0].summary != "Approval needed: bash" {
		t.Errorf("summary = %q", events[0].summary)
	}
	time.Sleep(3 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 1 {
		t.Fatalf("input events = %d, want exactly 1", got)
	}
	n.Stop()
}

// Answered before the delay: the bell is cancelled and never rings. Answered
// after the ring: nothing further rings either.
func TestTUI2NotifierInputBellCancelledWhenAnswered(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), testBellDelay)
	n.InputNeeded(inputKindQuestion, "Question: Setup")
	n.InputAnswered()
	time.Sleep(4 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("answered before the delay still rang %d time(s)", got)
	}
	n.InputNeeded(inputKindQuestion, "Question: Setup")
	waitForEvents(t, rec, "input", 1)
	n.InputAnswered()
	time.Sleep(3 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 1 {
		t.Fatalf("input events after answer = %d, want 1", got)
	}
}

// Quit / exit cancels the pending bell: no ring after Stop, and nothing can be
// armed or rung afterwards.
func TestTUI2NotifierInputBellCancelledOnStop(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), testBellDelay)
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	n.Stop()
	time.Sleep(4 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("bell rang %d time(s) after Stop", got)
	}
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	time.Sleep(4 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("bell armed after Stop rang %d time(s)", got)
	}
	n.TurnFinished(false, false)
	if got := len(rec.ofKind("completion")); got != 0 {
		t.Fatalf("completion rang %d time(s) after Stop", got)
	}
}

// A second pending input re-arms the bell (approval A answered, approval B
// waiting) and each dialog rings at most once.
func TestTUI2NotifierInputBellRearmsForSecondInput(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), testBellDelay)
	n.InputNeeded(inputKindApproval, "Approval needed: A")
	waitForEvents(t, rec, "input", 1)
	n.InputAnswered()
	n.InputNeeded(inputKindApproval, "Approval needed: B")
	events := waitForEvents(t, rec, "input", 2)
	if events[1].summary != "Approval needed: B" {
		t.Errorf("second ring summary = %q", events[1].summary)
	}
	time.Sleep(3 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 2 {
		t.Fatalf("input events = %d, want 2", got)
	}
	n.Stop()
}

// The dialog must still be pending when the bell is due (legacy
// handleInputBellMsg): a dialog closed without a decision - the tui2 approval
// cleanup path never calls ApprovalResolved - stays silent.
func TestTUI2NotifierInputBellSilentWhenDialogClosed(t *testing.T) {
	rec := &notifyRecorder{}
	// pending is read on the timer goroutine: keep it atomic for -race.
	var pending int32 = 1
	live := newLiveConfig("all", 0)
	n := newTUI2Notifier(rec, live.get, nil, func() bool { return atomic.LoadInt32(&pending) == 1 })
	n.bellDelay = func(config.NotificationConfig) time.Duration { return testBellDelay }
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	atomic.StoreInt32(&pending, 0)
	time.Sleep(4 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("closed dialog still rang %d time(s)", got)
	}
}

// The ring is posted to the UI thread and dropped there if the answer was
// processed in between (the posted callback re-checks the generation).
func TestTUI2NotifierInputBellDroppedIfAnsweredBeforeUIRuns(t *testing.T) {
	rec := &notifyRecorder{}
	live := newLiveConfig("all", 0)
	posted := make(chan func(), 1)
	n := newTUI2Notifier(rec, live.get,
		func(fn func()) { posted <- fn }, nil)
	n.bellDelay = func(config.NotificationConfig) time.Duration { return testBellDelay }
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	var ring func()
	select {
	case ring = <-posted:
	case <-time.After(3 * time.Second):
		t.Fatal("timer did not post the ring")
	}
	n.InputAnswered() // the loop processes the answer first
	ring()            // then the stale ring
	if got := len(rec.ofKind("input")); got != 0 {
		t.Fatalf("stale ring reached the sink %d time(s)", got)
	}
}

// Mode is read at fire time (armed under "all", switched to "off" before the
// delay elapses: silent); the delay itself is read when armed (a negative
// input_bell_delay_sec disables the bell even if changed afterwards).
func TestTUI2NotifierInputBellSettingsLive(t *testing.T) {
	bells := &bellRecorder{}
	live := newLiveConfig("all", 0)
	n, _ := newTestNotifier(notify.New(bells), live, testBellDelay)
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	live.set(func(n *config.NotificationConfig) { n.Mode = "off" })
	time.Sleep(4 * testBellDelay)
	if got, _ := bells.counts(); got != 0 {
		t.Fatalf("mode=off at fire time still rang %d bell(s)", got)
	}

	live.set(func(n *config.NotificationConfig) { n.Mode, n.InputBellDelay = "all", -1 })
	n.bellDelay = inputBellDelay // production delay policy
	n.InputNeeded(inputKindApproval, "Approval needed: bash")
	live.set(func(n *config.NotificationConfig) { n.InputBellDelay = 1 })
	time.Sleep(4 * testBellDelay)
	if got, _ := bells.counts(); got != 0 {
		t.Fatalf("bell disabled at arm time rang %d bell(s)", got)
	}
	n.Stop()
}

func TestInputBellDelayPolicy(t *testing.T) {
	tests := []struct {
		cfg  config.NotificationConfig
		want time.Duration
	}{
		{config.NotificationConfig{}, 5 * time.Second},
		{config.NotificationConfig{InputBellDelay: 2}, 2 * time.Second},
		{config.NotificationConfig{InputBellDelay: 0}, 5 * time.Second},
		{config.NotificationConfig{InputBellDelay: -1}, 0},
	}
	for _, tt := range tests {
		if got := inputBellDelay(tt.cfg); got != tt.want {
			t.Errorf("inputBellDelay(%+v) = %s, want %s", tt.cfg, got, tt.want)
		}
	}
}

// The production constructor reads the live config and is nil-safe before the
// shell exists (the bridges are built before tui2.New).
func TestNewOpenTUINotifierBeforeShellExists(t *testing.T) {
	cfg := &config.Config{}
	cfg.Notifications = config.NotificationConfig{Mode: "errors", MinDuration: 7, InputBellDelay: -1}
	n := newOpenTUINotifier(cfg, func() *tui2.Shell { return nil })
	if got := n.settings(); got.EffectiveMode() != "errors" || got.MinDuration != 7 {
		t.Fatalf("settings = %+v, want the live config", got)
	}
	ran := false
	n.post(func() { ran = true })
	if ran {
		t.Fatal("post with no shell must drop the callback")
	}
	if n.pending() {
		t.Fatal("pending with no shell must report nothing pending")
	}
	n.InputNeeded(inputKindApproval, "x") // disabled delay: no timer
	n.TurnFinished(true, false)
	n.Stop()
}

// notifyTestBackend is the smallest tui2.Backend: a turn returns err at once
// unless runFn is set.
type notifyTestBackend struct {
	err   error
	runFn func(ctx context.Context, prompt string, req tui2.TurnRequest) error
}

func (b *notifyTestBackend) Info() tui2.SessionInfo {
	return tui2.SessionInfo{Model: "demo", Mode: "supervised"}
}

func (b *notifyTestBackend) RunTurn(ctx context.Context, prompt string, req tui2.TurnRequest) error {
	if b.runFn != nil {
		return b.runFn(ctx, prompt, req)
	}
	return b.err
}

func (b *notifyTestBackend) AllowToolAlways(string, string) string { return "" }

func (b *notifyTestBackend) AgentContext(context.Context, string) (*tui2.AgentContextSnapshot, error) {
	return nil, errors.New("unsupported")
}

// newNotifyShell builds a real shell on the opentui loop with the turn hooks
// runOpenTUI installs (tui2_open.go), so the tests drive
// Shell.startTurn -> runBackendTurn -> finishTurn and the real dialogs. The
// notifier's UI-thread post and pending check are the production closures.
func newNotifyShell(t *testing.T, backend tui2.Backend, notifier *tui2Notifier, extra func(*tui2.Options)) *tui2.Shell {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	opts := tui2.Options{
		App: app, SessionName: "notify", Backend: backend,
		OnTurnStart:    notifier.TurnStarted,
		OnTurnFinished: notifier.TurnFinished,
		OnTurnComplete: func() {},
		OnTurnError:    func(error) {},
	}
	if extra != nil {
		extra(&opts)
	}
	sh := tui2.New(opts)
	notifier.post = sh.Post
	notifier.pending = func() bool {
		open, _, _ := sh.ApprovalTimeline()
		return open || sh.HasPendingAskUser()
	}
	startTUI2App(t, app)
	t.Cleanup(notifier.Stop)
	return sh
}

// Real path: a turn that fails fast through Shell.finishTurn fires OnTurnError
// and OnTurnFinished but produces exactly one completion event (failed).
func TestTUI2NotifierShellTurnFailureProducesOneCompletionEvent(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), 0)
	n.now = time.Now // real timing on the real path
	sh := newNotifyShell(t, &notifyTestBackend{err: errors.New("401 invalid api key")}, n, nil)

	sh.SubmitExternal("hi")
	events := waitForEvents(t, rec, "completion", 1)
	time.Sleep(50 * time.Millisecond) // a duplicate would land here
	if got := len(rec.ofKind("completion")); got != 1 {
		t.Fatalf("completion events = %d, want exactly 1", got)
	}
	if !events[0].failed {
		t.Errorf("event = %+v, want failed", events[0])
	}
	if !sh.WaitTurnDone(2 * time.Second) {
		t.Error("turn did not finish")
	}
}

// Real path, success: the backend streams text and finishes cleanly; one
// completion event, not failed.
func TestTUI2NotifierShellTurnSuccessProducesOneCompletionEvent(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), 0)
	n.now = time.Now
	backend := &notifyTestBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req tui2.TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := newNotifyShell(t, backend, n, nil)
	sh.SubmitExternal("hi")
	events := waitForEvents(t, rec, "completion", 1)
	time.Sleep(50 * time.Millisecond)
	if got := len(rec.ofKind("completion")); got != 1 {
		t.Fatalf("completion events = %d, want exactly 1", got)
	}
	if events[0].failed {
		t.Errorf("event = %+v, want success", events[0])
	}
}

// Real path for the input bell: the approval modal opens through the shell,
// tui2ApprovalBridge arms the bell, it rings once while the modal waits and
// resolving the modal (ApprovalResolved) cancels it; a second approval
// answered before the delay never rings.
func TestTUI2NotifierShellApprovalBellThroughBridge(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), testBellDelay)
	n.now = time.Now
	decisions := make(chan permission.Decision, 2)
	backend := &notifyTestBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req tui2.TurnRequest) error {
		decisions <- req.OnApproval(ctx, "bash", `{"command":"ls"}`)
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	var sh *tui2.Shell
	bridge := &tui2ApprovalBridge{
		shell:  func() *tui2.Shell { return sh },
		broker: func() *tunnel.Broker { return nil },
	}
	sh = newNotifyShell(t, backend, n, func(o *tui2.Options) {
		o.ApprovalBridge = bridge
		o.OnInboxAdded, o.OnInboxResolved = inboxNotifyHooks(n)
	})

	sh.SubmitExternal("run ls")
	// The modal is up and unanswered: one ring after the delay, no repeat.
	events := waitForEvents(t, rec, "input", 1)
	if events[0].summary != "Approval needed: bash" {
		t.Errorf("summary = %q", events[0].summary)
	}
	time.Sleep(3 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 1 {
		t.Fatalf("input events = %d, want exactly 1 while the modal waits", got)
	}
	if !sh.ResolveCurrentApproval(permission.Allow, false) {
		t.Fatal("approval did not resolve")
	}
	if d := <-decisions; d != permission.Allow {
		t.Fatalf("decision = %v", d)
	}
	waitForEvents(t, rec, "completion", 1)
	time.Sleep(2 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 1 {
		t.Fatalf("input events after the answer = %d, want 1", got)
	}

	// Second approval, answered before the delay: silent.
	sh.SubmitExternal("run ls again")
	waitForApproval(t, sh)
	if !sh.ResolveCurrentApproval(permission.Deny, false) {
		t.Fatal("second approval did not resolve")
	}
	if d := <-decisions; d != permission.Deny {
		t.Fatalf("decision = %v", d)
	}
	time.Sleep(4 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 1 {
		t.Fatalf("input events = %d, want 1 (second approval answered before the delay must not ring)", got)
	}
	waitForEvents(t, rec, "completion", 2)
}

// Real path for questions: the ask_user dialog opens (its inbox item arms the
// bell through inboxNotifyHooks), rings once while pending, and the resolved
// item cancels it.
func TestTUI2NotifierShellAskUserBellThroughBridge(t *testing.T) {
	rec := &notifyRecorder{}
	n, _ := newTestNotifier(rec, newLiveConfig("all", 0), testBellDelay)
	n.now = time.Now
	bridge := &tui2AskUserBridge{
		im:     newTUI2IMMirror(nil, "en"),
		broker: func() *tunnel.Broker { return nil },
		webui:  func() *webui.TUIChatBridge { return nil },
	}
	var sh *tui2.Shell
	bridge.shell = func() *tui2.Shell { return sh }
	sh = newNotifyShell(t, &notifyTestBackend{}, n, func(o *tui2.Options) {
		o.OnAskUserQuestion = bridge.Asked
		o.OnAskUserResolved = bridge.Resolved
		o.OnInboxAdded, o.OnInboxResolved = inboxNotifyHooks(n)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	answered := make(chan struct{})
	go func() {
		_, _ = sh.RequestAskUser(ctx, askUserRequest("Setup"))
		close(answered)
	}()
	waitForAskUser(t, sh)
	events := waitForEvents(t, rec, "input", 1)
	if events[0].summary != "Question: Setup" {
		t.Errorf("summary = %q", events[0].summary)
	}
	id, _, ok := sh.PendingAskUser()
	if !ok || id == "" {
		t.Fatal("questionnaire id missing")
	}
	sh.ResolveAskUserRemote(id, toolpkg.AskUserResponse{Status: toolpkg.AskUserStatusCancelled})
	<-answered
	time.Sleep(4 * testBellDelay)
	if got := len(rec.ofKind("input")); got != 1 {
		t.Fatalf("input events = %d, want exactly 1", got)
	}
}

func askUserRequest(title string) toolpkg.AskUserRequest {
	return toolpkg.AskUserRequest{Title: title, Questions: []toolpkg.AskUserQuestion{{ID: "q", Title: title, Prompt: "Which?", Kind: toolpkg.AskUserKindSingle}}}
}

func waitForApproval(t *testing.T, sh *tui2.Shell) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if open, _, _ := sh.ApprovalTimeline(); open {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("approval dialog did not open")
}

func waitForAskUser(t *testing.T, sh *tui2.Shell) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, ok := sh.PendingAskUser(); ok {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("questionnaire did not open")
}
