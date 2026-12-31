// renders regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// ---- from zz_f5_test.go ----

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

// ---- from zz_user_segments_test.go ----

// Stored user turns split into user-authored and harness-injected stretches
// (owner addendum 2, 2026-12-25): an old session's user rows carry the
// harness's own text - the per-prompt "[Turn context ...]" tail, cron
// "[Reminder]" suffixes, interruption preambles, "[LAN Chat from ...]"
// relays - in the user's voice. The split is presentation-only: e.Text stays
// raw, injected stretches render muted behind a left rule, and a structured
// origin (Entry.Origin) wins when a message carries a non-human one.

// The fixtures below are built from the producers' constants, never from a
// re-typed copy: a wording change at a producer would otherwise leave this
// file green on its stale copy while the classifier's regexes stop matching
// real turns. TestInjectedMarkerProducersKeepWording holds the literal end.

// storedTurnWithTail is what a reloaded session shows for a typed prompt
// whose turn carried the volatile turn-context tail: the text blocks of the
// user message are joined with blank lines (cmd/ggcode/tui2_open.go), the
// header being agent.VolatileTurnContextHeader.
var storedTurnWithTail = "Please fix the flaky test\n\n" +
	agent.VolatileTurnContextHeader + "\n\n" +
	"## Active autopilot goal\n" +
	"- ship the fix\n\n" +
	"See [the ratchet](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths)."

// interruptionPreamble is agent.interruptionPreamble(InterruptionInsert)
// (unexported there); its literal prefix is pinned in
// TestInjectedMarkerProducersKeepWording like the other producers'.
const interruptionPreamble = "New user guidance arrived while you were working, and it appears to be a SEPARATE task " +
	"unrelated to your current main thread. Consider handling it as an insertion rather than a goal change."

// cronReminderSuffix is the reminder paragraph as a stored turn carries it:
// the producer's constant minus the blank line that separates it from the
// cron prompt (cronDocSyncReminderSuffix, internal/tui2/cron_prompt.go).
var cronReminderSuffix = strings.TrimPrefix(cronDocSyncReminderSuffix, "\n\n")

// TestSplitUserTurnClassifier pins the pure classifier against the producers'
// exact wording: plain text stays one user segment; a turn-context tail, a
// reminder suffix, a relayed LAN message and a preamble paragraph split as
// their scope says; a marker inside a fenced block is the user's text; CRLF
// input, adjacent injected paragraphs and an entirely injected turn behave.
// Mutations: drop a marker from the table -> RED at its case; widen the
// paragraph scope to end-of-text -> RED at the preamble case; ignore fences
// -> RED at the fenced case.
func TestSplitUserTurnClassifier(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []userSegment
	}{
		{"plain", "fix the bug\n\n- and the test", []userSegment{{text: "fix the bug\n\n- and the test"}}},
		{"turn-context tail", storedTurnWithTail, []userSegment{
			{text: "Please fix the flaky test"},
			{text: "[Turn context - agent-assembled for this prompt]\n\n## Active autopilot goal\n- ship the fix\n\nSee [the ratchet](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths).", injected: true},
		}},
		{"cron reminder suffix", "Re-check CI and continue\n\n" + cronReminderSuffix, []userSegment{
			{text: "Re-check CI and continue"},
			{text: cronReminderSuffix, injected: true},
		}},
		{"relayed LAN message is entirely injected", "[LAN Chat from alice_dev]: please review my PR when you can", []userSegment{
			{text: "[LAN Chat from alice_dev]: please review my PR when you can", injected: true},
		}},
		{"interruption preamble keeps the user's words", interruptionPreamble + "\n\nAlso run the Windows build", []userSegment{
			{text: interruptionPreamble, injected: true},
			{text: "Also run the Windows build"},
		}},
		{"workspace advisory", "[workspace] Note: 3 file(s) have uncommitted changes in the working tree (your own work before this session).", []userSegment{
			{text: "[workspace] Note: 3 file(s) have uncommitted changes in the working tree (your own work before this session).", injected: true},
		}},
		{"strategist guidance", "[Autopilot goal: ship it]\n\nNext: run the tests.", []userSegment{
			{text: "[Autopilot goal: ship it]\n\nNext: run the tests.", injected: true},
		}},
		{"leader idle digest", "2 worker reports arrived in your leader inbox while you were idle:\n- a (done)\n- b (done)", []userSegment{
			{text: "2 worker reports arrived in your leader inbox while you were idle:\n- a (done)\n- b (done)", injected: true},
		}},
		{"marker inside a fence is the user's text", "Here is the log:\n\n```\n[workspace] Note: 1 file(s) have uncommitted changes\n```\n\nok?", []userSegment{
			{text: "Here is the log:\n\n```\n[workspace] Note: 1 file(s) have uncommitted changes\n```\n\nok?"},
		}},
		{"marker mid-line is the user's text", "I saw a [Reminder] in the log", []userSegment{{text: "I saw a [Reminder] in the log"}}},
		{"crlf", "do it\r\n\r\n[disk-space] Warning: 1 GiB free (10% of volume).\r\n\r\nthen stop", []userSegment{
			{text: "do it"},
			{text: "[disk-space] Warning: 1 GiB free (10% of volume).", injected: true},
			{text: "then stop"},
		}},
		{"adjacent injected paragraphs merge", "[disk-space] Warning: low.\n\n[workspace] Note: 2 file(s) dirty.", []userSegment{
			{text: "[disk-space] Warning: low.\n\n[workspace] Note: 2 file(s) dirty.", injected: true},
		}},
		{"user text between two injected stretches", "[disk-space] Warning: low.\n\nActually also lint\n\n" + cronReminderSuffix, []userSegment{
			{text: "[disk-space] Warning: low.", injected: true},
			{text: "Actually also lint"},
			{text: cronReminderSuffix, injected: true},
		}},
		{"a to-end marker swallows what follows", "[Autopilot goal: ship it]\n\nNext: run the tests.\n\n" + cronReminderSuffix, []userSegment{
			{text: "[Autopilot goal: ship it]\n\nNext: run the tests.\n\n" + cronReminderSuffix, injected: true},
		}},
		{"blank", "   \n\n", nil},
	}
	for _, tc := range cases {
		got := splitMarkedUserTurn(tc.text)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: %d segments (%+v), want %d", tc.name, len(got), got, len(tc.want))
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: segment %d = %+v, want %+v", tc.name, i, got[i], tc.want[i])
			}
		}
	}
}

// TestInjectedMarkerProducersKeepWording is the tripwire behind the fixture
// builders above: the classifier's regexes were written against these exact
// words, so the producer constants must still carry them. A producer that
// drifts fails here (and, once its regex stops matching, in the classifier
// table) and must update the marker table in the same change. The
// interruption preamble is quoted by hand (its producer is unexported), so
// its literal is pinned the same way. Mutations: reword the cron reminder at
// the producer -> RED at the reminder case; reword the agent's turn-context
// header -> RED at the header case.
func TestInjectedMarkerProducersKeepWording(t *testing.T) {
	if !strings.HasPrefix(cronDocSyncReminderSuffix, "\n\n[Reminder] ") {
		t.Fatalf("the reminder's separator changed: %q", cronDocSyncReminderSuffix)
	}
	if strings.HasPrefix(cronReminderSuffix, "\n") || strings.HasSuffix(cronReminderSuffix, "\n") {
		t.Fatalf("the reminder fixture must be the bare paragraph: %q", cronReminderSuffix)
	}
	cases := []struct {
		name   string
		text   string
		prefix string
		scope  injectedScope
	}{
		{"cron doc-sync reminder", cronReminderSuffix,
			"[Reminder] If this task involves code changes, update related documentation (docs/guide/, README.md, docs/design/) to keep them in sync.",
			injectedToEOF},
		{"agent turn-context header", agent.VolatileTurnContextHeader,
			"[Turn context - agent-assembled for this prompt]", injectedToEOF},
		{"interruption preamble", interruptionPreamble,
			"New user guidance arrived while you were working", injectedParagraph},
	}
	for _, tc := range cases {
		if !strings.HasPrefix(tc.text, tc.prefix) {
			t.Errorf("%s: producer wording drifted: %q does not start with %q", tc.name, tc.text, tc.prefix)
			continue
		}
		m := injectedMarkerAt(tc.text)
		if m == nil || m.scope != tc.scope {
			t.Errorf("%s: the marker table does not match the producer's text at scope %v", tc.name, m)
		}
	}
}

// TestUserTurnOriginPrefersStructuredSource: a message that records a
// non-human origin is injected as a whole without any marker (the
// forward-compatible channel); "human" and an empty origin leave it to the
// markers. Mutations: ignore Origin -> RED at the first case; treat "" as
// injected -> RED at the third.
func TestUserTurnOriginPrefersStructuredSource(t *testing.T) {
	segs := userTurnSegments(&Entry{Kind: EntryUser, Text: "plain words", Origin: "cron"})
	if len(segs) != 1 || !segs[0].injected || segs[0].text != "plain words" {
		t.Fatalf("non-human origin: %+v, want one injected segment", segs)
	}
	if e := (&Entry{Kind: EntryUser, Text: "plain words", Origin: humanTurnOrigin}); e.hasInjected() {
		t.Fatalf("human origin without markers split: %+v", userTurnSegments(e))
	}
	if e := (&Entry{Kind: EntryUser, Text: "plain words"}); e.hasInjected() {
		t.Fatalf("empty origin without markers split: %+v", userTurnSegments(e))
	}
	e := &Entry{Kind: EntryUser, Text: "fix it\n\n" + cronReminderSuffix, Origin: humanTurnOrigin}
	if segs := userTurnSegments(e); len(segs) != 2 || segs[0].injected || !segs[1].injected {
		t.Fatalf("human origin with a marker: %+v, want user text then the reminder", segs)
	}
	// The split is memoized per text/origin and follows a change of either.
	e.Text = "changed"
	if segs := userTurnSegments(e); len(segs) != 1 || segs[0].injected {
		t.Fatalf("after a text change: %+v, want one user segment", segs)
	}
}

// TestStoredUserTurnRendersInjectedTailMuted drives the real flow: a
// restored session whose user turn carries the turn-context tail. The user's
// words render in the regular tone, the tail muted behind a left rule in the
// same row, and the next row starts exactly one blank row below - the height
// model sums the segments (the user's words carry no markdown, so they are
// plain text; the injected one is markdown measured one column narrower).
// Mutations: render the row as one markdown node -> RED (no injected node,
// the rule column missing, the gap off); measure the injected segment at the
// full width -> RED at the row gap when the long link wraps at that width.
func TestStoredUserTurnRendersInjectedTailMuted(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-TAIL"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "user-segments", Backend: backend,
		Messages: []Message{{Role: "user", Text: storedTurnWithTail}}})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit("LIVE-PROMPT-MARK"); return true })
	screen := waitText(t, app, sim, "AFTER-TAIL")
	for _, want := range []string{"Please fix the flaky test", "Active autopilot goal", "• ship the fix", "the ratchet."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("stored turn missing rendered %q:\n%s", want, screen)
		}
	}
	// The marker line itself is injected text and renders (muted); only raw
	// markdown markers must be absent.
	for _, raw := range []string{"https://example.com", "## Active", "[the ratchet]"} {
		if strings.Contains(screen, raw) {
			t.Fatalf("stored turn leaked raw markdown %q:\n%s", raw, screen)
		}
	}
	// The live prompt the test submits follows the stored turn; both rows must
	// start exactly one blank row below the previous row's last line.
	if last, live := rowContaining(screen, "the ratchet."), rowContaining(screen, "LIVE-PROMPT-MARK"); last < 0 || live-last != 2 {
		t.Fatalf("live prompt row starts at %d, stored turn's last line at %d (want one blank row between):\n%s", live, last, screen)
	}
	if live, next := rowContaining(screen, "LIVE-PROMPT-MARK"), rowContaining(screen, "AFTER-TAIL"); next-live != 2 {
		t.Fatalf("reply row starts at %d, live prompt at %d (want one blank row between):\n%s", next, live, screen)
	}
	idx := entryIndexFor(t, app, sh, EntryUser, storedTurnWithTail)
	// The built row: the user's plain text node (their words carry no
	// markdown), a gap, an injected wrapper with a rule (DrawFunc) whose
	// markdown child measures at the narrower width.
	built := uiEval(t, app, func() *core.Node { return sh.buildEntryRow(idx) })
	body := findNode(built, fmt.Sprintf("tui2.entry.%d.body", idx))
	if body == nil {
		t.Fatal("user row has no body")
	}
	userMD := findNode(body, fmt.Sprintf("tui2.entry.%d.body.md.0", idx))
	injected := findNode(body, fmt.Sprintf("tui2.entry.%d.body.injected.1", idx))
	if userMD == nil || injected == nil || injected.DrawFunc == nil {
		t.Fatalf("user text node %v, injected wrapper %v (draw %v)", userMD != nil, injected != nil, injected != nil && injected.DrawFunc != nil)
	}
	if name := bodyWidgetName(userMD); !strings.Contains(name, "widgets.(*Text).measure") {
		t.Fatalf("the user's markdown-free words are not the plain text widget: %q", name)
	}
	if got := injected.Style.Padding.Left; got != injectedRuleWidth {
		t.Fatalf("injected rule width = %d, want %d", got, injectedRuleWidth)
	}
	inner := findNode(injected, fmt.Sprintf("tui2.entry.%d.body.injected.1.md", idx))
	if inner == nil || inner.MeasureFunc == nil {
		t.Fatal("injected wrapper has no markdown child")
	}
	segs := userTurnSegments(sh.entries[idx])
	if len(segs) != 2 || segs[0].injected || !segs[1].injected {
		t.Fatalf("segments = %+v", segs)
	}
	for _, cw := range []int{30, 60, 90} {
		want := wrappedHeight(segs[0].text, cw, textutil.WrapWord) + userSegmentGap + sh.markdownHeightWithTablesOpts(segs[1].text, cw-injectedRuleWidth, sh.mutedMarkdownOpts)
		if got := sh.entryBodyHeight(sh.entries[idx], cw); got != want {
			t.Fatalf("entryBodyHeight(%d) = %d, want the segment sum %d", cw, got, want)
		}
		w, h := inner.MeasureFunc(inner, cw-injectedRuleWidth)
		if h != widgets.MarkdownHeight(segs[1].text, w, sh.mutedMarkdownOpts(segs[1].text)) {
			t.Fatalf("injected markdown measures %d at %d, want the muted markdown height", h, w)
		}
	}
	// The marker line is still in the raw text for export, /find and the tail.
	if got := sh.entrySearchText(sh.entries[idx]); got != storedTurnWithTail {
		t.Fatalf("/find text changed: %q", got)
	}
	if item, ok := transcriptTailItem(sh.entries[idx]); !ok || item.Text != strings.TrimSpace(storedTurnWithTail) {
		t.Fatalf("transcript tail item = %+v ok=%v", item, ok)
	}
}

// TestInjectedSegmentRuleColumnNarrowsTheWrap pins the one-column deduction
// of the injected rule: a line exactly as wide as the body fits on one row at
// the body width and wraps to two at the rule-narrowed width, so the next
// row can sit one blank row below the wrapped line only when the model
// measures the injected segment at cw-1. The relayed message carries no
// markdown, so it renders as plain text behind the rule (line breaks kept);
// the deduction applies to either widget. Mutation: measure the injected
// segment at the full width -> RED at the row gap.
func TestInjectedSegmentRuleColumnNarrowsTheWrap(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "REPLY-" + prompt})
		return nil
	}
	sh := New(Options{App: app, SessionName: "user-segments-rule", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	// The transcript list is laid out once it has a row: probe with a turn,
	// then read the content width the user body will get.
	uiEval(t, app, func() bool { sh.Submit("probe"); return true })
	waitText(t, app, sim, "REPLY-probe")
	waitForUI(t, app, "turn finished", func() bool { return !sh.running })
	cw := uiEval(t, app, func() int {
		return sh.contentWidth(sh.list.Node.Bounds.Inset(sh.list.Node.Style.Padding).W)
	})
	if cw < 20 {
		t.Fatalf("content width %d too narrow for the fixture", cw)
	}
	line := strings.Repeat("a", cw-2) + " b"
	text := "[LAN Chat from alice_dev]: " + line
	if len([]rune(line)) != cw {
		t.Fatalf("fixture line is %d cells, want %d", len([]rune(line)), cw)
	}
	if narrow, full := wrappedHeight(text, cw-1, textutil.WrapWord), wrappedHeight(text, cw, textutil.WrapWord); narrow != full+1 {
		t.Fatalf("fixture does not discriminate at width %d: narrow %d, full %d", cw, narrow, full)
	}
	uiEval(t, app, func() bool { sh.SetMessages([]Message{{Role: "user", Text: text}}); return true })
	uiEval(t, app, func() bool { sh.Submit("LIVE-PROMPT-MARK"); return true })
	screen := waitText(t, app, sim, "REPLY-LIVE-PROMPT-MARK")
	as := strings.Repeat("a", 20)
	first := rowContaining(screen, as)
	// The wrapped remainder is the lone word "b" on the next transcript row,
	// behind the injected rule glyph.
	wrapped := -1
	rows := strings.Split(screen, "\n")
	for i := range rows {
		if i > first && strings.TrimPrefix(strings.TrimSpace(screenLine(screen, i)), "\u2502") == "b" {
			wrapped = i
			break
		}
	}
	if first < 0 || wrapped != first+1 {
		t.Fatalf("rule-narrowed line did not wrap onto its own row (first %d, wrapped %d):\n%s", first, wrapped, screen)
	}
	if live := rowContaining(screen, "LIVE-PROMPT-MARK"); live != wrapped+2 {
		t.Fatalf("live prompt row at %d, wrapped line at %d (want one blank row between):\n%s", live, wrapped, screen)
	}
	idx := entryIndexFor(t, app, sh, EntryUser, text)
	if got, want := sh.entryBodyHeight(sh.entries[idx], cw), wrappedHeight(text, cw-1, textutil.WrapWord); got != want {
		t.Fatalf("entryBodyHeight = %d, want the rule-narrowed wrap height %d", got, want)
	}
}

// TestFullyInjectedStoredTurnKeepsMutedMarker: a turn that is entirely
// harness-authored keeps the user arrow in the gutter, muted like its body,
// while a mixed or plain turn keeps the accent. Mutations: drop the
// fullyInjected branch -> RED; change the glyph -> RED.
func TestFullyInjectedStoredTurnKeepsMutedMarker(t *testing.T) {
	sh := &Shell{theme: DefaultTheme()}
	cases := []struct {
		name string
		e    *Entry
		want core.Color
	}{
		{"relayed LAN message", &Entry{Kind: EntryUser, Text: "[LAN Chat from alice_dev]: please review"}, sh.theme.Muted},
		{"mixed", &Entry{Kind: EntryUser, Text: "fix it\n\n" + cronReminderSuffix}, sh.theme.Accent},
		{"plain", &Entry{Kind: EntryUser, Text: "fix it"}, sh.theme.Accent},
		{"structured non-human origin", &Entry{Kind: EntryUser, Text: "fix it", Origin: "cron"}, sh.theme.Muted},
	}
	for _, tc := range cases {
		if got := sh.entryRoleColor(tc.e); got != tc.want {
			t.Fatalf("%s: role colour = %v, want %v", tc.name, got, tc.want)
		}
		if got := sh.entryMarkerGlyph(tc.e); got != "\u276f" {
			t.Fatalf("%s: marker = %q, want the user arrow", tc.name, got)
		}
	}
	// Queued and cancelled keep their own colours ahead of the injected tone.
	if got := sh.entryRoleColor(&Entry{Kind: EntryUser, Text: "[LAN Chat from alice_dev]: hi", Queued: true}); got != sh.theme.Warning {
		t.Fatalf("queued injected turn colour = %v, want warning", got)
	}
	if got := sh.entryRoleColor(&Entry{Kind: EntryUser, Text: "[LAN Chat from alice_dev]: hi", Cancelled: true}); got != sh.theme.Muted {
		t.Fatalf("cancelled injected turn colour = %v, want muted", got)
	}
}
