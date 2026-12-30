package tui2

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// AddAgentsPick is one session chosen for the Room: the workspace it belongs
// to (the agent runs there) and the session it loads.
type AddAgentsPick struct {
	Workspace string
	SessionID string
	Title     string
}

// AddAgentsSession is one session of a workspace as the picker lists it.
type AddAgentsSession struct {
	ID        string
	Title     string
	Detail    string // the model and the age, as the sidebar shows them
	UpdatedAt time.Time
	Pinned    bool
	// HeldBy names who holds the session (the home panel, a live agent,
	// another instance); "" = loadable. A held session is dimmed and cannot
	// be picked - the lock discipline: never two writers on one transcript.
	HeldBy string
}

// AddAgentsWorkspace is one directory the left pane lists.
type AddAgentsWorkspace struct {
	Path     string
	Name     string
	Here     bool // the home workspace
	Sessions int  // -1 = not counted
	LastUsed time.Time
}

// AddAgentsOptions configures OpenAddAgentsPicker.
type AddAgentsOptions struct {
	// Current is the home workspace (marked as the current directory).
	Current    string
	Workspaces func() []AddAgentsWorkspace
	// Sessions lists a directory's sessions (pinned first, newest first).
	Sessions func(ws string) ([]AddAgentsSession, error)
	// Browse lists the subdirectories of dir for the directory tree (the
	// recent list's last row); nil hides the row. The host lists
	// ".ggcode/worktrees" when it exists, so worktrees are reachable.
	Browse func(dir string) ([]string, error)
	OnAdd  func(picks []AddAgentsPick)
}

// The picker's focus stops, in Tab order.
const (
	addAgentsFocusWorkspaces = iota
	addAgentsFocusSessions
	addAgentsFocusButton
	addAgentsFocusCount

	addAgentsBrowseID  = "__browse__"
	addAgentsRecentID  = "__recent__"
	addAgentsUpID      = "__up__"
	addAgentsEmptyID   = "__empty__"
	addAgentsNewID     = "__new__"
	addAgentsFailedID  = "__failed__"
	addAgentsDialogID  = "sessions.add-agents"
	addAgentsPanelPath = "sessions.add-agents"
)

// addAgentsPicker is the "Add agents · pick sessions" dialog: the left pane
// lists directories (the recent workspaces, then a directory tree), the right
// pane the highlighted directory's sessions with a checkbox per row. Clicking
// a row toggles it; Add joins every checked session at once. Listing another
// directory is a read - the TUI is not restarted the way /workspaces does
// (owner, 2026-12-29: "pick old sessions from another directory inside the
// add-agent dialog and bring them into the Room").
type addAgentsPicker struct {
	sh     *Shell
	opts   AddAgentsOptions
	dlg    *widgets.Dialog
	ws     *widgets.Select
	sess   *widgets.Select
	filter *widgets.Input
	hint   *widgets.Text
	right  *widgets.Text
	addBtn *widgets.Button
	focus  int

	wsPath    string
	sessions  []AddAgentsSession
	loaded    error
	browsing  bool
	browseDir string
	checked   map[string]bool
	// newChecked marks the directories whose pinned "New session" row is
	// checked: an agent there starts a fresh session (owner question
	// 2026-12-29: every directory still offers a new session, right?).
	newChecked map[string]bool
	picks      []AddAgentsPick
	closed     bool
}

// OpenAddAgentsPicker opens the add-agents dialog (an overlay, works from
// any screen). Nothing happens when an overlay is already up or OnAdd is
// nil.
func (s *Shell) OpenAddAgentsPicker(opts AddAgentsOptions) {
	if s.addAgentsPanel != nil || s.sessionsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if opts.OnAdd == nil || opts.Sessions == nil {
		return
	}
	if opts.Current == "" {
		opts.Current = s.opts.ActiveWorkspace
	}
	p := &addAgentsPicker{sh: s, opts: opts, checked: map[string]bool{}, newChecked: map[string]bool{}, focus: addAgentsFocusSessions, wsPath: opts.Current}
	s.buildAddAgents(p)
}

// buildAddAgents lays the dialog out and pushes it as the modal layer.
func (s *Shell) buildAddAgents(p *addAgentsPicker) {
	th := s.theme
	cleanup := func() {
		p.closed = true
		s.addAgentsPanel = nil
		p.dlg, p.ws, p.sess, p.filter, p.hint, p.right, p.addBtn = nil, nil, nil, nil, nil, nil, nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          addAgentsDialogID,
		Title:       s.trUI("Add agents · pick sessions"),
		Width:       p.dialogWidth(),
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Card.Style.Height = core.Percent(88)
	dlg.Body.Style.Direction = core.Row
	dlg.Body.Style.Gap = 1
	dlg.Body.Style.FlexGrow = 1
	dlg.Body.Style.FlexShrink = 1
	dlg.Body.Style.MinHeight = core.Px(8)

	// Left: the directories.
	left := core.NewNode(addAgentsPanelPath + ".ws")
	left.Style.Direction = core.Column
	left.Style.Width = core.Percent(38)
	left.Style.MinWidth = core.Px(24)
	left.Style.FlexShrink = 0
	left.Style.Height = core.Percent(100)
	leftTitle := widgets.NewText(addAgentsPanelPath+".ws.title", widgets.TextOptions{
		Text:  s.trUI("WORKSPACES"),
		Style: core.Style{Fg: th.Accent, Bold: true},
		Wrap:  textutil.NoWrap, Truncate: true,
	})
	leftTitle.Node.Style.Height = core.Px(1)
	leftTitle.Node.Style.Padding = core.Symmetric(0, 1)
	left.AddChild(leftTitle.Node)
	p.ws = widgets.NewSelect(addAgentsPanelPath+".ws.list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    18,
		OnSelect:      func(item widgets.SelectItem, _ int) { p.chooseWorkspace(item.ID) },
	})
	p.ws.Node.Focusable = true
	p.ws.Node.Style.FlexGrow = 1
	p.ws.Node.Style.FlexShrink = 1
	p.ws.Node.Style.MinHeight = core.Px(3)
	left.AddChild(p.ws.Node)
	dlg.Body.AddChild(left)

	// Right: the highlighted directory's sessions.
	right := core.NewNode(addAgentsPanelPath + ".sess")
	right.Style.Direction = core.Column
	right.Style.FlexGrow = 1
	right.Style.FlexShrink = 1
	right.Style.MinWidth = core.Px(20)
	right.Style.Height = core.Percent(100)
	p.right = widgets.NewText(addAgentsPanelPath+".sess.title", widgets.TextOptions{
		Text:  p.rightTitle(),
		Style: core.Style{Fg: th.Accent, Bold: true},
		Wrap:  textutil.NoWrap, Truncate: true,
	})
	p.right.Node.Style.Height = core.Px(1)
	p.right.Node.Style.Padding = core.Symmetric(0, 1)
	right.AddChild(p.right.Node)
	p.filter = widgets.NewInput(addAgentsPanelPath+".filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Search sessions by keyword…"),
		OnChange:    func(string) { p.rebuildSessions() },
		OnSubmit: func(q string) {
			if !p.goToPath(q) {
				p.toggleCurrent()
			}
		},
		OnCancel: func() { dlg.Close() },
	})
	p.filter.Node.Style.FlexShrink = 0
	right.AddChild(p.filter.Node)
	p.sess = widgets.NewSelect(addAgentsPanelPath+".sess.list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    18,
		OnSelect:      func(item widgets.SelectItem, _ int) { p.toggle(item.ID) },
	})
	p.sess.Node.Focusable = true
	p.sess.Node.Style.FlexGrow = 1
	p.sess.Node.Style.FlexShrink = 1
	p.sess.Node.Style.MinHeight = core.Px(3)
	right.AddChild(p.sess.Node)
	dlg.Body.AddChild(right)

	// Footer: the hint and the one button that joins the checked sessions.
	p.hint = widgets.NewText(addAgentsPanelPath+".hint", widgets.TextOptions{
		Style:    core.Style{Fg: th.Muted},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	p.hint.Node.Style.Height = core.Px(1)
	p.hint.Node.Style.FlexGrow = 1
	p.hint.Node.Style.FlexShrink = 1
	p.hint.Node.Style.MinWidth = core.Px(4)
	dlg.Footer.AddChild(p.hint.Node)
	p.addBtn = widgets.NewButton(addAgentsPanelPath+".add", widgets.ButtonOptions{
		Label:   " ",
		Style:   core.Style{Fg: th.Accent, Bold: true},
		Hover:   core.Style{Fg: th.Accent, Bold: true, Reverse: true},
		Padding: core.Symmetric(0, 1),
		OnClick: func() { p.confirm() },
	})
	p.addBtn.Node.Focusable = true
	p.addBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(p.addBtn.Node)

	// Keys: Tab and the arrows move between the panes and the button,
	// Ctrl+Enter joins, Esc closes; everything else is the widgets' own.
	// The sessions stop is the filter (typing filters, a path and Enter
	// jumps), with the arrow keys forwarded to the list beside it.
	p.keyHook(p.ws.Node)
	p.keyHook(p.sess.Node)
	p.keyHook(p.addBtn.Node)
	p.keyHook(dlg.Root)
	p.filterHook()

	p.dlg = dlg
	s.addAgentsPanel = p
	p.rebuildWorkspaces()
	p.loadSessions(p.wsPath)

	r := route.Route{Kind: route.Dialog, ID: addAgentsPanelPath}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: p.focusNode(), Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
		return
	}
}

// dialogWidth keeps the two panes wide enough for a session title plus the
// right pane's id and age on a 120-column terminal, and never wider than the
// terminal.
func (p *addAgentsPicker) dialogWidth() int {
	w, _ := p.sh.app.Size()
	width := w - 6
	if width > 112 {
		width = 112
	}
	if width < 80 {
		width = 80
	}
	return width
}

// keyHook routes the shared keys before the node's own handler.
func (p *addAgentsPicker) keyHook(n *core.Node) {
	if n == nil {
		return
	}
	orig := n.KeyFunc
	n.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if p.sharedKey(ev) {
			return true
		}
		if orig != nil {
			return orig(n, ev)
		}
		return false
	}
}

// sharedKey handles the keys every part of the dialog answers to.
func (p *addAgentsPicker) sharedKey(ev *core.KeyEvent) bool {
	if p.closed {
		return false
	}
	switch {
	case ev.Key == core.KeyTab:
		p.focus = (p.focus + 1) % addAgentsFocusCount
		p.focusCurrent()
		return true
	case ev.Key == core.KeyEnter && ev.Mods&core.ModCtrl != 0:
		p.confirm()
		return true
	case ev.Key == core.KeyEsc:
		p.dlg.Close()
		return true
	case ev.Key == core.KeyLeft && p.focus == addAgentsFocusSessions && p.filter != nil && p.filter.Value() == "":
		p.focus = addAgentsFocusWorkspaces
		p.focusCurrent()
		return true
	case ev.Key == core.KeyRight && p.focus == addAgentsFocusWorkspaces:
		p.focus = addAgentsFocusSessions
		p.focusCurrent()
		return true
	}
	return false
}

func (p *addAgentsPicker) focusNode() *core.Node {
	switch p.focus {
	case addAgentsFocusWorkspaces:
		return p.ws.Node
	case addAgentsFocusButton:
		return p.addBtn.Node
	}
	return p.filter.Node
}

// filterHook gives the filter the shared keys and forwards the list's
// navigation to the sessions list, so one focus stop types and walks.
func (p *addAgentsPicker) filterHook() {
	n := p.filter.Node
	orig := n.KeyFunc
	n.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if p.sharedKey(ev) {
			return true
		}
		switch ev.Key {
		case core.KeyUp, core.KeyDown, core.KeyHome, core.KeyEnd:
			if p.sess != nil && p.sess.Node.KeyFunc != nil && p.sess.Node.KeyFunc(p.sess.Node, ev) {
				return true
			}
		}
		if orig != nil {
			return orig(n, ev)
		}
		return false
	}
}

func (p *addAgentsPicker) focusCurrent() {
	if p.sh != nil && p.sh.app != nil {
		p.sh.app.Focus(p.focusNode())
	}
}

// rightTitle names the sessions pane after the highlighted directory.
func (p *addAgentsPicker) rightTitle() string {
	name := p.wsPath
	if i := strings.LastIndex(name, "/"); i >= 0 && i < len(name)-1 {
		name = "…" + name[i:]
	}
	return p.sh.trf("SESSIONS · %s", name)
}

// rebuildWorkspaces fills the left pane: the recent workspaces with the
// browse row, or the directory tree with the way back.
func (p *addAgentsPicker) rebuildWorkspaces() {
	if p.ws == nil {
		return
	}
	items := []widgets.SelectItem{}
	if p.browsing {
		items = append(items, widgets.SelectItem{ID: addAgentsRecentID, Label: p.sh.trUI("← Recent workspaces"), Description: p.sh.trUI("back to the list")})
		parent := filepath.Dir(p.browseDir)
		items = append(items, widgets.SelectItem{ID: addAgentsUpID, Label: "../", Description: parent, Data: parent})
		for _, d := range p.subdirs(p.browseDir) {
			label := filepath.Base(d) + "/"
			if strings.HasSuffix(d, "/.ggcode/worktrees") {
				// The worktrees directory is hidden under .ggcode; its
				// short name alone would not say what it is.
				label = ".ggcode/worktrees/"
			}
			items = append(items, widgets.SelectItem{ID: d, Label: label, Description: d, Data: d})
		}
	} else {
		for _, w := range p.recent() {
			desc := fmt.Sprintf("%s · %d %s", w.Path, w.Sessions, p.sh.trUI("sessions"))
			if w.Here {
				desc = p.sh.trUI("here") + " · " + desc
			}
			items = append(items, widgets.SelectItem{ID: w.Path, Label: w.Name, Description: desc, Data: w.Path})
		}
		if p.opts.Browse != nil {
			items = append(items, widgets.SelectItem{ID: addAgentsBrowseID, Label: p.sh.trUI("+ Browse a directory…"), Description: p.sh.trUI("walk the directories from here · or type a path (/ or ~) and press enter")})
		}
	}
	p.ws.SetItems(items)
	p.selectWorkspaceRow()
}

// recent returns the recent workspaces: the current one first, then the
// last used.
func (p *addAgentsPicker) recent() []AddAgentsWorkspace {
	if p.opts.Workspaces == nil {
		return nil
	}
	list := append([]AddAgentsWorkspace(nil), p.opts.Workspaces()...)
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Here != list[j].Here {
			return list[i].Here
		}
		return list[i].LastUsed.After(list[j].LastUsed)
	})
	return list
}

// subdirs lists a directory's subdirectories through the host's Browse
// hook; a failure becomes an empty tree (the row for the error shows in the
// sessions pane).
func (p *addAgentsPicker) subdirs(dir string) []string {
	if p.opts.Browse == nil {
		return nil
	}
	list, err := p.opts.Browse(dir)
	if err != nil {
		return nil
	}
	sort.Strings(list)
	return list
}

// selectWorkspaceRow highlights the row of the directory on the right.
func (p *addAgentsPicker) selectWorkspaceRow() {
	idx := -1
	for i, it := range p.ws.Items {
		if it.ID == p.wsPath {
			idx = i
			break
		}
	}
	if idx < 0 {
		if p.browsing && len(p.ws.Items) > 1 {
			idx = 1
		} else if len(p.ws.Items) > 0 {
			idx = 0
		}
	}
	if idx >= 0 {
		p.ws.SetSelected(idx)
	}
}

// chooseWorkspace answers a click or Enter on a directory row.
func (p *addAgentsPicker) chooseWorkspace(id string) {
	switch id {
	case addAgentsBrowseID:
		p.browsing = true
		p.browseDir = p.wsPath
		if p.browseDir == "" {
			p.browseDir = p.opts.Current
		}
		p.rebuildWorkspaces()
	case addAgentsRecentID:
		p.browsing = false
		p.rebuildWorkspaces()
	case addAgentsUpID:
		if p.browsing {
			p.browseDir = filepath.Dir(p.browseDir)
			p.loadSessions(p.browseDir)
			p.rebuildWorkspaces()
		}
	default:
		p.loadSessions(id)
		if p.browsing {
			p.browseDir = id
			p.rebuildWorkspaces()
		} else {
			p.selectWorkspaceRow()
		}
	}
}

// loadSessions lists a directory's sessions into the right pane; the picker
// keeps the checked sessions across directories.
func (p *addAgentsPicker) loadSessions(ws string) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return
	}
	p.wsPath = ws
	p.sessions, p.loaded = p.opts.Sessions(ws)
	// Pinned sessions first, then the newest - whatever order the host
	// listed them in.
	sort.SliceStable(p.sessions, func(i, j int) bool {
		if p.sessions[i].Pinned != p.sessions[j].Pinned {
			return p.sessions[i].Pinned
		}
		return p.sessions[i].UpdatedAt.After(p.sessions[j].UpdatedAt)
	})
	p.rebuildSessions()
	p.syncAddAgents()
}

// rebuildSessions renders the sessions pane for the filter and the checks.
func (p *addAgentsPicker) rebuildSessions() {
	if p.sess == nil {
		return
	}
	// The cursor stays on the row the user just checked: a rebuild after a
	// toggle that jumped back to the top made the next Down+Enter uncheck
	// the same session again (journey 52).
	prev, hadPrev := p.sess.SelectedItem()
	q := strings.ToLower(strings.TrimSpace(p.filter.Value()))
	// Every directory offers a new session on top, the way the spawn
	// picker does: an agent that starts fresh there.
	box := "☐ "
	if p.newChecked[p.wsPath] {
		box = "☑ "
	}
	items := []widgets.SelectItem{{ID: addAgentsNewID, Label: box + p.sh.trUI("New session"), Description: p.sh.trUI("start fresh")}}
	if p.loaded != nil {
		items = append(items, widgets.SelectItem{ID: addAgentsFailedID, Label: p.sh.trUI("Could not list this directory"), Description: p.loaded.Error(), Disabled: true})
	}
	for _, s := range p.sessions {
		hay := strings.ToLower(s.ID + " " + s.Title + " " + s.Detail)
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		title := s.Title
		if strings.TrimSpace(title) == "" {
			title = p.sh.trUI("New session")
		}
		desc := s.Detail
		if s.HeldBy != "" {
			desc += " · " + p.sh.trf("in use by %s", s.HeldBy)
		}
		box := "☐ "
		if p.checked[s.ID] {
			box = "☑ "
		}
		items = append(items, widgets.SelectItem{ID: s.ID, Label: box + title, Description: desc, Disabled: s.HeldBy != "", Data: s})
	}
	if len(items) == 0 {
		items = append(items, widgets.SelectItem{ID: addAgentsEmptyID, Label: p.sh.trUI("No sessions in this directory yet"), Description: p.sh.trUI("run ggcode there once and it shows up here"), Disabled: true})
	}
	p.sess.SetItems(items)
	sel := 0
	if hadPrev {
		for i, it := range items {
			if it.ID == prev.ID {
				sel = i
				break
			}
		}
	}
	if len(p.sess.Items) > 0 {
		p.sess.SetSelected(sel)
	}
	if p.right != nil {
		p.right.SetText(p.rightTitle())
	}
	p.syncAddAgents()
}

// goToPath answers a typed directory in the filter ("/…", "~/…", "./…",
// "../…") with Enter: the tree lands on it and its sessions show - the
// keyboard way to a directory the recent list and the tree do not have
// nearby.
func (p *addAgentsPicker) goToPath(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" {
		return false
	}
	known := false
	for _, prefix := range []string{"/", "~", "./", "../"} {
		known = known || strings.HasPrefix(q, prefix)
	}
	if !known {
		return false
	}
	path := q
	if strings.HasPrefix(path, "~") {
		if home := util.HomeDir(); home != "" {
			path = filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return false
	}
	p.filter.SetValue("")
	p.browsing = true
	p.browseDir = path
	p.loadSessions(path)
	p.rebuildWorkspaces()
	return true
}

// toggleCurrent checks or unchecks the highlighted session.
func (p *addAgentsPicker) toggleCurrent() {
	if item, ok := p.sess.SelectedItem(); ok && !item.Disabled {
		p.toggle(item.ID)
	}
}

// toggle checks or unchecks one session; held sessions never toggle.
func (p *addAgentsPicker) toggle(id string) {
	if id == addAgentsNewID {
		p.toggleNew()
		return
	}
	for _, s := range p.sessions {
		if s.ID != id {
			continue
		}
		if s.HeldBy != "" {
			return
		}
		if p.checked[id] {
			delete(p.checked, id)
			for i, pk := range p.picks {
				if pk.SessionID == id {
					p.picks = append(p.picks[:i], p.picks[i+1:]...)
					break
				}
			}
		} else {
			p.checked[id] = true
			p.picks = append(p.picks, AddAgentsPick{Workspace: p.wsPath, SessionID: id, Title: s.Title})
		}
		break
	}
	p.rebuildSessions()
}

// toggleNew checks or unchecks the directory's "New session" row: the
// pick carries no session id, the host starts a fresh one there.
func (p *addAgentsPicker) toggleNew() {
	if p.newChecked[p.wsPath] {
		delete(p.newChecked, p.wsPath)
		for i, pk := range p.picks {
			if pk.Workspace == p.wsPath && pk.SessionID == "" {
				p.picks = append(p.picks[:i], p.picks[i+1:]...)
				break
			}
		}
	} else {
		p.newChecked[p.wsPath] = true
		p.picks = append(p.picks, AddAgentsPick{Workspace: p.wsPath})
	}
	p.rebuildSessions()
}

// confirm hands the checked sessions to the host and closes the dialog.
func (p *addAgentsPicker) confirm() {
	if p.closed || len(p.picks) == 0 {
		return
	}
	picks := append([]AddAgentsPick(nil), p.picks...)
	p.dlg.Close()
	p.opts.OnAdd(picks)
}

// syncAddAgents refreshes the hint and the button label.
func (p *addAgentsPicker) syncAddAgents() {
	if p.hint != nil {
		p.hint.SetText(p.sh.trf("%d selected · tab pane · enter pick · ctrl+enter add · esc close", len(p.picks)))
	}
	if p.addBtn != nil {
		p.addBtn.SetLabel(p.sh.trf("Add %d", len(p.picks)))
	}
}

// picks returns the checked sessions in the order they were checked (tests
// and the host's batch read the same list).
func (p *addAgentsPicker) pickList() []AddAgentsPick {
	return append([]AddAgentsPick(nil), p.picks...)
}
