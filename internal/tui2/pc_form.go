package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// pcFormState is the open new-session dialog of the /pc page. Nothing typed
// here is a secret (a label and a group toggle); the credential the flow
// produces - the invite URI - never passes through the form.
type pcFormState struct {
	dlg     *widgets.Dialog
	label   *widgets.Input
	group   *widgets.Button
	errText *widgets.Text
	// groupOn is the "Group session" toggle (off = a 1:1 session).
	groupOn bool
	reopen  func(string)
}

// openPCForm opens the new-session dialog: a label and the group toggle. The
// list is closed first and reopened after the save (the created session's
// invite then shows in the QR dialog, see pcDone).
func (s *Shell) openPCForm(reopen func(string)) {
	if s.pcForm != nil || s.approval != nil {
		return
	}
	if s.opts.OnPCAction == nil {
		s.toast(s.trUI("PrivateClaw is unavailable in this session"), s.theme.Warning)
		return
	}
	if s.pcPanel != nil {
		s.pcPanel.close()
	}
	if reopen == nil {
		reopen = func(string) { s.ui(s.OpenPC) }
	}
	th := s.theme
	st := &pcFormState{reopen: reopen}
	cleanup := func() {
		// Wipe the input: nothing typed should outlive the dialog in a
		// detached widget.
		if st.label != nil {
			st.label.SetValue("")
		}
		s.pcForm = nil
		st.dlg = nil
		reopen("")
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "pc.form",
		Title:       s.trUI("New session"),
		Width:       76,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Card.Style.Height = core.Percent(56)
	dlg.Body.Style.Gap = 1
	errText := widgets.NewText("pc.form.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	addLabel := func(id, text string) {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
	}
	addHint := func(id, text string) {
		h := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord})
		h.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(h.Node)
	}
	addLabel("pc.form.label.label", s.trUI("Label"))
	st.label = widgets.NewInput("pc.form.label", widgets.InputOptions{
		Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: s.trUI("e.g. phone"),
		OnSubmit: func(string) { s.savePCForm(st) }, OnCancel: dlg.Close,
	})
	st.label.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(st.label.Node)
	st.group = widgets.NewButton("pc.form.group", widgets.ButtonOptions{
		Label: s.trUI("Group session: off"), Style: core.Style{Fg: th.Accent, Bold: true}, Padding: core.Symmetric(0, 1),
		OnClick: func() {
			st.groupOn = !st.groupOn
			s.syncPCGroupToggle(st)
		},
	})
	dlg.Body.AddChild(st.group.Node)
	addHint("pc.form.group.hint", s.trUI("A 1:1 session pairs one phone; a group session lets several participants join."))
	addHint("pc.form.invite.hint", s.trUI("The invite link is generated after the relay confirms; scan it on the phone."))

	hint := widgets.NewText("pc.form.hint", widgets.TextOptions{Text: s.trUI("ctrl+s save \u00b7 esc cancel"), Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	saveBtn := widgets.NewButton("pc.form.save", widgets.ButtonOptions{Label: s.trUI("Save"), Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1), OnClick: func() { s.savePCForm(st) }})
	cancelBtn := widgets.NewButton("pc.form.cancel", widgets.ButtonOptions{Label: s.trUI("Cancel"), Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	saveBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	bindDialogScrollKeys(dlg)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.savePCForm(st)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	st.dlg = dlg
	s.pcForm = st
	r := route.Route{Kind: route.Dialog, ID: "pc.form"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: st.label.Node, Modal: true, Close: dlg.Close, OnClose: cleanup})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) syncPCGroupToggle(st *pcFormState) {
	if st == nil || st.group == nil {
		return
	}
	label := s.trUI("Group session: off")
	if st.groupOn {
		label = s.trUI("Group session: on")
	}
	st.group.SetLabel(label)
}

// savePCForm hands the create to the host: the prepare half (UI goroutine)
// may refuse - the reason lands in the error line and the form stays open -
// and the relay round trip runs off the UI thread after the dialog closed.
func (s *Shell) savePCForm(st *pcFormState) {
	if st == nil {
		return
	}
	st.errText.SetText("")
	row := PCSessionRow{Label: strings.TrimSpace(st.label.Value()), GroupMode: st.groupOn}
	run, err := s.pcPrepare(pcOpCreate, row)
	if err != nil {
		st.errText.SetText(compactOneLine(s.pcSafeError(pcOpCreate, err), 120))
		return
	}
	reopen := st.reopen
	st.dlg.Close() // cleanup wipes the input and reopens the list
	s.pcDispatch(pcOpCreate, pcRequest(pcOpCreate, row), run, reopen)
}
