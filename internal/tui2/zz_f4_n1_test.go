package tui2

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// F4 #6286 note (1): the "N queued" suffix used to be folded into the text
// BEFORE SetStatus stored statusRaw, so while a turn ran with a queued prompt
// the raw value was no longer a catalog key and a live /lang switch left the
// line in the old language. statusDisplay now renders the count at draw time
// over the raw key. The flow is the real one: two prompts queued behind a
// parked turn, the first turn released so the second starts with one still
// queued (the turn-start "Thinking…" line then carries the count), then the
// switch through SetLanguage (what /lang and the tunnel call) and through the
// /lang slash command itself, then the drain that must drop the suffix.
// Mutation: fold the suffix back into text before statusRaw is stored (the
// pre-F4 SetStatus) -> RED at the raw/value pairs below. F6: the suffix is a
// catalog key (statusQueuedSuffixKey) rendered per language at draw time, so
// every leg expects its catalog's suffix; English stays the pre-F6 sentence
// byte for byte. Reverting the suffix to the English sentence -> RED at the
// zh / ja / fr legs.
func TestQueuedStatusSuffixFollowsALiveLanguageSwitch(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	// Every turn parks on its own gate so each in-flight state (second
	// running with one queued, third running with none) is observable.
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
	sh := New(Options{App: app, SessionName: "queued-lang", Backend: backend, Language: "zh",
		OnLanguageChange: func(lang string) error { persisted = append(persisted, lang); return nil }})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the parked turns
	// must not keep the backend goroutine alive past Quit.
	defer letAllFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })
	typeAndEnter(sim, "third")
	waitForUI(t, app, "third queued", func() bool { return sh.queuedCount() == 2 })
	started := func(n int) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(prompts) == n
		}
	}

	// The first turn ends; the second starts with the third still queued, so
	// the turn-start status renders with the live count.
	letFinish("first")
	waitForUI(t, app, "second turn running with one queued", func() bool {
		return started(2)() && sh.running && sh.queuedCount() == 1
	})
	const suffix = " \u00b7 1 queued"
	inLang := func(lang string) string {
		if lang == "en" {
			return suffix
		}
		return fmt.Sprintf(langCatalog(lang)[statusQueuedSuffixKey], 1)
	}
	type line struct{ raw, text string }
	read := func() line {
		return uiEval(t, app, func() line { return line{raw: sh.statusRaw, text: sh.statusText.Value} })
	}
	// In flight in zh: the catalog value with the count, the raw value still the key.
	if got, want := read(), (line{raw: "Thinking…", text: zhUIStrings["Thinking…"] + inLang("zh")}); got != want {
		t.Fatalf("second turn in flight in zh = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	// The remote-approval projection hands out the rendered line, count included.
	if got, want := uiEval(t, app, func() string { _, st := sh.TunnelRunState(); return st }), zhUIStrings["Thinking…"]+inLang("zh"); got != want {
		t.Fatalf("TunnelRunState status in flight = %q, want %q", got, want)
	}
	if got := uiEval(t, app, func() bool { busy, _ := sh.TunnelRunState(); return busy }); !got {
		t.Fatalf("TunnelRunState busy = false while the second turn runs")
	}

	// The live switch (/lang and SetLanguageExternal both call SetLanguage on the
	// UI goroutine): the key re-translates and the count stays.
	uiEval(t, app, func() bool { sh.SetLanguage("ja"); return true })
	if got, want := read(), (line{raw: "Thinking…", text: jaUIStrings["Thinking…"] + inLang("ja")}); got != want {
		t.Fatalf("second turn after the switch to ja = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}

	// The /lang slash command itself: the switch, then its own status line,
	// still carries the count.
	typeAndEnter(sim, "/lang fr")
	waitForUI(t, app, "/lang fr applied", func() bool { return sh.language == "fr" })
	frLang := fmt.Sprintf(frUIStrings["Language: %s"], "fr")
	if got, want := read(), (line{raw: frLang, text: frLang + inLang("fr")}); got != want {
		t.Fatalf("status after /lang fr with one queued = raw %q / text %q, want %q and %q", got.raw, got.text, want.raw, want.text)
	}
	if got := uiEval(t, app, func() string { return persisted[len(persisted)-1] }); got != "fr" {
		t.Fatalf("/lang fr persisted %q, want fr", got)
	}

	// When the queue drains the suffix goes with it: the second turn ends, the
	// third starts with nothing behind it, and the line is a bare key.
	letFinish("second")
	waitForUI(t, app, "third turn running with an empty queue", func() bool {
		return started(3)() && sh.running && sh.queuedCount() == 0
	})
	if got, want := read(), (line{raw: "Thinking…", text: frUIStrings["Thinking…"]}); got != want {
		t.Fatalf("third turn in flight in fr = raw %q / text %q, want the key and %q with no suffix", got.raw, got.text, want.text)
	}
	letFinish("third")
	waitForUI(t, app, "third turn finished", func() bool { return !sh.running })
	if got, want := read(), (line{raw: "Ready", text: frUIStrings["Ready"]}); got != want {
		t.Fatalf("status after the run in fr = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
}
