package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/notify"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Notifications for the opentui frontend (tui2-retirement S1#67, S1#68,
// S3#15, S6#59; PR-N). The legacy TUI rang its bell from the bubbletea
// handlers (the legacy update_done.go handleAgentDoneMsg / handleErrMsg and
// update_approval.go scheduleInputBell / handleInputBellMsg - that TUI was
// deleted in v1.3.311, see docs/reviews/tui2-retirement/); tui2
// only had the /notify settings editor, so the config was saved and never read.
//
// One event source: runOpenTUI owns a tui2Notifier and the shell hooks call
//   - TurnStarted / TurnFinished from OnTurnStart / OnTurnFinished (every
//     outcome of Shell.finishTurn goes through exactly one such pair): the
//     completion bell + desktop notification per notifications.mode and
//     min_duration, on success and on failure, like notify.OnCompletion;
//   - InputNeeded / InputAnswered from inboxNotifyHooks, the unified inbox
//     subscription (tui2 U2): a delayed "ggcode: input needed" ring
//     input_bell_delay after an approval or ask_user item is filed (exactly
//     when its dialog starts waiting), cancelled when that item resolves -
//     answered, submitted, closed or the shell quits.
//
// Mode, bell and desktop are read when a notification fires, the input bell
// delay when it is armed (as legacy scheduleInputBell does), all from the live
// config /notify mutates, so changes apply without a restart. The rules
// themselves live in internal/notify; this file only decides when to call it.
// There is no diff-confirm dialog in tui2 (edits are gated by the approval
// modal), so the legacy DiffConfirmMsg bell is covered by the approval kind.

// notifySink is the part of *notify.Notifier the shell wiring needs; tests
// inject a recorder.
type notifySink interface {
	OnCompletion(cfg config.NotificationConfig, duration time.Duration, failed bool, summary string)
	OnInputNeeded(cfg config.NotificationConfig, summary string)
}

// Kinds of pending input, for the debug log and the tests.
const (
	inputKindApproval = "approval"
	inputKindQuestion = "question"
)

type tui2Notifier struct {
	sink     notifySink
	settings func() config.NotificationConfig
	// post runs fn on the UI thread (Shell.Post); nil runs it inline.
	post func(fn func())
	// pending reports from a non-UI goroutine whether an approval or
	// questionnaire dialog is still open. It is the legacy handleInputBellMsg
	// guard: a bell that outlived its dialog (closed without a decision, nav
	// cleared) must stay silent.
	pending func() bool
	// bellDelay is the input bell delay for a config: input_bell_delay_sec in
	// production (<= 0 disables the input bell), a few milliseconds in tests.
	bellDelay func(config.NotificationConfig) time.Duration
	now       func() time.Time

	mu        sync.Mutex
	turnStart time.Time
	timer     *time.Timer
	// gen identifies the currently armed bell: every arm, answer or stop bumps
	// it, so a timer that already fired but has not rung yet is recognised as
	// stale.
	gen     uint64
	stopped bool
}

func newTUI2Notifier(sink notifySink, settings func() config.NotificationConfig, post func(fn func()), pending func() bool) *tui2Notifier {
	if sink == nil {
		sink = notify.New(nil)
	}
	if settings == nil {
		settings = func() config.NotificationConfig { return config.NotificationConfig{} }
	}
	if post == nil {
		post = func(fn func()) { fn() }
	}
	return &tui2Notifier{
		sink:      sink,
		settings:  settings,
		post:      post,
		pending:   pending,
		bellDelay: inputBellDelay,
		now:       time.Now,
	}
}

// newOpenTUINotifier builds the notifier runOpenTUI owns. The shell is
// resolved at call time because the bridges that reference it are built before
// tui2.New.
func newOpenTUINotifier(cfg *config.Config, shell func() *tui2.Shell) *tui2Notifier {
	return newTUI2Notifier(notify.New(nil),
		func() config.NotificationConfig {
			if cfg == nil {
				return config.NotificationConfig{}
			}
			return cfg.Notifications
		},
		func(fn func()) { shell().Post(fn) },
		func() bool {
			sh := shell()
			open, _, _ := sh.ApprovalTimeline()
			return open || sh.HasPendingAskUser()
		})
}

// inputBellDelay mirrors legacy scheduleInputBell: input_bell_delay_sec
// (default 5); a negative value disables the input bell entirely.
func inputBellDelay(cfg config.NotificationConfig) time.Duration {
	sec := cfg.EffectiveInputBellDelay()
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

// TurnStarted records when the run began (OnTurnStart); the completion
// notification is measured from here like the legacy runStartTime.
func (n *tui2Notifier) TurnStarted() {
	n.mu.Lock()
	n.turnStart = n.now()
	n.mu.Unlock()
}

// TurnFinished is the completion event of one run (OnTurnFinished). A
// cancelled run is silent - the user stopped it themselves, and the legacy
// errMsg(context.Canceled) path never rang either; failures ring like
// successes.
func (n *tui2Notifier) TurnFinished(failed, canceled bool) {
	n.mu.Lock()
	if n.stopped {
		n.mu.Unlock()
		return
	}
	start := n.turnStart
	n.turnStart = time.Time{}
	n.mu.Unlock()
	if canceled {
		return
	}
	var ran time.Duration
	if !start.IsZero() {
		if ran = n.now().Sub(start); ran < 0 {
			ran = 0
		}
	}
	cfg := n.settings()
	debug.Log("tui2", "notify: run finished failed=%v after %s (mode=%s)", failed, ran.Round(time.Second), cfg.EffectiveMode())
	n.sink.OnCompletion(cfg, ran, failed, completionSummary(ran, failed))
}

// InputNeeded arms the delayed input bell for a dialog that just started
// waiting (inputKindApproval or inputKindQuestion). Re-arming replaces a
// pending bell, so one dialog never rings twice.
func (n *tui2Notifier) InputNeeded(kind, summary string) {
	n.mu.Lock()
	if n.stopped {
		n.mu.Unlock()
		return
	}
	n.gen++
	gen := n.gen
	n.stopTimerLocked()
	delay := n.bellDelay(n.settings())
	if delay <= 0 {
		n.mu.Unlock()
		debug.Log("tui2", "notify: input bell disabled (%s pending)", kind)
		return
	}
	n.timer = time.AfterFunc(delay, func() { n.fireInputBell(gen, kind, summary) })
	n.mu.Unlock()
	debug.Log("tui2", "notify: input bell armed in %s (%s pending)", delay, kind)
}

// InputAnswered cancels the pending input bell: the dialog was answered,
// cancelled or closed. A no-op when nothing is armed.
func (n *tui2Notifier) InputAnswered() {
	n.mu.Lock()
	n.gen++
	n.stopTimerLocked()
	n.mu.Unlock()
}

// inboxNotifyHooks is the unified inbox subscription (tui2 U2): an approval
// or ask_user item being filed arms the delayed input bell, its resolution
// - by a decision, a submit, a cancel or the dialog closing - cancels it, so
// an item resolved before the delay never rings. The other kinds never ring
// (LAN messages and results are glanceable; the badge and /inbox carry
// them). The bridges no longer call the bell themselves: the store is the
// one event source, and its items are filed exactly when the dialog opens.
func inboxNotifyHooks(n *tui2Notifier) (added func(tui2.InboxItem), resolved func(tui2.InboxItem)) {
	kindOf := func(k tui2.InboxKind) (string, bool) {
		switch k {
		case tui2.InboxApproval:
			return inputKindApproval, true
		case tui2.InboxAskUser:
			return inputKindQuestion, true
		}
		return "", false
	}
	added = func(it tui2.InboxItem) {
		if kind, ok := kindOf(it.Kind); ok {
			n.InputNeeded(kind, it.Title)
		}
	}
	resolved = func(it tui2.InboxItem) {
		if _, ok := kindOf(it.Kind); ok {
			n.InputAnswered()
		}
	}
	return added, resolved
}

// openTUINotifyChange is the host's /notify (OnNotifyChange) for the home shell
// and every seat (tui2_open.go, peer_seat_hooks.go): bare, it reports the live
// settings; otherwise every field is applied to the config the notifier reads
// when it fires (no restart) and the file is saved once at the end.
func openTUINotifyChange(cfg *config.Config, arg string) (string, error) {
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		n := cfg.Notifications
		bell := "off"
		if n.ShouldBell() {
			bell = "on"
		}
		desktop := "off"
		if n.Desktop {
			desktop = "on"
		}
		return fmt.Sprintf("Notification settings:\n  mode: %s\n  bell: %s\n  desktop: %s\n  min_duration_sec: %d\n\nUsage: /notify mode <all|long|errors|off> | bell <on|off> | desktop <on|off> | min_duration <seconds>", n.EffectiveMode(), bell, desktop, n.EffectiveMinDuration()), nil
	}
	changed := false
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "mode":
			if i+1 >= len(fields) {
				return "", fmt.Errorf("usage: /notify mode <all|long|errors|off>")
			}
			val := fields[i+1]
			if val != "all" && val != "long" && val != "errors" && val != "off" {
				return "", fmt.Errorf("invalid notification mode %q", val)
			}
			cfg.Notifications.Mode = val
			changed = true
			i++
		case "bell", "desktop":
			if i+1 >= len(fields) {
				return "", fmt.Errorf("usage: /notify %s <on|off>", fields[i])
			}
			on := strings.EqualFold(fields[i+1], "on") || strings.EqualFold(fields[i+1], "true")
			if fields[i] == "bell" {
				cfg.Notifications.Bell = &on
			} else {
				cfg.Notifications.Desktop = on
			}
			changed = true
			i++
		case "min_duration":
			if i+1 >= len(fields) {
				return "", fmt.Errorf("usage: /notify min_duration <seconds>")
			}
			sec, err := strconv.Atoi(fields[i+1])
			if err != nil || sec < 0 {
				return "", fmt.Errorf("invalid seconds value %q", fields[i+1])
			}
			cfg.Notifications.MinDuration = sec
			changed = true
			i++
		default:
			return "", fmt.Errorf("unknown notification setting %q", fields[i])
		}
	}
	if changed {
		if err := cfg.Save(); err != nil {
			return "", err
		}
	}
	return "Notification settings updated.", nil
}

// Stop cancels everything: the shell's event loop has returned (quit, SIGHUP
// graceful quit, restart), so no bell may ring afterwards.
func (n *tui2Notifier) Stop() {
	n.mu.Lock()
	n.stopped = true
	n.gen++
	n.stopTimerLocked()
	n.mu.Unlock()
}

// fireInputBell runs on the timer goroutine when the delay elapsed. The dialog
// must still be open (legacy handleInputBellMsg). The settings are read and
// the bell rung on the UI thread, where /notify writes the config and where
// an answer the loop processed in between is visible (generation re-check).
func (n *tui2Notifier) fireInputBell(gen uint64, kind, summary string) {
	n.mu.Lock()
	if n.stopped || gen != n.gen {
		n.mu.Unlock()
		return
	}
	n.timer = nil
	n.mu.Unlock()
	if n.pending != nil && !n.pending() {
		debug.Log("tui2", "notify: input bell skipped, %s no longer pending", kind)
		return
	}
	n.post(func() {
		n.mu.Lock()
		stale := n.stopped || gen != n.gen
		n.mu.Unlock()
		if stale {
			return
		}
		cfg := n.settings()
		debug.Log("tui2", "notify: input needed (%s, mode=%s)", kind, cfg.EffectiveMode())
		n.sink.OnInputNeeded(cfg, summary)
	})
}

func (n *tui2Notifier) stopTimerLocked() {
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
}

// completionSummary is the desktop notification body (legacy
// notificationSummary, without the tool count the hook does not carry).
func completionSummary(ran time.Duration, failed bool) string {
	if failed {
		return "Agent run failed with an error."
	}
	return fmt.Sprintf("Agent completed after %s.", ran.Round(time.Second))
}
