package tui2

import (
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

type settingsFormState struct {
	dlg      *widgets.Dialog
	theme    *widgets.Input
	language *widgets.Input
	mode     *widgets.Input
	maxIter  *widgets.Input
	timeout  *widgets.Input
	errText  *widgets.Text
}

// OpenSettingsForm edits the safe subset of user configuration.
func (s *Shell) OpenSettingsForm() {
	if s.settingsForm != nil || s.approval != nil {
		return
	}
	if s.opts.SettingsProvider == nil || s.opts.OnSettingsSave == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Settings editing is unavailable in this session."}, true)
		s.SetStatus("Settings unavailable")
		return
	}
	reopenPanel := s.configPanel != nil
	if reopenPanel {
		s.configPanel.close()
	}
	in := s.opts.SettingsProvider()
	th := s.theme
	st := &settingsFormState{}
	cleanup := func() {
		s.settingsForm = nil
		st.dlg = nil
		if reopenPanel {
			s.ui(func() { s.OpenConfig() })
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: "settings.form", Title: s.trUI("Edit settings"), Width: 82,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: th.Accent}, OnClose: cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	dlg.Body.Style.Gap = 1
	errText := widgets.NewText("settings.form.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	label := func(id, text string) {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
	}
	input := func(id, value, placeholder string) *widgets.Input {
		in := widgets.NewInput(id, widgets.InputOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: placeholder, Value: value,
			OnSubmit: func(string) { s.saveSettingsForm(st) }, OnCancel: dlg.Close,
		})
		dlg.Body.AddChild(in.Node)
		return in
	}
	label("settings.form.theme.label", "Theme (dark, light, high-contrast)")
	st.theme = input("settings.form.theme", in.Theme, "dark")
	label("settings.form.language.label", "Language")
	st.language = input("settings.form.language", in.Language, "en")
	label("settings.form.mode.label", "Default permission mode (supervised, bypass)")
	st.mode = input("settings.form.mode", in.DefaultMode, "bypass")
	label("settings.form.maxiter.label", "Max iterations (0 = unlimited)")
	st.maxIter = input("settings.form.maxiter", strconv.Itoa(in.MaxIterations), "0")
	label("settings.form.timeout.label", "Subagent timeout (Go duration, e.g. 30s, 5m; 0 = default)")
	st.timeout = input("settings.form.timeout", in.SubagentsTimeout, "0s")
	hint := widgets.NewText("settings.form.hint", widgets.TextOptions{Text: "ctrl+s save · esc cancel", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	saveBtn := widgets.NewButton("settings.form.save", widgets.ButtonOptions{Label: "Save", Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1), OnClick: func() { s.saveSettingsForm(st) }})
	cancelBtn := widgets.NewButton("settings.form.cancel", widgets.ButtonOptions{Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	saveBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.saveSettingsForm(st)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	st.dlg = dlg
	s.settingsForm = st
	r := route.Route{Kind: route.Dialog, ID: "settings.form"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: st.theme.Node, Modal: true, Close: dlg.Close, OnClose: cleanup})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) saveSettingsForm(st *settingsFormState) {
	if st == nil {
		return
	}
	st.errText.SetText("")
	in := SettingsInput{
		Theme: strings.TrimSpace(st.theme.Value()), Language: strings.TrimSpace(st.language.Value()),
		DefaultMode:   strings.ToLower(strings.TrimSpace(st.mode.Value())),
		MaxIterations: 0, SubagentsTimeout: strings.TrimSpace(st.timeout.Value()),
	}
	if canon, ok := CanonicalThemeName(in.Theme); ok {
		in.Theme = canon
	} else {
		st.errText.SetText("Unknown theme (use dark, light or high-contrast).")
		s.app.Focus(st.theme.Node)
		return
	}
	if canon, ok := CanonicalLanguage(in.Language); ok {
		in.Language = canon
	} else {
		st.errText.SetText(s.trUI("Language must be one of en, zh, zh-TW, ja, ko, es, fr, de, ru, pt, vi (the catalogs this interface renders)."))
		s.app.Focus(st.language.Node)
		return
	}
	if in.DefaultMode != "supervised" && in.DefaultMode != "bypass" && in.DefaultMode != "autopilot" {
		st.errText.SetText("Default mode must be supervised, bypass or autopilot.")
		s.app.Focus(st.mode.Node)
		return
	}
	n, err := strconv.Atoi(strings.TrimSpace(st.maxIter.Value()))
	if err != nil || n < 0 {
		st.errText.SetText("Max iterations must be a non-negative integer.")
		s.app.Focus(st.maxIter.Node)
		return
	}
	in.MaxIterations = n
	if _, err := time.ParseDuration(in.SubagentsTimeout); err != nil {
		st.errText.SetText("Subagent timeout must be a Go duration such as 30s or 5m.")
		s.app.Focus(st.timeout.Node)
		return
	}
	if err := s.opts.OnSettingsSave(in); err != nil {
		st.errText.SetText(compactOneLine(err.Error(), 120))
		return
	}
	if theme, name := ThemeByName(in.Theme); name != "" {
		s.theme = theme
		s.themeName = name
		s.opts.ThemeName = name
		s.app.Root().MarkDirty()
	}
	// Apply the language now: the settings form used to persist cfg.Language
	// without touching the running shell, so the UI stayed in the old
	// language until a restart (audit S5#65).
	s.SetLanguage(in.Language)
	st.dlg.Close()
	s.toast("Settings saved", s.theme.Success)
	s.SetStatus("Settings saved")
}
