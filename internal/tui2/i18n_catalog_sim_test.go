package tui2

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// TestCatalogLanguagesRenderChrome: a shell started in zh-TW / ja / ko draws
// its panel chrome from that language's catalog (help title and filter,
// plugins, MCP, the palette, the composer placeholder, the sidebar toggle
// hint) and the English labels are gone; /lang en restores them. Each
// language's catalog is pinned through the catalog itself, so the test reads
// the expectations from the table it ships.
func TestCatalogLanguagesRenderChrome(t *testing.T) {
	for _, lang := range catalogLanguages() {
		cat := langCatalog(lang)
		if len(cat) == 0 {
			t.Fatalf("%s catalog is empty", lang)
		}
		sim := newSim(t, 110, 32)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		sh := New(Options{
			App: app, SessionName: "i18n-" + lang, Backend: &fakeBackend{}, Language: lang,
			PluginProvider: func() []PluginInfo { return nil },
			MCPProvider:    func() []MCPInfo { return nil },
		})
		startRun(t, app)
		waitForUI(t, app, lang+" composer placeholder", func() bool {
			return sh.composer != nil && sh.composer.Placeholder == cat[composerIdlePlaceholder]
		})
		if cat[composerIdlePlaceholder] == composerIdlePlaceholder {
			t.Errorf("%s: composer placeholder is untranslated", lang)
		}
		if sh.sidebarToggleHint == nil {
			t.Fatalf("%s: sidebar toggle hint not built", lang)
		}
		if got := sh.sidebarToggleHint.Value; got != cat["ctrl+b sidebar"] {
			t.Errorf("%s: sidebar toggle hint = %q, want %q", lang, got, cat["ctrl+b sidebar"])
		}
		if got := sh.welcomeText(welcomeHints[0], 110); got != cat[welcomeHints[0].full] && got != cat[welcomeHints[0].compact] {
			t.Errorf("%s: welcome hint = %q", lang, got)
		}

		typeAndEnter(sim, "/help")
		waitForUI(t, app, lang+" help opens", func() bool { return sh.helpDLG != nil })
		if got := sh.helpDLG.Title.Value; got != cat["Help & shortcuts"] {
			t.Errorf("%s: help title = %q, want %q", lang, got, cat["Help & shortcuts"])
		}
		if cat["Help & shortcuts"] == "Help & shortcuts" {
			t.Errorf("%s: help title is untranslated", lang)
		}
		// Only the zh family has a translated help body (catalog charter).
		wantDoc := helpText
		if zhFamily(lang) {
			wantDoc = helpTextZH
		}
		if got := helpDocumentFor(sh.language); got != wantDoc {
			t.Errorf("%s: help document family mismatch", lang)
		}
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, lang+" help closes", func() bool { return !sh.helpOpen })

		typeAndEnter(sim, "/mcp")
		waitForUI(t, app, lang+" mcp opens", func() bool { return sh.mcpPanel != nil })
		if got := sh.mcpPanel.cfg.Title; got != cat["MCP servers"] {
			t.Errorf("%s: mcp title = %q, want %q", lang, got, cat["MCP servers"])
		}
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, lang+" mcp closes", func() bool { return sh.mcpPanel == nil })

		uiEval(t, app, func() bool { s := sh; s.OpenPalette(); return true })
		waitForUI(t, app, lang+" palette opens", func() bool { return sh.paletteOpen })
		if got := sh.paletteDLG.Title.Value; got != cat["Commands"] {
			t.Errorf("%s: palette title = %q, want %q", lang, got, cat["Commands"])
		}
		// Palette rows render their titles through the catalog.
		var paletteLabels []string
		uiEval(t, app, func() bool {
			for _, c := range sh.paletteCmds {
				if _, ok := cat[c.title]; ok {
					paletteLabels = append(paletteLabels, c.title)
				}
			}
			return true
		})
		if len(paletteLabels) == 0 {
			t.Errorf("%s: no palette titles are cataloged", lang)
		}
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, lang+" palette closes", func() bool { return !sh.paletteOpen })

		// English round trip: the same shell back to en shows the keys again.
		uiEval(t, app, func() bool { sh.SetLanguage("en"); return true })
		if got := sh.composer.Placeholder; got != composerIdlePlaceholder {
			t.Errorf("%s -> en: composer placeholder = %q", lang, got)
		}
		typeAndEnter(sim, "/help")
		waitForUI(t, app, lang+" english help opens", func() bool { return sh.helpDLG != nil })
		if got := sh.helpDLG.Title.Value; got != "Help & shortcuts" {
			t.Errorf("%s -> en: help title = %q", lang, got)
		}
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, lang+" english help closes", func() bool { return !sh.helpOpen })
	}
}

// TestCatalogLanguagesApprovalDialog: the S3#57 approval dialog renders from
// each catalog (title, action labels, footer) and leaves no English label.
// waitStripped waits until the screen (with every blank removed - the sim
// reports the trailing cell of each wide glyph as a blank) contains want.
func waitStripped(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, want string) {
	t.Helper()
	needle := strings.ReplaceAll(want, " ", "")
	waitForUI(t, app, "screen shows "+needle, func() bool {
		return strings.Contains(strings.ReplaceAll(screenText(sim), " ", ""), needle)
	})
}

// The session-switch palette title is composed from a catalog pattern: the
// pre-fix code built "Switch session: <title>" first and looked that up, so
// the row stayed English on every non-English palette (#6235 review).
func TestCatalogLanguagesSessionSwitchRowTranslated(t *testing.T) {
	for _, lang := range catalogLanguages() {
		sim := newSim(t, 110, 30)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
		sh := New(Options{App: app, SessionName: "switch-" + lang, Backend: backend, Language: lang,
			Sessions: []SessionSummary{{ID: "sess-1", Title: "demo"}, {ID: "sess-2", Title: "current"}}})
		sh.SetSessions(sh.sessions, "sess-2")
		cat := langCatalog(lang)
		want := fmt.Sprintf(cat["Switch session: %s"], "demo")
		var got string
		for _, c := range sh.paletteCommands() {
			if c.id == "session.switch.sess-1" {
				got = c.title
			}
		}
		if got != want {
			t.Errorf("%s: session-switch row = %q, want the catalog pattern %q", lang, got, want)
		}
	}
}

func TestCatalogLanguagesApprovalDialog(t *testing.T) {
	for _, lang := range catalogLanguages() {
		cat := langCatalog(lang)
		if len(cat) == 0 {
			t.Fatalf("%s catalog is empty", lang)
		}
		sim := newSim(t, 110, 30)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
		backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
			_ = req.OnApproval(ctx, "write_file", `{"path":"a.txt","content":"x"}`)
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
			req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
			return nil
		}
		sh := New(Options{App: app, SessionName: "approval-" + lang, Backend: backend, Language: lang})
		startRun(t, app)
		typeAndEnter(sim, "write files")
		waitForUI(t, app, lang+" approval opens", func() bool { return sh.approval != nil })
		// The action rows render a frame after the dialog exists (visible under
		// -race when another test ran just before): wait for the last row.
		waitStripped(t, app, sim, cat["esc deny · enter allow"])
		if got := sh.approval.dialog.Title.Value; got != cat["Permission required"] {
			t.Errorf("%s: approval title = %q, want %q", lang, got, cat["Permission required"])
		}
		text := strings.ReplaceAll(screenText(sim), " ", "")
		for _, k := range []string{"Allow once [y]", "Always allow [a]", "Allow for this session [p]", "Deny [n]", "Actions", "esc deny · enter allow"} {
			if want := strings.ReplaceAll(cat[k], " ", ""); !strings.Contains(text, want) {
				t.Errorf("%s: approval dialog missing %q:\n%s", lang, want, text)
			}
			if cat[k] == k {
				t.Errorf("%s: %q is untranslated", lang, k)
			}
		}
		for _, unwanted := range []string{"Allowonce", "Alwaysallow", "Allowforthissession", "Deny[n]", "enterallow"} {
			if strings.Contains(text, unwanted) {
				t.Errorf("%s: approval dialog still shows English %q:\n%s", lang, unwanted, text)
			}
		}
		// The status is one catalog sentence with the tool name in place (L2b g).
		if want := fmt.Sprintf(cat["Waiting for approval: %s"], "write_file"); sh.statusRaw != want {
			t.Errorf("%s: approval status = %q, want %q", lang, sh.statusRaw, want)
		}
	}
}

// TestHomeWarnTextFollowsCatalogs: the HOME warning (pre-Shell) reads each
// catalog: every catalog language gets its own copy, English stays.
func TestHomeWarnTextFollowsCatalogs(t *testing.T) {
	for _, lang := range catalogLanguages() {
		cat := langCatalog(lang)
		title, message, cont, exit := homeWarnText(strings.ToLower(lang))
		if title != cat["⚠  You are in your HOME directory"] || message != cat["ggcode works best when launched inside a project directory.\nRunning in HOME may expose personal files and produce noisy results.\n\nPlease cd into your project folder and try again."] {
			t.Errorf("%s: home warn title/message not from the catalog: %q / %q", lang, title, message)
		}
		if cont != cat["Continue anyway"] || exit != cat["Exit — I'll cd into a project first"] {
			t.Errorf("%s: home warn labels not from the catalog: %q / %q", lang, cont, exit)
		}
		if strings.Contains(title, "你正在") || strings.Contains(title, "You are in") {
			t.Errorf("%s: home warn title is not translated: %q", lang, title)
		}
	}
	if title, _, _, _ := homeWarnText("en"); title != "⚠  You are in your HOME directory" {
		t.Errorf("en home warn title = %q", title)
	}
}
