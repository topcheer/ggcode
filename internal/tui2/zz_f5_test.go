package tui2

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// The two queue-naming status lines (F5, #6293 review note 7). Until this
// pin they were fmt.Sprintf English sentences handed to SetStatus, so they
// passed the "queued" guard of statusDisplay unchanged and stayed English in
// every language. They are now catalog keys set through SetStatusf: the key
// is stored raw like a literal status and the count beside it (statusFmt /
// statusArg), so a live /lang switch re-translates the key and re-renders the
// count at draw time.
const (
	statusWaitingKey     = "Waiting \u00b7 %d queued"
	statusInterruptedKey = "Interrupted \u00b7 %d queued"
)

// TestStatusDisplayRendersQueueCountPerCatalog: statusDisplay renders the
// SetStatusf pair (key + count) through every catalog, English byte-identical
// to the pre-F5 Sprintf sentence, and never appends the F4 suffix to it even
// while a run is in flight with prompts queued - the line carries its own
// count. The suffix itself is a catalog key (F6, statusQueuedSuffixKey): a
// literal key gets the translated suffix with the count in every catalog,
// English byte-identical to the pre-F6 Sprintf sentence. Mutations: render
// statusArg+1 -> RED at every count; append the suffix to a SetStatusf line
// -> RED here; change a key's text -> RED at the en rendering; revert the
// suffix to the English sentence -> RED at every non-English catalog.
func TestStatusDisplayRendersQueueCountPerCatalog(t *testing.T) {
	for _, tc := range []struct{ key, english string }{
		{statusWaitingKey, "Waiting \u00b7 2 queued"},
		{statusInterruptedKey, "Interrupted \u00b7 2 queued"},
	} {
		for _, lang := range append([]string{"en", "zh"}, catalogLanguages()...) {
			sh := &Shell{language: lang, running: true, queued: make([]queuedPrompt, 2),
				statusRaw: tc.key, statusFmt: tc.key, statusArg: 2}
			want := tc.english
			if lang != "en" {
				v, ok := langCatalog(lang)[tc.key]
				if !ok || v == "" {
					t.Errorf("%s catalog has no translation for %q", lang, tc.key)
					continue
				}
				want = fmt.Sprintf(v, 2)
			}
			if got := sh.statusDisplay(); got != want {
				t.Errorf("%s: statusDisplay(%q, 2) = %q, want %q", lang, tc.key, got, want)
			}
		}
	}
	// A literal key keeps the F4 suffix, in the language: the count is
	// rendered into the translated suffix key at draw time and the raw value
	// stays the key. English is the pre-F6 sentence byte for byte.
	for _, lang := range append([]string{"en"}, catalogLanguages()...) {
		sh := &Shell{language: lang, running: true, queued: make([]queuedPrompt, 1), statusRaw: "Thinking…"}
		want := "Thinking… \u00b7 1 queued"
		if lang != "en" {
			suffix, ok := langCatalog(lang)[statusQueuedSuffixKey]
			if !ok || suffix == "" {
				t.Errorf("%s catalog has no translation for %q", lang, statusQueuedSuffixKey)
				continue
			}
			want = langCatalog(lang)["Thinking…"] + fmt.Sprintf(suffix, 1)
		}
		if got, raw := sh.statusDisplay(), sh.statusRaw; got != want || raw != "Thinking…" {
			t.Errorf("%s: literal status with one queued = raw %q / %q, want the key and %q", lang, raw, got, want)
		}
	}
}

// TestQueuedStatusLinesFollowALiveLanguageSwitch drives the real flow in the
// style of zz_f4_n1_test.go: prompts queued behind a parked turn (the
// "Waiting · N queued" site), the agent draining the oldest into the running
// turn through TurnRequest.OnInterrupt (the "Interrupted · N queued" site -
// drainQueuedInterrupt is its real caller), the live switch through
// SetLanguage (what /lang and the tunnel call) and the /lang slash command
// itself with its persisted language, then the end of the run that must
// leave a bare literal key again. Mutations: revert a site to the fmt.Sprintf
// English -> RED at its raw / text pair (the raw value is the sentence, the
// text English in zh / ko); drop a catalog's key -> parity RED; render the
// wrong count -> RED at every count; append the suffix to a SetStatusf line
// -> RED through TunnelRunState.
func TestQueuedStatusLinesFollowALiveLanguageSwitch(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	// The first turn parks on two gates: interrupt releases the agent-side
	// drain (the LLM iteration boundary), release ends the turn.
	interrupt, release := make(chan struct{}), make(chan struct{})
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if prompt == "first" {
			select {
			case <-interrupt:
			case <-ctx.Done():
				return ctx.Err()
			}
			req.OnInterrupt()
		}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	var persisted []string
	sh := New(Options{App: app, SessionName: "queued-status-lang", Backend: backend, Language: "zh",
		OnLanguageChange: func(lang string) error { persisted = append(persisted, lang); return nil }})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: a failure path must not leave the
	// parked turn's backend goroutine alive past Quit.
	var interruptOnce, releaseOnce sync.Once
	letInterrupt := func() { interruptOnce.Do(func() { close(interrupt) }) }
	letFinish := func() { releaseOnce.Do(func() { close(release) }) }
	defer func() { letInterrupt(); letFinish() }()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	type line struct{ raw, text string }
	read := func() line {
		return uiEval(t, app, func() line { return line{raw: sh.statusRaw, text: sh.statusText.Value} })
	}
	type pair struct {
		key string
		n   int
	}
	count := func() pair {
		return uiEval(t, app, func() pair { return pair{sh.statusFmt, sh.statusArg} })
	}

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })
	// The queue-naming line is the catalog key with the count rendered into
	// it: zh, the raw value still the key, the count kept beside it.
	if got, want := read(), (line{raw: statusWaitingKey, text: fmt.Sprintf(zhUIStrings[statusWaitingKey], 1)}); got != want {
		t.Fatalf("one queued in zh = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	if p := count(); p.key != statusWaitingKey || p.n != 1 {
		t.Fatalf("count pair after one queued = (%q, %d), want (%q, 1)", p.key, p.n, statusWaitingKey)
	}
	typeAndEnter(sim, "third")
	waitForUI(t, app, "third queued", func() bool { return sh.queuedCount() == 2 })
	if got, want := read(), (line{raw: statusWaitingKey, text: fmt.Sprintf(zhUIStrings[statusWaitingKey], 2)}); got != want {
		t.Fatalf("two queued in zh = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	// The remote-approval projection hands out the rendered line: the count
	// once, never with the suffix appended a second time.
	if got, want := uiEval(t, app, func() string { _, st := sh.TunnelRunState(); return st }), fmt.Sprintf(zhUIStrings[statusWaitingKey], 2); got != want {
		t.Fatalf("TunnelRunState status with two queued = %q, want %q", got, want)
	}

	// The live switch (what /lang and the tunnel call): the key re-translates
	// and the count stays.
	uiEval(t, app, func() bool { sh.SetLanguage("ja"); return true })
	if got, want := read(), (line{raw: statusWaitingKey, text: fmt.Sprintf(jaUIStrings[statusWaitingKey], 2)}); got != want {
		t.Fatalf("two queued after the switch to ja = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}

	// The /lang slash command itself: the switch persists, and the next
	// queue-naming line renders in the new language.
	typeAndEnter(sim, "/lang ko")
	waitForUI(t, app, "/lang ko applied", func() bool { return sh.language == "ko" })
	if got := uiEval(t, app, func() string { return persisted[len(persisted)-1] }); got != "ko" {
		t.Fatalf("/lang ko persisted %q, want ko", got)
	}
	typeAndEnter(sim, "fourth")
	waitForUI(t, app, "fourth queued", func() bool { return sh.queuedCount() == 3 })
	if got, want := read(), (line{raw: statusWaitingKey, text: fmt.Sprintf(koUIStrings[statusWaitingKey], 3)}); got != want {
		t.Fatalf("three queued after /lang ko = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}

	// The agent drains the oldest queued prompt into the running turn: the
	// line names the interrupt and the count that remains behind it.
	letInterrupt()
	waitForUI(t, app, "second drained into the running turn", func() bool {
		return sh.queuedCount() == 2 && sh.statusRaw == statusInterruptedKey
	})
	if got, want := read(), (line{raw: statusInterruptedKey, text: fmt.Sprintf(koUIStrings[statusInterruptedKey], 2)}); got != want {
		t.Fatalf("drain in ko = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	// A live switch re-renders the interrupted line too; English is the
	// pre-F5 sentence byte for byte.
	uiEval(t, app, func() bool { sh.SetLanguage("fr"); return true })
	if got, want := read(), (line{raw: statusInterruptedKey, text: fmt.Sprintf(frUIStrings[statusInterruptedKey], 2)}); got != want {
		t.Fatalf("drain after the switch to fr = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	uiEval(t, app, func() bool { sh.SetLanguage("en"); return true })
	if got, want := read(), (line{raw: statusInterruptedKey, text: "Interrupted \u00b7 2 queued"}); got != want {
		t.Fatalf("drain in en = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}

	// The run ends: a literal key again, no count beside it, no suffix.
	letFinish()
	waitForUI(t, app, "run finished", func() bool { return !sh.running && sh.queuedCount() == 0 })
	if got, want := read(), (line{raw: "Ready", text: "Ready"}); got != want {
		t.Fatalf("status after the run in en = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	if p := count(); p.key != "" || p.n != 0 {
		t.Fatalf("count pair after the run = (%q, %d), want SetStatus to clear it", p.key, p.n)
	}
}
