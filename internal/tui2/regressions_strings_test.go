// strings regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// ---- from zz_f6_test.go ----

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

// ---- from zz_help_refresh_test.go ----

// collapseWS drops whitespace: the simulation screen renders double-width
// runes with padding, so CJK needles are matched without spaces.
func collapseWS(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r':
			return -1
		}
		return r
	}, s)
}

// waitTextCollapsed is waitText with collapseWS applied on both sides.
func waitTextCollapsed(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, needle string) {
	t.Helper()
	want := collapseWS(needle)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(collapseWS(uiText(t, app, sim)), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q; screen:\n%s", needle, uiText(t, app, sim))
}

func toastMessages(s *Shell) []string {
	s.toastMu.Lock()
	defer s.toastMu.Unlock()
	out := make([]string, 0, len(s.toastHistory))
	for _, r := range s.toastHistory {
		out = append(out, r.Message)
	}
	return out
}

// /regen during a manual /compact must not drop the Q&A it cannot re-run
// (peer review note on #6183): regenerateLast is reachable past Submit's own
// compaction refusal (palette, slash dispatch), so it guards itself.
func TestRegenerateDuringCompactionWaits(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.regenFn = func() (string, error) { return "hello", nil }
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		prompts = append(prompts, prompt)
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "regen-compacting", Backend: backend,
		Messages: []Message{{Role: "user", Text: "hello"}, {Role: "assistant", Text: "old answer"}},
	})
	startRun(t, app)
	waitText(t, app, sim, "old answer")

	uiEval(t, app, func() bool { sh.compacting = true; return true })
	handled := uiEval(t, app, func() bool { return sh.handleSlashCommand("/regen") })
	waitForUI(t, app, "compaction toast", func() bool {
		for _, m := range toastMessages(sh) {
			if strings.Contains(m, "Compacting context") {
				return true
			}
		}
		return false
	})
	if !handled || len(prompts) != 0 {
		t.Fatalf("handled=%v prompts=%q: /regen during compaction must be refused without a run", handled, prompts)
	}
	waitText(t, app, sim, "old answer")

	uiEval(t, app, func() bool { sh.compacting = false; return true })
	uiEval(t, app, func() bool { return sh.handleSlashCommand("/regen") })
	waitForUI(t, app, "/regen after compaction re-runs the prompt", func() bool { return len(prompts) == 1 && prompts[0] == "hello" })
}

// The in-app help lists /regen and /skill suggest|accept and no longer calls
// /clear "clear the transcript" (peer review note on #6183).
func TestHelpListsRegenAndSkill(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "help", Backend: &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// The help page is a fixed-height scrolling dialog with a filter box;
	// typing filters the list, Esc clears the filter.
	typeAndEnter(sim, "/help")
	waitText(t, app, sim, "Help & shortcuts")
	sim.InjectKeyBytes([]byte("/regen"))
	waitText(t, app, sim, "/retry — resend the last prompt · /regen — drop the last answer")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	sim.InjectKeyBytes([]byte("clear the transcript"))
	waitForUI(t, app, "stale /clear wording gone from help", func() bool {
		return !strings.Contains(screenText(sim), "/clear — clear the transcript")
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	sim.InjectKeyBytes([]byte("/skill suggest"))
	waitText(t, app, sim, "/skill suggest / /skill accept — review recorded")

	// zh: the simulation screen interleaves stale wide-rune cells when a line
	// is replaced, so the Chinese document is checked at the source that the
	// dialog renders from, through the same filter it applies.
	uiEval(t, app, func() bool { sh.SetLanguage("zh-CN"); return true })
	doc := uiEval(t, app, func() string { return helpDocumentFor(sh.language) })
	if !strings.HasPrefix(doc, "# 键盘快捷键") {
		t.Fatalf("zh help document not selected after SetLanguage, got %q", firstLine(doc))
	}
	for _, needle := range []string{
		"**Ctrl+N / Ctrl+L** 新建会话",
		"**/clear** — 新建会话（/new 的别名）",
		"**/retry** — 重新发送上一条提示 · **/regen** — 丢弃上一个回答并重新生成",
		"/skill suggest** / **/skill accept** — 查看已记录的技能建议",
	} {
		if !strings.Contains(doc, needle) {
			t.Fatalf("zh help lacks %q", needle)
		}
	}
	for q, needle := range map[string]string{
		"/regen": "**/regen** — 丢弃上一个回答并重新生成",
		"/clear": "**/clear** — 新建会话（/new 的别名）",
	} {
		if got := filterHelpText(q, doc); !strings.Contains(got, needle) {
			t.Fatalf("zh help filtered by %q lacks %q:\n%s", q, needle, got)
		}
	}
}

// The fixed /regen and /skill strings are translated once the language is zh.
func TestRegenAndSkillStringsTranslatedInZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "zh-strings", Backend: &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.SetLanguage("zh-CN"); return true })
	typeAndEnter(sim, "/regen")
	waitTextCollapsed(t, app, sim, "还没有可重新生成的内容。")
	typeAndEnter(sim, "/skill accept")
	waitTextCollapsed(t, app, sim, "用法：/skill suggest")
}

// Completion offers /regenerate and /skill next to /regen.
func TestSlashCompletionListsRegenerateAndSkill(t *testing.T) {
	have := map[string]bool{}
	for _, spec := range slashCommandSpecs {
		have[spec.name] = true
	}
	for _, want := range []string{"/regen", "/regenerate", "/skill"} {
		if !have[want] {
			t.Fatalf("slash completion lacks %s", want)
		}
	}
}

// CanonicalLanguage accepts the regional/underscored variants the legacy TUI
// took (review note on #6183) through the shared uilang normalizer, and still
// rejects unknown codes instead of silently picking English. zh-tw/zh-Hant/
// zh-hk/zh-mo/tw select the Traditional Chinese catalog (L1); es-es/spanish,
// fr-fr/french, de-de/german, ru-ru/russian, pt-br/pt-pt/portuguese and
// vi-vn/vietnamese select the L2 catalogs (pt-br and pt-pt share one).
func TestCanonicalLanguageLegacyVariants(t *testing.T) {
	for in, want := range map[string]string{
		"zh": "zh", "zh-CN": "zh", "zh_CN": "zh", "zh_Hans": "zh", "cn": "zh", "zh-sg": "zh", "zh_hans": "zh",
		"zh-tw": "zh-TW", "zh-Hant": "zh-TW", "zh-hk": "zh-TW", "zh-mo": "zh-TW", "tw": "zh-TW", "zh_TW": "zh-TW",
		"chinese": "zh", "中文": "zh", "ja": "ja", "ja-jp": "ja", "japanese": "ja", "jp": "ja",
		"ko": "ko", "ko-kr": "ko", "korean": "ko", "kr": "ko",
		"en": "en", "en-us": "en", "EN_GB": "en", "english": "en",
		// Locale spellings carry a codeset (L9): the normalizer strips it, the
		// English comparison must too.
		"en_US.UTF-8": "en", "en_US.utf8": "en", "EN_GB.UTF-8": "en", "en.UTF-8": "en",
		"es": "es", "es-es": "es", "spanish": "es", "fr": "fr", "fr-fr": "fr", "french": "fr", "de": "de", "de-de": "de", "german": "de",
		"ru": "ru", "ru-ru": "ru", "russian": "ru", "pt": "pt", "pt-br": "pt", "pt-pt": "pt", "portuguese": "pt", "vi": "vi", "vi-vn": "vi", "vietnamese": "vi",
	} {
		if got, ok := CanonicalLanguage(in); !ok || got != want {
			t.Errorf("CanonicalLanguage(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	// Unknown codes stay rejected, codeset or not.
	for _, in := range []string{"", "klingon", "it", "klingon.UTF-8"} {
		if got, ok := CanonicalLanguage(in); ok {
			t.Errorf("CanonicalLanguage(%q) = %q, true; want rejected", in, got)
		}
	}
	// SetLanguage lands on the English catalog for the locale spelling (L9:
	// /lang en_US.UTF-8 used to answer with the usage line).
	sh := &Shell{}
	sh.SetLanguage("en_US.UTF-8")
	if sh.language != "en" {
		t.Fatalf("SetLanguage(en_US.UTF-8) = %q, want en", sh.language)
	}
}

// ---- from zz_lan_inbox_test.go ----

type fakeLANInbox struct {
	pending  []LANChatPendingMessage
	approved []string
	rejected []string
	policies map[string]string
	trusted  []string
	sent     []string
}

func (f *fakeLANInbox) Available() bool                    { return true }
func (f *fakeLANInbox) Participants() []LANChatParticipant { return nil }
func (f *fakeLANInbox) SendBroadcast(text string) error    { f.sent = append(f.sent, text); return nil }
func (f *fakeLANInbox) SendDirect(nodeID, role, text string) error {
	f.sent = append(f.sent, "@"+nodeID+" "+text)
	return nil
}
func (f *fakeLANInbox) PendingAgentMessages() []LANChatPendingMessage { return f.pending }
func (f *fakeLANInbox) ApproveAgentMessage(id string) error {
	f.approved = append(f.approved, id)
	for i, p := range f.pending {
		if p.ID == id {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			break
		}
	}
	return nil
}
func (f *fakeLANInbox) RejectAgentMessage(id, reason string) error {
	f.rejected = append(f.rejected, id+":"+reason)
	for i, p := range f.pending {
		if p.ID == id {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			break
		}
	}
	return nil
}
func (f *fakeLANInbox) SetPeerApprovalPolicy(nick, policy string) {
	if f.policies == nil {
		f.policies = map[string]string{}
	}
	f.policies[nick] = policy
}
func (f *fakeLANInbox) TrustPeer(nodeID string, trusted bool) { f.trusted = append(f.trusted, nodeID) }

func newLANInboxShell(t *testing.T, inbox *fakeLANInbox) (*Shell, *opentui.App, tcell.SimulationScreen) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "lan-inbox", Backend: &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}, LANChat: inbox})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	return sh, app, sim
}

// A peer's human message lands in the transcript with the "# to reply" hint
// and the unread counter; a DM to this seat's agent is not shown here (audit S4#33).
func TestInboundLANChatShowsMessageAndCountsUnread(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	resizeInboxShell(t, app, sim, sh, 110)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "is CI green?"})
	waitText(t, app, sim, "[LAN Chat] alice: is CI green?")
	if sh.lanChatUnread != 1 || sh.lanChatLastSender.FromNick != "alice" {
		t.Fatalf("unread = %d, last sender = %+v", sh.lanChatUnread, sh.lanChatLastSender)
	}
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "bob_agent", FromNodeID: "n2", FromRole: "agent", Content: "result", ToAgent: true})
	if sh.lanChatUnread != 1 {
		t.Fatalf("an agent DM must not count as a human inbox message, unread = %d", sh.lanChatUnread)
	}
	for _, e := range sh.entries {
		if strings.Contains(e.Text, "bob_agent") {
			t.Fatalf("agent DM leaked into the transcript: %q", e.Text)
		}
	}
	// The unified inbox badge (U2) carries the LAN unread count: one unread
	// lan_dm item, named by kind, on the status bar.
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "1 pending (lan_dm)") {
		t.Fatalf("badge = %q, want the LAN unread inbox badge", got)
	}
	waitText(t, app, sim, "1 pending (lan_dm)")
	if n, top, ok := sh.inbox.Unread(); !ok || n != 1 || top != InboxLANDM {
		t.Fatalf("inbox unread = (%d, %v, %v), want one lan_dm item", n, top, ok)
	}
}

// "#" enters chat mode addressed to the last sender and clears the counter.
func TestHashPrefillsReplyToLastSender(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	waitForUI(t, app, "unread counted", func() bool { return sh.lanChatUnread == 1 })
	sim.InjectKey(tcell.KeyRune, '#', 0)
	waitForUI(t, app, "chat mode prefilled", func() bool {
		return sh.composerMode == composerChat && sh.composer.Value() == "@alice "
	})
	if sh.lanChatUnread != 0 {
		t.Fatalf("unread after # = %d, want 0", sh.lanChatUnread)
	}
	// The reply resolves the LAN inbox items with the counter (U2).
	if n, _, ok := sh.inbox.Unread(); ok || n != 0 {
		t.Fatalf("inbox still has %d unread after the reply", n)
	}
}

// A pending agent DM opens the approval dialog; enter approves once, a sets
// "always" for the nick, n rejects with a reason; the dialog closes when the
// queue is empty (audit S4#35, F7).
func TestLANChatApprovalDialogDecisions(t *testing.T) {
	inbox := &fakeLANInbox{pending: []LANChatPendingMessage{
		{ID: "m1", FromNick: "bob_agent", FromNodeID: "node-bob-123456", FromRole: "agent", Content: "run the tests"},
		{ID: "m2", FromNick: "carol_agent", FromNodeID: "node-carol", FromRole: "agent", Content: "deploy"},
	}}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.RequestLANChatApproval()
	waitForUI(t, app, "approval dialog open", func() bool { return sh.lanChatApproval != nil })
	waitText(t, app, sim, "run the tests")
	waitText(t, app, sim, "2 pending")

	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "first approved", func() bool { return len(inbox.approved) == 1 && inbox.approved[0] == "m1" })
	waitText(t, app, sim, "deploy")

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "always approved", func() bool {
		return len(inbox.approved) == 2 && inbox.approved[1] == "m2" && inbox.policies["carol_agent"] == "always"
	})
	waitForUI(t, app, "dialog closed when the queue is empty", func() bool { return sh.lanChatApproval == nil })

	inbox.pending = []LANChatPendingMessage{{ID: "m3", FromNick: "dave_agent", FromNodeID: "node-dave", FromRole: "agent", Content: "rm -rf"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "dialog reopened", func() bool { return sh.lanChatApproval != nil })
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app, "rejected", func() bool { return len(inbox.rejected) == 1 && inbox.rejected[0] == "m3:rejected by host" })
	inbox.pending = []LANChatPendingMessage{{ID: "m4", FromNick: "erin_agent", FromNodeID: "node-erin", FromRole: "agent", Content: "build"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "dialog reopened for erin", func() bool { return sh.lanChatApproval != nil })
	sim.InjectKey(tcell.KeyRune, 't', 0)
	waitForUI(t, app, "trusted and approved", func() bool {
		return len(inbox.trusted) == 1 && inbox.trusted[0] == "node-erin" && len(inbox.approved) == 3 && inbox.approved[2] == "m4"
	})

	// y approves once, as the legacy popup did.
	inbox.pending = []LANChatPendingMessage{{ID: "m5", FromNick: "frank_agent", FromNodeID: "node-frank", FromRole: "agent", Content: "lint"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "dialog reopened for frank", func() bool { return sh.lanChatApproval != nil })
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	waitForUI(t, app, "y approved once", func() bool {
		return len(inbox.approved) == 4 && inbox.approved[3] == "m5" && len(inbox.policies) == 1
	})
}

// The LAN inbox strings follow the language: zh transcript line, dialog hint
// and the "nothing pending" answer.
func TestLANChatInboxStringsTranslatedInZh(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, _ := newLANInboxShell(t, inbox)
	uiEval(t, app, func() bool { sh.SetLanguage("zh-CN"); return true })
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "n1", FromRole: "human", Content: "hi"})
	// Checked at the model: the simulation screen interleaves stale wide-rune
	// cells, so zh text is not matched on screen.
	waitForUI(t, app, "zh transcript line", func() bool {
		for _, e := range sh.entries {
			if strings.Contains(e.Text, "[局域网聊天] alice：hi — # 回复") {
				return true
			}
		}
		return false
	})
	inbox.pending = []LANChatPendingMessage{{ID: "m1", FromNick: "bob_agent", FromNodeID: "node-bob", FromRole: "agent", Content: "run"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "approval dialog open", func() bool { return sh.lanChatApproval != nil })
	texts := uiEval(t, app, func() [2]string {
		return [2]string{sh.lanChatApproval.body.Value, sh.lanChatApproval.hint.Value}
	})
	body, hint := texts[0], texts[1]
	if !strings.Contains(body, "请求本代理执行") || !strings.Contains(hint, "enter 批准一次 · a 总是允许该昵称") {
		t.Fatalf("zh dialog body=%q hint=%q", body, hint)
	}
}

// With nothing pending the dialog does not open and /lanchat approvals says so.
func TestLANChatApprovalNothingPending(t *testing.T) {
	inbox := &fakeLANInbox{}
	sh, app, sim := newLANInboxShell(t, inbox)
	sh.RequestLANChatApproval()
	waitForUI(t, app, "no dialog", func() bool { return sh.lanChatApproval == nil })
	typeAndEnter(sim, "/lanchat approvals")
	waitText(t, app, sim, "No pending LAN chat approvals")
}
