package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// newLangShell builds an English shell whose /lang hook records the persisted
// code, the way cmd/ggcode wires OnLanguageChange to cfg.Save.
func newLangShell(t *testing.T, name string) (*Shell, *opentui.App, tcell.SimulationScreen, *[]string) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var persisted []string
	sh := New(Options{
		App: app, SessionName: name, Backend: &fakeBackend{},
		OnLanguageChange: func(lang string) error { persisted = append(persisted, lang); return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	return sh, app, sim, &persisted
}

// lastEntry returns the newest transcript entry once one more than before
// has been appended.
func lastEntry(t *testing.T, app *opentui.App, sh *Shell, before int) string {
	t.Helper()
	waitForUI(t, app, "transcript entry appended", func() bool { return len(sh.entries) > before })
	return sh.entries[len(sh.entries)-1].Text
}

// TestLangSlashAcceptsCatalogLanguages: /lang zh-TW|ja|ko switches live and
// persists the canonical code (the registry maps it back to its catalog on
// the next start), with a per-language transcript line and status prefix.
func TestLangSlashAcceptsCatalogLanguages(t *testing.T) {
	sh, app, sim, persisted := newLangShell(t, "lang-catalogs")
	for _, tc := range []struct{ typed, canon, message string }{
		{"zh-TW", "zh-TW", "介面語言已切換為繁體中文"},
		{"zh-hk", "zh-TW", "介面語言已切換為繁體中文"},
		{"ja", "ja", "日本語に切り替えました"},
		{"korean", "ko", "한국어로 전환했습니다"},
		{"zh-CN", "zh", "界面语言已切换为中文"},
		{"en", "en", "Language set to English"},
	} {
		before := len(sh.entries)
		typeAndEnter(sim, "/lang "+tc.typed)
		if got := lastEntry(t, app, sh, before); !strings.Contains(got, tc.message) {
			t.Errorf("/lang %s: transcript line %q lacks %q", tc.typed, got, tc.message)
		}
		if sh.language != tc.canon {
			t.Errorf("/lang %s: language = %q, want %q", tc.typed, sh.language, tc.canon)
		}
		if got := (*persisted)[len(*persisted)-1]; got != tc.canon {
			t.Errorf("/lang %s persisted %q, want %q", tc.typed, got, tc.canon)
		}
		// The status prefix is translated too (zh reads "语言："), so only the
		// canonical code is pinned.
		if !strings.HasSuffix(sh.statusRaw, tc.canon) {
			t.Errorf("/lang %s: status = %q", tc.typed, sh.statusRaw)
		}
	}
}

// TestLangSlashPendingAndUnknownCodes: the L2 codes answer with the
// "coming in the next release" line and leave the language untouched;
// anything else gets the usage line.
func TestLangSlashPendingAndUnknownCodes(t *testing.T) {
	sh, app, sim, persisted := newLangShell(t, "lang-pending")
	before := sh.language // "" is English for a shell that never switched
	for _, tc := range []struct{ typed, norm string }{{"es", "es"}, {"fr", "fr"}, {"FR", "fr"}, {"de", "de"}, {"ru", "ru"}, {"pt", "pt"}, {"pt-BR", "pt"}, {"vi", "vi"}} {
		n := len(sh.entries)
		typeAndEnter(sim, "/lang "+tc.typed)
		answer := lastEntry(t, app, sh, n)
		if !strings.Contains(answer, "is coming in the next release") || !strings.HasPrefix(answer, tc.norm+" ") {
			t.Errorf("/lang %s: answer %q", tc.typed, answer)
		}
		if sh.language != before || len(*persisted) != 0 {
			t.Fatalf("/lang %s switched language to %q (persisted %v)", tc.typed, sh.language, *persisted)
		}
	}
	n := len(sh.entries)
	typeAndEnter(sim, "/lang klingon")
	if got := lastEntry(t, app, sh, n); got != "Usage: /lang en|zh|zh-TW|ja|ko" {
		t.Errorf("/lang klingon: answer %q", got)
	}
	if sh.language != before {
		t.Fatalf("/lang klingon switched language to %q", sh.language)
	}
}

// TestLangSlashPendingLineTranslatedInZh: the pending / usage lines are
// catalog keys, so a zh shell reads them in Chinese.
func TestLangSlashPendingLineTranslatedInZh(t *testing.T) {
	sh, app, sim, _ := newLangShell(t, "lang-pending-zh")
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
	n := len(sh.entries)
	typeAndEnter(sim, "/lang fr")
	want := strings.Replace(zhUIStrings["%s is coming in the next release; interface languages available now: en, zh, zh-TW, ja, ko"], "%s", "fr", 1)
	if got := lastEntry(t, app, sh, n); got != want {
		t.Errorf("zh pending line = %q, want %q", got, want)
	}
	n = len(sh.entries)
	typeAndEnter(sim, "/lang klingon")
	if got := lastEntry(t, app, sh, n); got != zhUIStrings["Usage: /lang en|zh|zh-TW|ja|ko"] {
		t.Errorf("zh usage line = %q", got)
	}
}
