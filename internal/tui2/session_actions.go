package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenRenameSession opens a small input dialog for the active session title.
func (s *Shell) OpenRenameSession() {
	sess := s.activeSession()
	if sess.ID == "" {
		if s.running {
			s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
			return
		}
		s.toast("No active session to rename", s.theme.Warning)
		return
	}
	s.openRenameSessionFor(sess.ID, sess.Title)
}

func (s *Shell) openRenameSessionFor(id, title string) {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.renameOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.renameOpen = true
	th := s.theme
	cleanup := func() {
		s.renameOpen = false
		s.renameDLG = nil
		s.renameIn = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "rename",
		Title:       s.trUI("Rename session"),
		Width:       62,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Gap = 1
	label := widgets.NewText("rename.label", widgets.TextOptions{
		Text:  "Session title",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	dlg.Body.AddChild(label.Node)
	input := widgets.NewInput("rename.input", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: "Enter a short title\u2026",
		OnSubmit:    func(v string) { s.applySessionRename(id, v) },
		OnCancel:    func() { dlg.Close() },
	})
	input.SetValue(title)
	dlg.Body.AddChild(input.Node)
	hint := widgets.NewText("rename.hint", widgets.TextOptions{
		Text:  "enter save \u00b7 esc cancel",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.renameDLG = dlg
	s.renameIn = input
	r := route.Route{Kind: route.Dialog, ID: "session.rename"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: input.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) applySessionRename(id, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		s.toast("Title cannot be empty", s.theme.Warning)
		return
	}
	if r := []rune(title); len(r) > 120 {
		title = string(r[:117]) + "\u2026"
	}
	if cb := s.opts.OnSessionRename; cb != nil {
		if err := cb(id, title); err != nil {
			s.toast("Rename failed: "+err.Error(), s.theme.Danger)
			return
		}
	}
	for i := range s.sessions {
		if s.sessions[i].ID == id {
			s.sessions[i].Title = title
		}
	}
	if s.activeSess == id {
		s.opts.SessionName = title
	}
	s.rebuildSidebar()
	s.updateHeader()
	if s.renameDLG != nil {
		s.renameDLG.Close()
	}
	s.SetStatus("Renamed session to " + title)
	s.toast("Session renamed", s.theme.Success)
}

// SetSessionPinned pins or unpins the active session and persists through
// OnSessionPin when available.
func (s *Shell) SetSessionPinned(pinned bool) bool {
	sess := s.activeSession()
	if sess.ID == "" {
		if s.running {
			s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
			return false
		}
		s.toast("No active session", s.theme.Warning)
		return false
	}
	return s.SetSessionPinnedByID(sess.ID, pinned)
}

// SetSessionPinnedByID pins or unpins any session in the sidebar.
func (s *Shell) SetSessionPinnedByID(id string, pinned bool) bool {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return false
	}
	var title string
	found := false
	for i := range s.sessions {
		if s.sessions[i].ID == id {
			title = s.sessions[i].Title
			found = true
			break
		}
	}
	if !found {
		s.toast("Session not found", s.theme.Warning)
		return false
	}
	if cb := s.opts.OnSessionPin; cb != nil {
		if err := cb(id, pinned); err != nil {
			s.toast("Pin failed: "+err.Error(), s.theme.Danger)
			return false
		}
	}
	for i := range s.sessions {
		if s.sessions[i].ID == id {
			s.sessions[i].Pinned = pinned
		}
	}
	s.rebuildSidebar()
	if pinned {
		s.SetStatus("Pinned " + title)
		s.toast("Session pinned", s.theme.Success)
	} else {
		s.SetStatus("Unpinned " + title)
		s.toast("Session unpinned", s.theme.Muted)
	}
	return true
}

// ToggleSessionPin toggles the active session's pinned state.
func (s *Shell) ToggleSessionPin() {
	pinned := !s.activeSession().Pinned
	s.SetSessionPinned(pinned)
}

type deleteSessionState struct {
	id       string
	title    string
	dialog   *widgets.Dialog
	resolved bool
}

// OpenDeleteSession asks for confirmation before deleting the active session.
func (s *Shell) OpenDeleteSession() {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.deleteSess != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	sess := s.activeSession()
	if sess.ID == "" {
		s.toast("No active session to delete", s.theme.Warning)
		return
	}
	th := s.theme
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		title = sess.ID
	}
	var st *deleteSessionState
	cleanup := func() {
		if s.deleteSess == st {
			s.deleteSess = nil
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "delete-session",
		Title:       s.trUI("Delete session"),
		Width:       60,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Danger},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Gap = 1
	msg := widgets.NewText("delete.msg", widgets.TextOptions{
		Text:  fmt.Sprintf(s.trUI("Delete \u201c%s\u201d?"), title),
		Style: core.Style{Fg: th.Text, Bold: true},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(msg.Node)
	detail := widgets.NewText("delete.detail", widgets.TextOptions{
		Text:  s.trUI("This permanently removes the session transcript and cannot be undone."),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(detail.Node)
	hint := widgets.NewText("delete.hint", widgets.TextOptions{
		Text:  s.trUI("y confirm \u00b7 n / esc cancel \u00b7 tab switches buttons"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	dlg.Body.AddChild(hint.Node)

	cancelBtn := widgets.NewButton("delete.cancel", widgets.ButtonOptions{
		Label:   s.trUI("Cancel"),
		Style:   core.Style{Fg: th.Text, Bg: th.Panel},
		Hover:   core.Style{Fg: th.Text, Bg: th.Hover},
		Padding: core.Symmetric(0, 1),
		OnClick: func() { dlg.Close() },
	})
	deleteBtn := widgets.NewButton("delete.confirm", widgets.ButtonOptions{
		Label:   s.trUI("Delete"),
		Style:   core.Style{Fg: th.Bg, Bg: th.Danger, Bold: true},
		Hover:   core.Style{Fg: th.Bg, Bg: th.Danger, Bold: true, Reverse: true},
		Padding: core.Symmetric(0, 1),
		OnClick: func() { s.confirmDeleteSession(st) },
	})
	dlg.Footer.AddChild(cancelBtn.Node)
	dlg.Footer.AddChild(deleteBtn.Node)

	st = &deleteSessionState{id: sess.ID, title: title, dialog: dlg}
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		switch ev.Key {
		case core.KeyEsc:
			dlg.Close()
			return true
		case core.KeyRune:
			switch ev.Rune {
			case 'y', 'Y':
				s.confirmDeleteSession(st)
				return true
			case 'n', 'N':
				dlg.Close()
				return true
			}
		}
		return false
	}
	s.deleteSess = st
	s.SetStatus("Confirm session deletion")
	r := route.Route{Kind: route.Dialog, ID: "session.delete." + sess.ID}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: cancelBtn.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) confirmDeleteSession(st *deleteSessionState) {
	if st == nil || st.resolved {
		return
	}
	if cb := s.opts.OnSessionDelete; cb != nil {
		if err := cb(st.id); err != nil {
			s.toast("Delete failed: "+err.Error(), s.theme.Danger)
			return
		}
		st.resolved = true
		if st.dialog != nil {
			st.dialog.Close()
		}
		s.toast("Session deleted", s.theme.Success)
		return
	}
	// Local fallback for standalone shells without persistence callbacks.
	st.resolved = true
	removeIdx := -1
	for i, sess := range s.sessions {
		if sess.ID == st.id {
			removeIdx = i
			break
		}
	}
	if removeIdx >= 0 {
		s.sessions = append(s.sessions[:removeIdx], s.sessions[removeIdx+1:]...)
	}
	wasActive := s.activeSess == st.id
	if len(s.sessions) == 0 {
		id := fmt.Sprintf("local-%d", s.newSessSeq+1)
		s.newSessSeq++
		s.sessions = []SessionSummary{{ID: id, Title: "New session", Detail: s.sessionDetail(), UpdatedAt: time.Now()}}
	}
	if wasActive {
		s.activeSess = s.sessions[0].ID
		s.opts.SessionName = s.sessions[0].Title
		s.entries = nil
		s.currentAssistant = nil
		s.endReasoning(time.Now())
		s.seenImages = nil
		s.list.Reload(0)
		s.updateTranscriptVisibility()
		s.clearTodos()
		s.history = nil
	}
	if st.dialog != nil {
		st.dialog.Close()
	}
	s.rebuildSidebar()
	s.updateHeader()
	s.SetStatus("Deleted session " + st.title)
	s.toast("Session deleted", s.theme.Success)
}
