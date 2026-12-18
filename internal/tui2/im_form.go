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

type imFormField struct {
	spec  imFieldSpec
	input *widgets.Input
}

type imFormState struct {
	original       string
	platform       imPlatformSpec
	returnPanel    bool
	returnPlatform string
	dlg            *widgets.Dialog
	name           *widgets.Input
	workspace      *widgets.Input
	fields         []imFormField
	enabled        bool
	toggleBtn      *widgets.Button
	errText        *widgets.Text
	originalExtra  map[string]string
}

type imPickerState struct {
	dlg      *widgets.Dialog
	list     *widgets.Select
	detail   *widgets.Text
	picked   bool
	wasPanel bool
}

// OpenIMPlatformPicker starts the new-adapter flow with a platform catalog.
func (s *Shell) OpenIMPlatformPicker() {
	if s.imPicker != nil || s.imForm != nil || s.approval != nil {
		return
	}
	if s.opts.IMConfigProvider == nil || s.opts.OnIMSave == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "IM configuration editing is unavailable in this session."}, true)
		s.SetStatus("IM editing unavailable")
		return
	}
	wasPanel := s.imPanel != nil
	if wasPanel {
		s.imPanel.close()
	}
	th := s.theme
	items := make([]widgets.SelectItem, 0, len(imPlatformSpecs))
	for _, spec := range imPlatformSpecs {
		items = append(items, widgets.SelectItem{ID: spec.ID, Label: spec.Title, Description: spec.Summary})
	}
	detail := widgets.NewText("im.picker.detail", widgets.TextOptions{Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord})
	list := widgets.NewSelect("im.picker.list", widgets.SelectOptions{
		Items: items, Style: core.Style{Fg: th.Text}, SelectedStyle: core.Style{Bg: th.Accent, Fg: th.Bg, Bold: true},
		HoverStyle: core.Style{Bg: th.Panel, Fg: th.Text}, Description: core.Style{Fg: th.Muted}, MaxVisible: 18,
	})
	list.Node.Style.FlexGrow = 1
	list.Node.Style.MinHeight = core.Px(6)
	st := &imPickerState{list: list, detail: detail, wasPanel: wasPanel}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: "im.picker", Title: "Add IM adapter", Width: 92, ScrollBody: true,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: th.Accent}, OnClose: func() {
			s.imPicker = nil
			if wasPanel && !st.picked {
				s.ui(func() { s.OpenIM() })
			}
		},
	})
	st.dlg = dlg
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	dlg.Card.Style.Height = core.Percent(80)
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(list.Node)
	detail.Node.Style.Height = core.Px(3)
	dlg.Body.AddChild(detail.Node)
	update := func() {
		if item, ok := list.SelectedItem(); ok {
			if spec, ok := imPlatformByID(item.ID); ok {
				detail.SetText(spec.Setup)
			}
		}
	}
	list.OnMove = func(int) { update() }
	list.OnSelect = func(item widgets.SelectItem, _ int) { s.chooseIMPlatform(item.ID) }
	update()
	cancel := widgets.NewButton("im.picker.cancel", widgets.ButtonOptions{Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	cancel.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(cancel.Node)
	s.imPicker = st
	r := route.Route{Kind: route.Dialog, ID: "im.picker"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: list.Node, Modal: true, Close: dlg.Close, OnClose: dlg.Close})
	if !s.nav.Push(r) {
		s.imPicker = nil
		dlg.Close()
	}
}

func (s *Shell) chooseIMPlatform(platformID string) {
	if s.imPicker == nil {
		return
	}
	spec, ok := imPlatformByID(platformID)
	if !ok {
		return
	}
	s.imPicker.picked = true
	s.imPicker.dlg.Close()
	s.ui(func() { s.openIMFormFor(spec, "", true, "") })
}

// OpenIMForm edits an existing adapter using its detected platform.
func (s *Shell) OpenIMForm(original string) {
	if s.opts.IMConfigProvider == nil {
		return
	}
	var cfg IMAdapterConfigInfo
	for _, c := range s.opts.IMConfigProvider() {
		if c.Name == original {
			cfg = c
			break
		}
	}
	spec, ok := imPlatformByID(cfg.Platform)
	if !ok {
		spec, _ = imPlatformByID("custom")
	}
	s.openIMFormFor(spec, original, true, "")
}

func (s *Shell) openIMFormFor(spec imPlatformSpec, original string, returnPanel bool, returnPlatform string) {
	if s.imForm != nil || s.approval != nil {
		return
	}
	if s.imPanel != nil {
		s.imPanel.close()
		s.imPanel = nil
	}
	if s.opts.IMConfigProvider == nil || s.opts.OnIMSave == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "IM configuration editing is unavailable in this session."}, true)
		return
	}
	var cfg IMAdapterConfigInfo
	if original != "" {
		for _, c := range s.opts.IMConfigProvider() {
			if c.Name == original {
				cfg = c
				break
			}
		}
	}
	if cfg.Platform == "" {
		cfg.Platform = spec.ID
	}
	if cfg.Name == "" {
		cfg.Name = spec.ID
	}
	if cfg.Workspace == "" {
		cfg.Workspace = strings.TrimSpace(s.info().WorkingDir)
	}
	if !cfg.Enabled && original == "" {
		cfg.Enabled = true
	}
	th := s.theme
	st := &imFormState{original: original, platform: spec, returnPanel: returnPanel, returnPlatform: returnPlatform, enabled: cfg.Enabled, originalExtra: cfg.Extra}
	cleanup := func() {
		s.imForm = nil
		st.dlg = nil
		if returnPanel {
			platform := st.returnPlatform
			s.ui(func() {
				if platform != "" {
					s.OpenIMPlatformPanel(platform)
					return
				}
				s.OpenIM()
			})
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID: "im.form", Title: "Setup " + spec.Title, Width: 94, ScrollBody: true,
		Style: core.Style{Bg: th.Surface, Fg: th.Text}, BorderStyle: core.Style{Fg: th.Accent}, OnClose: cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) { ctx.Fill(n.Bounds, core.Style{Bg: th.Bg}) }
	dlg.Card.Style.Height = core.Percent(90)
	dlg.Body.Style.Gap = 1
	errText := widgets.NewText("im.form.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	intro := widgets.NewText("im.form.intro", widgets.TextOptions{Text: spec.Summary + " — " + spec.Setup, Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord})
	intro.Node.Style.Height = core.Px(2)
	dlg.Body.AddChild(intro.Node)
	label := func(id, text string) {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
	}
	input := func(id, value, placeholder string, secret bool) *widgets.Input {
		var mask rune
		if secret {
			mask = '•'
		}
		in := widgets.NewInput(id, widgets.InputOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: placeholder, Value: value, Mask: mask,
			OnSubmit: func(string) { s.saveIMForm(st) }, OnCancel: dlg.Close,
		})
		dlg.Body.AddChild(in.Node)
		return in
	}
	label("im.form.name.label", "Adapter name")
	st.name = input("im.form.name", cfg.Name, "unique name", false)
	label("im.form.workspace.label", "Workspace binding")
	st.workspace = input("im.form.workspace", cfg.Workspace, "current workspace path", false)
	toggle := widgets.NewButton("im.form.enabled", widgets.ButtonOptions{
		Label: fmt.Sprintf("Enabled: %v", st.enabled), Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() {
			st.enabled = !st.enabled
			st.toggleBtn.SetLabel(fmt.Sprintf("Enabled: %v", st.enabled))
		},
	})
	st.toggleBtn = toggle
	dlg.Body.AddChild(toggle.Node)
	for _, field := range spec.Fields {
		label("im.form."+field.Key+".label", field.Label)
		value := cfg.Extra[field.Key]
		placeholder := field.Placeholder
		if field.Secret && original != "" && value != "" {
			// Never echo an existing secret; leave blank to keep it.
			value = ""
			placeholder = "•••• (leave blank to keep current)"
		}
		st.fields = append(st.fields, imFormField{spec: field, input: input("im.form."+field.Key, value, placeholder, field.Secret)})
		if field.Hint != "" {
			h := widgets.NewText("im.form."+field.Key+".hint", widgets.TextOptions{Text: field.Hint, Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord})
			h.Node.Style.Height = core.Px(1)
			dlg.Body.AddChild(h.Node)
		}
	}
	hint := widgets.NewText("im.form.hint", widgets.TextOptions{Text: "ctrl+s save · esc cancel", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	if original == "" {
		back := widgets.NewButton("im.form.back", widgets.ButtonOptions{Label: "Back", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: func() {
			st.dlg.Close()
			s.ui(s.OpenIMPlatformPicker)
		}})
		dlg.Footer.AddChild(back.Node)
		back.Node.Style.FlexShrink = 0
	}
	saveBtn := widgets.NewButton("im.form.save", widgets.ButtonOptions{Label: "Save & connect", Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1), OnClick: func() { s.saveIMForm(st) }})
	cancelBtn := widgets.NewButton("im.form.cancel", widgets.ButtonOptions{Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	saveBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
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
	in := IMAdapterConfigInfo{
		Name: strings.TrimSpace(st.name.Value()), Platform: st.platform.ID,
		Enabled: st.enabled, Workspace: strings.TrimSpace(st.workspace.Value()),
		Extra: map[string]string{},
	}
	if in.Name == "" {
		st.errText.SetText("Adapter name is required.")
		s.app.Focus(st.name.Node)
		return
	}
	if in.Workspace == "" {
		st.errText.SetText("Workspace binding is required.")
		s.app.Focus(st.workspace.Node)
		return
	}
	// Preserve keys the platform form does not expose (for example custom
	// adapter options added by the runtime).
	for k, v := range st.originalExtra {
		in.Extra[k] = v
	}
	for _, field := range st.fields {
		value := strings.TrimSpace(field.input.Value())
		if value == "" && field.spec.Secret && st.original != "" {
			if existing, ok := st.originalExtra[field.spec.Key]; ok {
				value = existing
			}
		}
		if field.spec.Required && value == "" {
			st.errText.SetText(field.spec.Label + " is required.")
			s.app.Focus(field.input.Node)
			return
		}
		if field.spec.Validate != nil && value != "" {
			if err := field.spec.Validate(value); err != nil {
				st.errText.SetText(field.spec.Label + ": " + err.Error())
				s.app.Focus(field.input.Node)
				return
			}
		}
		if value != "" || !field.spec.Secret {
			in.Extra[field.spec.Key] = value
		}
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
