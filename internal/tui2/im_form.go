package tui2

import (
	"fmt"
	"sort"
	"strings"

	"github.com/topcheer/ggcode/internal/secretfield"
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

// imKVField is one free-form form row: an extra key the platform spec does not
// cover, or an "env.NAME" environment variable (S4#21). nodes are the dialog
// children removed when the row is deleted.
type imKVField struct {
	key    string
	input  *widgets.Input
	delBtn *widgets.Button
	nodes  []*core.Node
}

type imFormState struct {
	original       string
	platform       imPlatformSpec
	returnPanel    bool
	returnPlatform string
	// recipelessPlatform is the saved platform of an adapter that has no form
	// recipe and is therefore edited with the custom layout. The platform is
	// kept on save: the factory only starts canonical registry IDs, so
	// rewriting it to "custom" would leave an adapter that never starts.
	recipelessPlatform string
	dlg                *widgets.Dialog
	name               *widgets.Input
	workspace          *widgets.Input
	fields             []imFormField
	enabled            bool
	toggleBtn          *widgets.Button
	errText            *widgets.Text
	originalExtra      map[string]string
	originalEnv        map[string]string
	extraFields        []imKVField
	envFields          []imKVField
	envRemoved         []string
	newKeyInput        *widgets.Input
	newValueInput      *widgets.Input
	addKeyNodes        []*core.Node
	// daemon is the Signal form's signal-cli daemon block (nil for every
	// other platform, S4#10).
	daemon *imSignalDaemonState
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
	recipeless := ""
	if original != "" && spec.ID == "custom" && cfg.Platform != "" && cfg.Platform != "custom" {
		recipeless = cfg.Platform
	}
	st := &imFormState{
		original: original, platform: spec, returnPanel: returnPanel, returnPlatform: returnPlatform,
		enabled: cfg.Enabled, originalExtra: cfg.Extra, originalEnv: cfg.Env,
		recipelessPlatform: recipeless,
	}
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
	// The Signal form carries the legacy daemon check right under the intro
	// (the legacy panel showed it above its create section, S4#10).
	if spec.ID == "signal" {
		s.addIMSignalDaemonBlock(st, dlg)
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

	// S4#21: every extra key the platform spec does not cover stays editable,
	// and the env block is edited as "env.NAME" rows (secret-looking values are
	// never echoed: blank keeps the current one), like the legacy
	// internal/tui/im_edit.go. Rows can be added ("env." prefix routes a new key
	// to the env block) and env rows can be deleted.
	specKeys := map[string]bool{"workspace": true}
	for _, field := range spec.Fields {
		specKeys[field.Key] = true
	}
	isSecretKey := func(key string) bool {
		return secretfield.LooksLikeSecretField(strings.TrimPrefix(key, "env."))
	}
	// kvRow appends a row and returns it; the caller records it in the state.
	// preexisting marks a row loaded from the saved adapter: its secret value
	// is never echoed (blank keeps the current one). A row the user just added
	// carries the value they typed - wiping it silently re-saved the old value
	// or rejected the save (S4#21 review).
	kvRow := func(id, key, value string, deletable, preexisting bool) imKVField {
		secret := isSecretKey(key)
		placeholder := "value"
		if secret && preexisting && value != "" {
			// Never echo an existing secret; leave blank to keep it.
			placeholder = "•••• (leave blank to keep current)"
			value = ""
		} else if secret && !preexisting && strings.HasPrefix(key, "env.") && st.originalEnv[strings.TrimPrefix(key, "env.")] != "" {
			// A saved secret env key deleted and added back in this form session
			// (S4#21 review): a blank value still keeps the saved one on save,
			// so the row says so instead of showing the plain "value" hint. A
			// typed value is kept as typed.
			placeholder = "•••• (leave blank to keep current)"
		}
		l := widgets.NewText(id+".label", widgets.TextOptions{Text: key, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
		in := input(id, value, placeholder, secret)
		row := imKVField{key: key, input: in, nodes: []*core.Node{l.Node, in.Node}}
		if deletable {
			del := widgets.NewButton(id+".delete", widgets.ButtonOptions{
				Label: "Delete", Style: core.Style{Fg: th.Danger}, Padding: core.Symmetric(0, 1),
				OnClick: func() { s.deleteIMKVRow(st, row) },
			})
			del.Node.Style.FlexShrink = 0
			dlg.Body.AddChild(del.Node)
			row.delBtn = del
			row.nodes = append(row.nodes, del.Node)
		}
		return row
	}
	var extraKeys []string
	for k := range cfg.Extra {
		if !specKeys[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	if len(extraKeys) > 0 {
		label("im.form.extra.label", "Extra options")
		for _, key := range extraKeys {
			st.extraFields = append(st.extraFields, kvRow("im.form.extra."+key, key, cfg.Extra[key], false, true))
		}
	}
	envKeys := make([]string, 0, len(cfg.Env))
	for k := range cfg.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	if len(envKeys) > 0 {
		label("im.form.env.label", "Environment variables")
		for _, key := range envKeys {
			st.envFields = append(st.envFields, kvRow("im.form.env."+key, "env."+key, cfg.Env[key], true, true))
		}
	}
	// The "new key" controls stay last: rows added later are inserted before
	// them by moving these nodes back to the end of the body.
	var newKeyLabel *core.Node
	labelNode := func(id, text string) *core.Node {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
		return l.Node
	}
	newKeyLabel = labelNode("im.form.newkey.label", "New key (env.NAME adds an environment variable)")
	st.newKeyInput = input("im.form.newkey", "", "name or env.NAME", false)
	st.newValueInput = input("im.form.newvalue", "", "value", false)
	st.newKeyInput.OnChange = func(v string) {
		st.newValueInput.Mask = 0
		if isSecretKey(strings.TrimSpace(v)) {
			st.newValueInput.Mask = '•'
		}
	}
	addKey := widgets.NewButton("im.form.addkey", widgets.ButtonOptions{
		Label: "Add key", Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() { s.addIMKVRow(st, kvRow) },
	})
	addKey.Node.Style.FlexShrink = 0
	dlg.Body.AddChild(addKey.Node)
	st.addKeyNodes = []*core.Node{newKeyLabel, st.newKeyInput.Node, st.newValueInput.Node, addKey.Node}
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
	// The extra/env rows (S4#21) can push the body past the card: let the
	// keyboard scroll it (End/PgDn) like the other ScrollBody dialogs.
	bindDialogScrollKeys(dlg)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.saveIMForm(st)
			return true
		}
		if s.imSignalDaemonKey(st, ev) {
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

// savedPlatform is the platform the form writes: the picked one, except that
// the custom fallback editing a recipe-less platform keeps that platform.
func (st *imFormState) savedPlatform() string {
	if st.recipelessPlatform != "" && st.platform.ID == "custom" {
		return st.recipelessPlatform
	}
	return st.platform.ID
}

func (s *Shell) saveIMForm(st *imFormState) {
	if st == nil {
		return
	}
	st.errText.SetText("")
	in := IMAdapterConfigInfo{
		Name: strings.TrimSpace(st.name.Value()), Platform: st.savedPlatform(),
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
	// adapter options added by the runtime); the free-form rows below override
	// them, and the env block travels with the save (S4#21).
	for k, v := range st.originalExtra {
		in.Extra[k] = v
	}
	in.Env = make(map[string]string, len(st.originalEnv))
	for k, v := range st.originalEnv {
		in.Env[k] = v
	}
	in.EnvRemoved = append([]string(nil), st.envRemoved...)
	for _, key := range in.EnvRemoved {
		delete(in.Env, key)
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
	// Unknown extra keys: a blank secret-looking value keeps the current one
	// (in.Extra is pre-seeded from the saved adapter above and such a row is
	// left alone), any other value is written as typed.
	for _, row := range st.extraFields {
		value := strings.TrimSpace(row.input.Value())
		if value != "" || !secretfield.LooksLikeSecretField(row.key) {
			in.Extra[row.key] = value
		}
	}
	// Env rows: a blank secret-looking value keeps the current one; a blank
	// non-secret value is rejected (delete the row to remove the key).
	for _, row := range st.envFields {
		key := strings.TrimPrefix(row.key, "env.")
		value := strings.TrimSpace(row.input.Value())
		if value == "" && secretfield.LooksLikeSecretField(key) {
			value = st.originalEnv[key]
		}
		if value == "" {
			st.errText.SetText(row.key + " needs a value (delete the row to remove it).")
			s.app.Focus(row.input.Node)
			return
		}
		in.Env[key] = value
	}
	result, err := s.opts.OnIMSave(st.original, in)
	if err != nil {
		// A Nostr key may be on disk although the adapter did not start: the
		// one-time nsec is shown before the form reports the error (S4#9).
		s.showIMSaveResult(in.Platform, result)
		st.errText.SetText(compactOneLine(err.Error(), 120))
		return
	}
	st.dlg.Close()
	if in.Platform == "whatsapp" && in.Enabled {
		// Legacy whatsapp panel (S4#14): a name-only create whose login QR comes
		// from the running adapter, so the QR opens right away for pairing; a
		// disabled adapter is not started and has nothing to show.
		if st.original == "" {
			s.toast(fmt.Sprintf(s.trUI("Adapter %q created — scan QR code to pair"), in.Name), s.theme.Success)
			s.SetStatus(s.trUI("IM adapter created"))
		} else {
			s.toast(fmt.Sprintf(s.trUI("Updated IM adapter %s"), in.Name), s.theme.Success)
			s.SetStatus(s.trUI("IM adapter updated"))
		}
		s.showIMQRWhenReady(in.Name)
		return
	}
	if result.QR != nil {
		// A save that produced a QR (the Nostr keygen's npub, with the one-time
		// nsec as its notice) shows it in the QR dialog instead of a plain toast
		// (S4#9).
		s.showIMSaveResult(in.Platform, result)
		if st.original == "" {
			s.SetStatus(s.trUI("IM adapter created"))
		} else {
			s.SetStatus(s.trUI("IM adapter updated"))
		}
		return
	}
	if st.original == "" {
		s.toast(fmt.Sprintf(s.trUI("Created IM adapter %s"), in.Name), s.theme.Success)
		s.SetStatus(s.trUI("IM adapter created"))
	} else {
		s.toast(fmt.Sprintf(s.trUI("Updated IM adapter %s"), in.Name), s.theme.Success)
		s.SetStatus(s.trUI("IM adapter updated"))
	}
}

// deleteIMKVRow removes a free-form row from the open IM form (S4#21). Only
// env rows carry a Delete button; a key that is already saved is remembered in
// envRemoved so the save drops it through the config API.
func (s *Shell) deleteIMKVRow(st *imFormState, row imKVField) {
	if st == nil || st.dlg == nil {
		return
	}
	for _, n := range row.nodes {
		st.dlg.Body.RemoveChild(n)
	}
	st.envFields = removeIMKVField(st.envFields, row.key)
	st.extraFields = removeIMKVField(st.extraFields, row.key)
	if strings.HasPrefix(row.key, "env.") {
		name := strings.TrimPrefix(row.key, "env.")
		if _, saved := st.originalEnv[name]; saved {
			st.envRemoved = append(st.envRemoved, name)
		}
	}
	st.errText.SetText("")
}

func removeIMKVField(rows []imKVField, key string) []imKVField {
	out := rows[:0]
	for _, r := range rows {
		if r.key != key {
			out = append(out, r)
		}
	}
	return out
}

// removeIMRemovedEnv drops name from the envRemoved list: an env key deleted in
// this form session and added back keeps its place in the env block.
func removeIMRemovedEnv(list []string, name string) []string {
	out := list[:0]
	for _, k := range list {
		if k != name {
			out = append(out, k)
		}
	}
	return out
}

// addIMKVRow appends the "New key" row (S4#21): "env.NAME" becomes an env row
// (deletable, like the legacy editor's env.* fields), anything else an extra
// key row. The new-key controls move back to the end of the body.
func (s *Shell) addIMKVRow(st *imFormState, kvRow func(id, key, value string, deletable, preexisting bool) imKVField) {
	if st == nil || st.dlg == nil || st.newKeyInput == nil || st.newValueInput == nil {
		return
	}
	st.errText.SetText("")
	key := strings.TrimSpace(st.newKeyInput.Value())
	if key == "" {
		st.errText.SetText("Key is required (name, or env.NAME for an environment variable).")
		s.app.Focus(st.newKeyInput.Node)
		return
	}
	name := strings.TrimPrefix(key, "env.")
	if name == "" || name != strings.TrimSpace(name) || strings.ContainsAny(name, " \t") {
		st.errText.SetText("Invalid key " + key + ".")
		s.app.Focus(st.newKeyInput.Node)
		return
	}
	value := st.newValueInput.Value()
	if strings.HasPrefix(key, "env.") {
		for _, r := range st.envFields {
			if r.key == key {
				st.errText.SetText(key + " already has a row.")
				s.app.Focus(st.newKeyInput.Node)
				return
			}
		}
		row := kvRow("im.form.env."+name, key, value, true, false)
		st.envFields = append(st.envFields, row)
		// A key deleted earlier in this form session and added back is no longer
		// being removed: the typed value replaces the saved one.
		st.envRemoved = removeIMRemovedEnv(st.envRemoved, name)
	} else {
		taken := key == "workspace"
		for _, field := range st.platform.Fields {
			if field.Key == key {
				taken = true
			}
		}
		for _, r := range st.extraFields {
			if r.key == key {
				taken = true
			}
		}
		if taken {
			st.errText.SetText(key + " already has a field.")
			s.app.Focus(st.newKeyInput.Node)
			return
		}
		st.extraFields = append(st.extraFields, kvRow("im.form.extra."+key, key, value, false, false))
	}
	st.newKeyInput.SetValue("")
	st.newValueInput.SetValue("")
	st.newValueInput.Mask = 0
	for _, n := range st.addKeyNodes {
		st.dlg.Body.RemoveChild(n)
		st.dlg.Body.AddChild(n)
	}
	s.app.Focus(st.newKeyInput.Node)
}
