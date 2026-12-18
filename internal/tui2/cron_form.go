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

type cronFormState struct {
	editID      string
	dlg         *widgets.Dialog
	schedule    *widgets.Input
	prompt      *widgets.Textarea
	preview     *widgets.Text
	errText     *widgets.Text
	recurring   bool
	queueIfBusy bool
	recurBtn    *widgets.Button
	queueBtn    *widgets.Button
}

// OpenCronForm opens a create/edit form for a cron job. editID empty creates.
func (s *Shell) OpenCronForm(editID string) {
	if s.cronForm != nil || s.approval != nil {
		return
	}
	if s.opts.OnCronCreate == nil || s.opts.OnCronUpdate == nil || s.opts.OnCronValidate == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Cron editing is unavailable in this session."}, true)
		s.SetStatus("Cron editing unavailable")
		return
	}
	reopenPanel := s.cronPanel != nil
	if reopenPanel {
		// Nested modal cards can clip each other's bodies in the current
		// navigator; close the list first and restore it after the form.
		s.cronPanel.close()
	}
	scheduleText, promptText := "", ""
	recurring, queueIfBusy := true, true
	if editID != "" && s.opts.CronProvider != nil {
		found := false
		for _, j := range s.opts.CronProvider() {
			if j.ID == editID {
				scheduleText, promptText = j.CronExpr, j.Prompt
				recurring, queueIfBusy = j.Recurring, j.QueueIfBusy
				found = true
				break
			}
		}
		if !found {
			s.toast("Cron job not found", s.theme.Warning)
			return
		}
	}
	title := "New cron job"
	if editID != "" {
		title = "Edit cron job"
	}
	th := s.theme
	st := &cronFormState{editID: editID, recurring: recurring, queueIfBusy: queueIfBusy}
	cleanup := func() {
		s.cronForm = nil
		st.dlg = nil
		if reopenPanel {
			s.ui(func() { s.OpenCron() })
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "cron.form",
		Title:       title,
		Width:       88,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Gap = 1

	label := func(id, text string, style core.Style) *widgets.Text {
		t := widgets.NewText(id, widgets.TextOptions{Text: text, Style: style, Wrap: textutil.NoWrap})
		t.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(t.Node)
		return t
	}
	label("cron.form.schedule.label", "Schedule (cron expression)", core.Style{Fg: th.Muted})
	schedule := widgets.NewInput("cron.form.schedule", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: "*/5 * * * *  (minute hour day month weekday)",
		Value:       scheduleText,
		OnChange:    func(string) { s.updateCronFormPreview(st) },
		OnSubmit:    func(string) { s.app.Focus(st.prompt.Node) },
		OnCancel:    func() { dlg.Close() },
	})
	dlg.Body.AddChild(schedule.Node)
	st.schedule = schedule

	label("cron.form.preview", "", core.Style{Fg: th.Muted})
	preview := widgets.NewText("cron.form.preview.text", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord,
	})
	preview.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(preview.Node)
	st.preview = preview

	label("cron.form.prompt.label", "Prompt", core.Style{Fg: th.Muted})
	prompt := widgets.NewTextarea("cron.form.prompt", widgets.TextareaOptions{
		Style:        core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:   core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle:  core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder:  "What should the scheduled run do?",
		Value:        promptText,
		MinLines:     3,
		MaxLines:     8,
		EnterSubmits: true,
		OnSubmit:     func(string) { s.saveCronForm(st) },
		OnCancel:     func() { dlg.Close() },
	})
	dlg.Body.AddChild(prompt.Node)
	st.prompt = prompt

	toggles := core.NewNode("cron.form.toggles")
	toggles.Style.Direction = core.Row
	toggles.Style.Gap = 2
	toggles.Style.Height = core.Px(1)
	recurBtn := widgets.NewButton("cron.form.recurring", widgets.ButtonOptions{
		Label: "Recurring: yes", Style: core.Style{Fg: th.Accent, Bold: true},
		Padding: core.Symmetric(0, 1),
		OnClick: func() {
			st.recurring = !st.recurring
			st.recurBtn.SetLabel(fmt.Sprintf("Recurring: %v", st.recurring))
		},
	})
	queueBtn := widgets.NewButton("cron.form.queue", widgets.ButtonOptions{
		Label: "Queue if busy: yes", Style: core.Style{Fg: th.Accent, Bold: true},
		Padding: core.Symmetric(0, 1),
		OnClick: func() {
			st.queueIfBusy = !st.queueIfBusy
			st.queueBtn.SetLabel(fmt.Sprintf("Queue if busy: %v", st.queueIfBusy))
		},
	})
	st.recurBtn, st.queueBtn = recurBtn, queueBtn
	recurBtn.SetLabel(fmt.Sprintf("Recurring: %v", st.recurring))
	queueBtn.SetLabel(fmt.Sprintf("Queue if busy: %v", st.queueIfBusy))
	toggles.AddChild(recurBtn.Node)
	toggles.AddChild(queueBtn.Node)
	dlg.Body.AddChild(toggles)

	errText := widgets.NewText("cron.form.error", widgets.TextOptions{
		Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord,
	})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText

	hint := widgets.NewText("cron.form.hint", widgets.TextOptions{
		Text: "ctrl+s save · esc cancel", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
	})
	hint.Node.Style.FlexGrow = 1
	hint.Node.Style.MinWidth = core.Px(4)
	dlg.Footer.AddChild(hint.Node)
	saveBtn := widgets.NewButton("cron.form.save", widgets.ButtonOptions{
		Label: "Save", Style: core.Style{Fg: th.Success, Bold: true},
		Padding: core.Symmetric(0, 1), OnClick: func() { s.saveCronForm(st) },
	})
	cancelBtn := widgets.NewButton("cron.form.cancel", widgets.ButtonOptions{
		Label: "Cancel", Style: core.Style{Fg: th.Muted},
		Padding: core.Symmetric(0, 1), OnClick: dlg.Close,
	})
	saveBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)

	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.saveCronForm(st)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	st.dlg = dlg
	s.cronForm = st
	s.updateCronFormPreview(st)
	r := route.Route{Kind: route.Dialog, ID: "cron.form"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: schedule.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) updateCronFormPreview(st *cronFormState) {
	if st == nil || st.schedule == nil || st.preview == nil {
		return
	}
	expr := strings.TrimSpace(st.schedule.Value())
	if expr == "" {
		st.preview.SetText("next fire: —")
		return
	}
	next, err := s.opts.OnCronValidate(expr)
	if err != nil {
		st.preview.SetText("invalid schedule: " + compactOneLine(err.Error(), 80))
		return
	}
	st.preview.SetText("next fire: " + next)
}

func (s *Shell) saveCronForm(st *cronFormState) {
	if st == nil {
		return
	}
	if st.errText != nil {
		st.errText.SetText("")
	}
	expr := strings.TrimSpace(st.schedule.Value())
	prompt := strings.TrimSpace(st.prompt.Value())
	if expr == "" {
		st.errText.SetText("Schedule is required.")
		s.app.Focus(st.schedule.Node)
		return
	}
	if prompt == "" {
		st.errText.SetText("Prompt is required.")
		s.app.Focus(st.prompt.Node)
		return
	}
	if _, err := s.opts.OnCronValidate(expr); err != nil {
		st.errText.SetText("Invalid schedule: " + compactOneLine(err.Error(), 100))
		s.app.Focus(st.schedule.Node)
		return
	}
	var err error
	if st.editID == "" {
		err = s.opts.OnCronCreate(expr, prompt, st.recurring, st.queueIfBusy)
	} else {
		err = s.opts.OnCronUpdate(st.editID, expr, prompt, st.queueIfBusy)
	}
	if err != nil {
		st.errText.SetText(compactOneLine(err.Error(), 120))
		return
	}
	st.dlg.Close()
	if s.cronPanel != nil {
		s.cronPanel.refresh(true)
	}
	if st.editID == "" {
		s.toast("Created cron job", s.theme.Success)
		s.SetStatus("Cron job created")
	} else {
		s.toast("Updated cron job", s.theme.Success)
		s.SetStatus("Cron job updated")
	}
}
