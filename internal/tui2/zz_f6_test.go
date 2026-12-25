package tui2

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// The queued-count strings that stayed English after F5 (F6): the F4 suffix
// statusDisplay appends to a literal status ("Thinking… · 1 queued"), the
// toast pushed when a prompt is queued behind a running turn ("Queued · N
// waiting") and the header hint ("ctrl+p commands · N queued"). Each is a
// catalog key now. The suffix and the hint render the count at draw time -
// SetLanguage rebuilds the hint, so a live /lang switch re-renders it with the
// status line. A toast is a one-shot event (shown for three seconds, then kept
// as pushed in the notification history), so it is translated at emit time in
// the current language and keeps that language. Mutations: revert the suffix
// to the English sentence -> RED at the ja in-flight leg; revert the toast to
// the English sentence -> RED at the zh / ja toast legs; revert the hint to
// the English Sprintf -> RED at every non-English hint leg; drop the
// SetLanguage refresh -> RED at the live-switch hint leg.
func TestQueuedCountStringsFollowALiveLanguageSwitch(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	// Every turn parks on its own gate so each in-flight state is observable.
	gates := map[string]chan struct{}{
		"first":  make(chan struct{}),
		"second": make(chan struct{}),
		"third":  make(chan struct{}),
	}
	var rmu sync.Mutex
	released := map[string]bool{}
	letFinish := func(name string) {
		rmu.Lock()
		defer rmu.Unlock()
		if !released[name] {
			released[name] = true
			close(gates[name])
		}
	}
	letAllFinish := func() {
		for _, name := range []string{"first", "second", "third"} {
			letFinish(name)
		}
	}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		select {
		case <-gates[prompt]:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	var persisted []string
	sh := New(Options{App: app, SessionName: "queued-counts-lang", Backend: backend, Language: "zh",
		OnLanguageChange: func(lang string) error { persisted = append(persisted, lang); return nil }})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the parked turns
	// must not keep the backend goroutine alive past Quit.
	defer letAllFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	type line struct{ raw, text string }
	read := func() line {
		return uiEval(t, app, func() line { return line{raw: sh.statusRaw, text: sh.statusText.Value} })
	}
	hint := func() string { return uiEval(t, app, func() string { return sh.headerHint.Value }) }
	lastToast := func() string {
		return uiEval(t, app, func() string {
			if h := sh.toastHistorySnapshot(); len(h) > 0 {
				return h[0].Message
			}
			return ""
		})
	}
	started := func(n int) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(prompts) == n
		}
	}
	const (
		toastKey = "Queued \u00b7 %d waiting"
		hintKey  = "ctrl+p commands \u00b7 %d queued"
	)
	suffix := func(lang string, n int) string {
		if lang == "en" {
			return fmt.Sprintf(statusQueuedSuffixKey, n)
		}
		return fmt.Sprintf(langCatalog(lang)[statusQueuedSuffixKey], n)
	}

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })
	// zh: the toast is translated at emit time and the hint renders the
	// count into the translated key.
	if got, want := lastToast(), fmt.Sprintf(zhUIStrings[toastKey], 1); got != want {
		t.Fatalf("queued toast in zh = %q, want %q", got, want)
	}
	if got, want := hint(), fmt.Sprintf(zhUIStrings[hintKey], 1); got != want {
		t.Fatalf("header hint with one queued in zh = %q, want %q", got, want)
	}

	// The live switch (what /lang and the tunnel call): the status line (F5)
	// and the hint (F6) re-render; the toast already pushed keeps the language
	// it was shown in - it is an event, not a drawn widget.
	uiEval(t, app, func() bool { sh.SetLanguage("ja"); return true })
	if got, want := read(), (line{raw: statusWaitingKey, text: fmt.Sprintf(jaUIStrings[statusWaitingKey], 1)}); got != want {
		t.Fatalf("one queued after the switch to ja = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	if got, want := hint(), fmt.Sprintf(jaUIStrings[hintKey], 1); got != want {
		t.Fatalf("header hint after the switch to ja = %q, want %q", got, want)
	}
	if got, want := lastToast(), fmt.Sprintf(zhUIStrings[toastKey], 1); got != want {
		t.Fatalf("pushed toast after the switch = %q, want the zh emit-time text %q", got, want)
	}
	// A toast pushed after the switch is in the new language.
	typeAndEnter(sim, "third")
	waitForUI(t, app, "third queued", func() bool { return sh.queuedCount() == 2 })
	if got, want := lastToast(), fmt.Sprintf(jaUIStrings[toastKey], 2); got != want {
		t.Fatalf("queued toast in ja = %q, want %q", got, want)
	}
	if got, want := hint(), fmt.Sprintf(jaUIStrings[hintKey], 2); got != want {
		t.Fatalf("header hint with two queued in ja = %q, want %q", got, want)
	}

	// The first turn ends; the second starts with the third still queued, so
	// the turn-start status carries the suffix - rendered in ja now, the raw
	// value still the literal key.
	letFinish("first")
	waitForUI(t, app, "second turn running with one queued", func() bool {
		return started(2)() && sh.running && sh.queuedCount() == 1
	})
	if got, want := read(), (line{raw: "Thinking…", text: jaUIStrings["Thinking…"] + suffix("ja", 1)}); got != want {
		t.Fatalf("second turn in flight in ja = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	if got, want := hint(), fmt.Sprintf(jaUIStrings[hintKey], 1); got != want {
		t.Fatalf("header hint with one queued in ja = %q, want %q", got, want)
	}

	// The /lang slash command itself, in flight: English is the pre-F6 text
	// byte for byte - the suffix on the /lang confirmation line and the hint.
	typeAndEnter(sim, "/lang en")
	waitForUI(t, app, "/lang en applied", func() bool { return sh.language == "en" })
	if got := uiEval(t, app, func() string { return persisted[len(persisted)-1] }); got != "en" {
		t.Fatalf("/lang en persisted %q, want en", got)
	}
	enLang := fmt.Sprintf("Language: %s", "en")
	if got, want := read(), (line{raw: enLang, text: enLang + " \u00b7 1 queued"}); got != want {
		t.Fatalf("status after /lang en with one queued = raw %q / text %q, want %q and the English suffix", got.raw, got.text, want.text)
	}
	if got, want := hint(), "ctrl+p commands \u00b7 1 queued"; got != want {
		t.Fatalf("header hint in en with one queued = %q, want the English text %q", got, want)
	}

	// The queue drains: the suffix goes with it and the hint is the bare
	// command hint.
	letFinish("second")
	waitForUI(t, app, "third turn running with an empty queue", func() bool {
		return started(3)() && sh.running && sh.queuedCount() == 0
	})
	if got, want := read(), (line{raw: "Thinking…", text: "Thinking…"}); got != want {
		t.Fatalf("third turn in flight in en = raw %q / text %q, want the bare key", got.raw, got.text)
	}
	if got, want := hint(), "ctrl+p commands"; got != want {
		t.Fatalf("header hint in en with an empty queue = %q, want %q", got, want)
	}
	letFinish("third")
	waitForUI(t, app, "third turn finished", func() bool { return !sh.running })
}

// TestInterruptConfirmLinesFollowTheLanguage: the two-step Esc / Ctrl+C
// confirm (the F6 sweep) in zh. Esc on an empty composer while a turn runs
// pushes the zh toast ("Press Esc or Ctrl+C again to stop the run") and sets
// the zh status (the truncated "Press Esc or Ctrl+C again to stop..."); the
// second Esc cancels the turn and the run ends on the zh "Cancelled". Ctrl+C
// while idle arms the quit confirm in zh - one key for the toast and the
// status. The "Cancelling..." line CancelRun sets is transient (the run end
// replaces it), so it is pinned through statusDisplay directly. Mutations:
// revert a toast wrap -> RED at its toast leg; drop a key from a catalog ->
// RED here and in parity.
func TestInterruptConfirmLinesFollowTheLanguage(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	cancelled := make(chan struct{}, 1)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		<-ctx.Done()
		cancelled <- struct{}{}
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "interrupt-confirm-lang", Backend: backend, Language: "zh"})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	status := func() string { return uiEval(t, app, func() string { return sh.statusText.Value }) }
	lastToast := func() string {
		return uiEval(t, app, func() string {
			if h := sh.toastHistorySnapshot(); len(h) > 0 {
				return h[0].Message
			}
			return ""
		})
	}
	typeAndEnter(sim, "long task")
	waitForUI(t, app, "turn running", func() bool { return sh.running })

	// First Esc: the confirm toast names the run, the status is its
	// truncated form - both in zh.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cancel confirm armed", func() bool { return sh.confirmAction == "cancel" })
	if got, want := lastToast(), zhUIStrings["Press Esc or Ctrl+C again to stop the run"]; got != want {
		t.Fatalf("cancel confirm toast in zh = %q, want %q", got, want)
	}
	if got, want := status(), zhUIStrings["Press Esc or Ctrl+C again to stop…"]; got != want {
		t.Fatalf("cancel confirm status in zh = %q, want %q", got, want)
	}
	// The "Cancelling..." line CancelRun sets, in zh, before the run end
	// replaces it.
	if got, want := (&Shell{language: "zh", statusRaw: "Cancelling…"}).statusDisplay(), zhUIStrings["Cancelling…"]; got != want {
		t.Fatalf("Cancelling... in zh = %q, want %q", got, want)
	}
	// Second Esc: the turn is cancelled and ends on the zh "Cancelled".
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("second Esc did not cancel the turn")
	}
	waitForUI(t, app, "turn cancelled", func() bool { return !sh.running })
	if got, want := status(), zhUIStrings["Cancelled"]; got != want {
		t.Fatalf("status after the cancel in zh = %q, want %q", got, want)
	}

	// Ctrl+C while idle arms the quit confirm: one key for the toast and the
	// status, both in zh.
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitForUI(t, app, "quit confirm armed", func() bool { return sh.confirmAction == "quit" })
	if got, want := lastToast(), zhUIStrings["Press Esc or Ctrl+C again to quit"]; got != want {
		t.Fatalf("quit confirm toast in zh = %q, want %q", got, want)
	}
	if got, want := status(), zhUIStrings["Press Esc or Ctrl+C again to quit"]; got != want {
		t.Fatalf("quit confirm status in zh = %q, want %q", got, want)
	}
}
