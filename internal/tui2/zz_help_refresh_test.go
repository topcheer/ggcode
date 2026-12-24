package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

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
		"es": "es", "es-es": "es", "spanish": "es", "fr": "fr", "fr-fr": "fr", "french": "fr", "de": "de", "de-de": "de", "german": "de",
		"ru": "ru", "ru-ru": "ru", "russian": "ru", "pt": "pt", "pt-br": "pt", "pt-pt": "pt", "portuguese": "pt", "vi": "vi", "vi-vn": "vi", "vietnamese": "vi",
	} {
		if got, ok := CanonicalLanguage(in); !ok || got != want {
			t.Errorf("CanonicalLanguage(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	// Unknown codes stay rejected.
	for _, in := range []string{"", "klingon", "it"} {
		if got, ok := CanonicalLanguage(in); ok {
			t.Errorf("CanonicalLanguage(%q) = %q, true; want rejected", in, got)
		}
	}
}
