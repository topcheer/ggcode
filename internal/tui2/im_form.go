package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

type imFormState struct {
	original  string
	dlg       *widgets.Dialog
	name      *widgets.Input
	platform  *widgets.Input
	workspace *widgets.Input
	envNames  *widgets.Textarea
	enabled   bool
	toggleBtn *widgets.Button
	errText   *widgets.Text
}

// OpenIMForm opens a create/edit form for an IM adapter configuration.
func (s *Shell) OpenIMForm(original string) {
	if s.imForm != nil || s.approval != nil {
		return
	}
	if s.opts.IMConfigProvider == nil || s.opts.OnIMSave == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "IM configuration editing is unavailable in this session."}, true)
		s.SetStatus("IM editing unavailable")
		return
	}
	reopenPanel := s.imPanel != nil
	if reopenPanel {
		s.imPanel.close()
	}
	var cfg IMAdapterConfigInfo
	if original != "" {
		found := false
		for _, c := range s.opts.IMConfigProvider() {
			if c.Name == original {
				cfg = c
				found = true
				break
			}
		}
		if !found {
			s.toast("IM adapter not found", s.theme.Warning)
			return
		}
	}
	title := "New IM adapter"
	if original != "" {
		title = "Edit IM adapter"
	}
	th := s.theme
	st := &imFormState{original: original, enabled: cfg.Enabled}
	cleanup := func() {
		s.imForm = nil
		st.dlg = nil
		if reopenPanel {
			s.ui(func() { s.OpenIM() })
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: "im.form", Title: title, Width: 88, ScrollBody: true,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: th.Accent}, OnClose: cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	dlg.Card.Style.Height = core.Percent(88)
	dlg.Body.Style.Gap = 1
	errText := widgets.NewText("im.form.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	toggle := widgets.NewButton("im.form.enabled", widgets.ButtonOptions{
		Label: fmt.Sprintf("Enabled: %v", st.enabled), Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() {
			st.enabled = !st.enabled
			st.toggleBtn.SetLabel(fmt.Sprintf("Enabled: %v", st.enabled))
		},
	})
	st.toggleBtn = toggle
	dlg.Body.AddChild(toggle.Node)
	label := func(id, text string) {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
	}
	input := func(id, value, placeholder string) *widgets.Input {
		in := widgets.NewInput(id, widgets.InputOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: placeholder, Value: value,
			OnSubmit: func(string) { s.saveIMForm(st) }, OnCancel: dlg.Close,
		})
		dlg.Body.AddChild(in.Node)
		return in
	}
	label("im.form.name.label", "Adapter name")
	st.name = input("im.form.name", cfg.Name, "slack, telegram, discord…")
	label("im.form.platform.label", "Platform (slack, telegram, discord, feishu, …)")
	st.platform = input("im.form.platform", cfg.Platform, "slack")
	label("im.form.workspace.label", "Workspace binding")
	st.workspace = input("im.form.workspace", cfg.Workspace, "current workspace path or name")
	label("im.form.env.label", "Credential env variable names (comma separated; values are never shown)")
	env := widgets.NewTextarea("im.form.env", widgets.TextareaOptions{
		Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: "SLACK_BOT_TOKEN, SLACK_APP_TOKEN",
		Value: strings.Join(cfg.EnvNames, ", "), MinLines: 2, MaxLines: 4, EnterSubmits: false, OnCancel: dlg.Close,
	})
	dlg.Body.AddChild(env.Node)
	st.envNames = env
	hint := widgets.NewText("im.form.hint", widgets.TextOptions{Text: "ctrl+s save · esc cancel", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	saveBtn := widgets.NewButton("im.form.save", widgets.ButtonOptions{Label: "Save", Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1), OnClick: func() { s.saveIMForm(st) }})
	cancelBtn := widgets.NewButton("im.form.cancel", widgets.ButtonOptions{Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.saveIMForm(st)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	st.dlg = dlg
	s.imForm = st
	r := route.Route{Kind: route.Dialog, ID: "im.form"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: st.name.Node, Modal: true, Close: dlg.Close, OnClose: cleanup})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) saveIMForm(st *imFormState) {
	if st == nil {
		return
	}
	st.errText.SetText("")
	var envNames []string
	for _, part := range strings.Split(st.envNames.Value(), ",") {
		if name := strings.TrimSpace(part); name != "" {
			envNames = append(envNames, name)
		}
	}
	in := IMAdapterConfigInfo{
		Name: strings.TrimSpace(st.name.Value()), Platform: strings.ToLower(strings.TrimSpace(st.platform.Value())),
		Enabled: st.enabled, Workspace: strings.TrimSpace(st.workspace.Value()), EnvNames: envNames,
	}
	if in.Name == "" {
		st.errText.SetText("Adapter name is required.")
		s.app.Focus(st.name.Node)
		return
	}
	if in.Platform == "" {
		st.errText.SetText("Platform is required.")
		s.app.Focus(st.platform.Node)
		return
	}
	if err := s.opts.OnIMSave(st.original, in); err != nil {
		st.errText.SetText(compactOneLine(err.Error(), 120))
		return
	}
	st.dlg.Close()
	if st.original == "" {
		s.toast("Created IM adapter "+in.Name, s.theme.Success)
		s.SetStatus("IM adapter created")
	} else {
		s.toast("Updated IM adapter "+in.Name, s.theme.Success)
		s.SetStatus("IM adapter updated")
	}
}
