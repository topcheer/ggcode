package tui2

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/im"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

const askMaxVisibleChoices = 8

// askUserState holds the interactive questionnaire modal for a single
// ask_user (or MCP elicitation) request.
type askUserState struct {
	id       string
	req      toolpkg.AskUserRequest
	resp     chan toolpkg.AskUserResponse
	dialog   *widgets.Dialog
	resolved bool

	index    int
	cursor   []int
	selected []map[int]bool
	freeform []string

	tabs         []*widgets.Button
	progress     *widgets.Text
	qtitle       *widgets.Text
	prompt       *widgets.Text
	choicesBox   *core.Node
	rows         []*core.Node
	rowsQuestion int
	rowsStart    int
	rowsTotal    int
	input        *widgets.Input
	hint         *widgets.Text
	back         *widgets.Button
	primary      *widgets.Button
	cancelBtn    *widgets.Button
}

// RequestAskUser asks the user a structured questionnaire and blocks until it
// is submitted/cancelled or ctx is cancelled. It satisfies tool.AskUserHandler.
func (s *Shell) RequestAskUser(ctx context.Context, req toolpkg.AskUserRequest) (toolpkg.AskUserResponse, error) {
	if len(req.Questions) == 0 {
		return toolpkg.AskUserResponse{}, fmt.Errorf("tui2: ask_user request has no questions")
	}
	id := fmt.Sprintf("ask-%d", s.askUserID.Add(1))
	resp := make(chan toolpkg.AskUserResponse, 1)
	s.ui(func() {
		if ctx.Err() != nil {
			return
		}
		if s.askUser != nil {
			select {
			case resp <- im.BuildAskUserResponseWithStatus(req, nil, toolpkg.AskUserStatusCancelled):
			default:
			}
			return
		}
		s.openAskUserDialog(id, req, resp)
	})
	select {
	case got := <-resp:
		return got, nil
	case <-ctx.Done():
		s.ui(func() {
			if st := s.askUser; st != nil && st.id == id {
				s.resolveAskUser(st, toolpkg.AskUserStatusCancelled)
			}
		})
		return toolpkg.AskUserResponse{}, ctx.Err()
	}
}

// askTitleHeaderCapacity is how many columns the dialog header can give the
// title: the 78-column card minus its border, the close button and padding.
const askTitleHeaderCapacity = 72

func (s *Shell) openAskUserDialog(id string, req toolpkg.AskUserRequest, resp chan toolpkg.AskUserResponse) *askUserState {
	if s.paletteOpen && s.paletteDLG != nil {
		s.paletteDLG.Close()
	}
	th := s.theme
	st := &askUserState{
		id:       id,
		req:      req,
		resp:     resp,
		cursor:   make([]int, len(req.Questions)),
		selected: make([]map[int]bool, len(req.Questions)),
		freeform: make([]string, len(req.Questions)),
	}
	// The questionnaire is the protocol's blocked:kind=question boundary.
	s.osc.blocked(oscKindQuestion, "Question: "+req.Title)
	for i := range st.selected {
		st.selected[i] = map[int]bool{}
	}
	cleanup := func() {
		if st.resolved {
			if s.askUser == st {
				s.askUser = nil
			}
			return
		}
		st.resolved = true
		out := st.buildResponse(toolpkg.AskUserStatusCancelled)
		s.inboxResolveNow("ask_user:" + st.id)
		select {
		case st.resp <- out:
		default:
		}
		if s.opts.OnAskUserResolved != nil {
			s.opts.OnAskUserResolved(st.id, st.req, out)
		}
		if s.askUser == st {
			s.askUser = nil
		}
		s.toast("Question cancelled", th.Warning)
		if s.running {
			s.osc.working()
			s.SetStatus("Resuming run\u2026")
		} else {
			s.SetStatus("Ready")
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = s.trUI("Clarification")
	}
	// The dialog is an app-level layer: a fleet seat's question shows over
	// whatever screen the human looks at (the Room, say), so it must say
	// who asks, like the approval dialog does (UX journey 2026-12-29: a
	// bare "Tea or coffee?" popped over the Room with no agent named).
	if label := strings.TrimSpace(s.opts.AgentLabel); label != "" {
		title = fmt.Sprintf("%s · %s", title, label)
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "askuser",
		Title:       title,
		Width:       78,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Cyan},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	// A click on the backdrop is not an answer: the questionnaire is a
	// blocking question, and an accidental click must not cancel the run.
	// Only Cancel, the header's close button or Esc cancels (owner request
	// 2026-12-28: outside click is a no-op, the user must cancel explicitly).
	dlg.Root.EventFunc = swallowBackdropClicks
	st.dialog = dlg
	dlg.Body.Style.Gap = 1

	// The header already carries the title (truncated to one row); the body
	// repeats it only when the header cannot show it in full. Unconditional
	// it rendered the title twice (owner report 2026-12-31: "ask user 是不是
	// 重复渲染了" - header line + bold body line with the same text).
	if plain := strings.TrimSpace(req.Title); plain != "" && textutil.Width(title) > askTitleHeaderCapacity {
		head := widgets.NewText("ask.head", widgets.TextOptions{
			Text:  plain,
			Style: core.Style{Fg: th.Text, Bold: true},
			Wrap:  textutil.WrapWord,
		})
		dlg.Body.AddChild(head.Node)
	}

	if len(req.Questions) > 1 {
		tabs := core.NewNode("ask.tabs")
		tabs.Style.Direction = core.Row
		tabs.Style.Gap = 1
		tabs.Style.FlexShrink = 0
		for i := range req.Questions {
			idx := i
			btn := widgets.NewButton(fmt.Sprintf("ask.tab.%d", i), widgets.ButtonOptions{
				Label:   "",
				Padding: core.Symmetric(0, 1),
				OnClick: func() { s.askUserSwitch(st, idx) },
			})
			st.tabs = append(st.tabs, btn)
			tabs.AddChild(btn.Node)
		}
		dlg.Body.AddChild(tabs)
	}

	st.progress = widgets.NewText("ask.progress", widgets.TextOptions{
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	dlg.Body.AddChild(st.progress.Node)

	st.qtitle = widgets.NewText("ask.qtitle", widgets.TextOptions{
		Style: core.Style{Fg: th.Text, Bold: true},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(st.qtitle.Node)

	st.prompt = widgets.NewText("ask.prompt", widgets.TextOptions{
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(st.prompt.Node)

	st.choicesBox = core.NewNode("ask.choices")
	st.choicesBox.Style.Direction = core.Column
	st.choicesBox.Style.FlexShrink = 0
	st.choicesBox.Style.Width = core.Percent(100)
	dlg.Body.AddChild(st.choicesBox)

	anyFreeform := false
	for _, q := range req.Questions {
		if askQuestionAllowsFreeform(q) {
			anyFreeform = true
			break
		}
	}
	if anyFreeform {
		input := widgets.NewInput("ask.input", widgets.InputOptions{
			Style:       core.Style{Bg: th.Panel, Fg: th.Text},
			FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
			OnChange: func(v string) {
				st.freeform[st.index] = v
				s.askUserUpdateMeta(st)
			},
			OnSubmit: func(string) { s.askUserPrimary(st) },
			OnCancel: func() { s.resolveAskUser(st, toolpkg.AskUserStatusCancelled) },
		})
		input.Node.Style.Width = core.Percent(100)
		origKey := input.Node.KeyFunc
		input.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
			if st.resolved || st.dialog == nil {
				return false
			}
			q := st.current()
			switch ev.Key {
			case core.KeyUp:
				s.askUserMoveCursor(st, -1)
				return true
			case core.KeyDown:
				s.askUserMoveCursor(st, 1)
				return true
			case core.KeyPgUp:
				s.askUserSwitch(st, st.index-1)
				return true
			case core.KeyPgDn:
				s.askUserSwitch(st, st.index+1)
				return true
			case core.KeySpace:
				if ev.Mods&core.ModCtrl != 0 {
					s.askUserToggleCursor(st)
					return true
				}
				// Space toggles a choice while the freeform field is empty;
				// once the user starts typing it types a normal space.
				if len(q.Choices) > 0 && input.Value() == "" {
					s.askUserToggleCursor(st)
					return true
				}
			case core.KeyRune:
				if ev.Mods == 0 && ev.Rune == ' ' && len(q.Choices) > 0 && input.Value() == "" {
					s.askUserToggleCursor(st)
					return true
				}
			}
			if origKey != nil {
				return origKey(n, ev)
			}
			return false
		}
		st.input = input
		dlg.Body.AddChild(input.Node)
	}

	st.hint = widgets.NewText("ask.hint", widgets.TextOptions{
		Style:    core.Style{Fg: th.Muted},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	dlg.Body.AddChild(st.hint.Node)

	st.back = widgets.NewButton("ask.back", widgets.ButtonOptions{
		Label:   s.trUI("\u2190 Back"),
		Style:   core.Style{Fg: th.Muted, Bg: th.Panel},
		Hover:   core.Style{Fg: th.Text, Bg: th.Hover},
		Padding: core.Symmetric(0, 1),
		OnClick: func() { s.askUserSwitch(st, st.index-1) },
	})
	st.primary = widgets.NewButton("ask.primary", widgets.ButtonOptions{
		Label:   s.trUI("Submit"),
		Style:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true},
		Hover:   core.Style{Fg: th.Bg, Bg: th.Accent, Bold: true, Reverse: true},
		Padding: core.Symmetric(0, 1),
		OnClick: func() { s.askUserPrimary(st) },
	})
	st.cancelBtn = widgets.NewButton("ask.cancel", widgets.ButtonOptions{
		Label:   s.trUI("Cancel"),
		Style:   core.Style{Fg: th.Muted, Bg: th.Panel},
		Hover:   core.Style{Fg: th.Text, Bg: th.Hover},
		Padding: core.Symmetric(0, 1),
		OnClick: func() { s.resolveAskUser(st, toolpkg.AskUserStatusCancelled) },
	})
	dlg.Footer.AddChild(st.back.Node)
	dlg.Footer.AddChild(st.primary.Node)
	dlg.Footer.AddChild(st.cancelBtn.Node)

	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if st.resolved {
			return false
		}
		switch ev.Key {
		case core.KeyEsc:
			s.resolveAskUser(st, toolpkg.AskUserStatusCancelled)
			return true
		case core.KeyEnter:
			s.askUserPrimary(st)
			return true
		case core.KeyUp:
			s.askUserMoveCursor(st, -1)
			return true
		case core.KeyDown:
			s.askUserMoveCursor(st, 1)
			return true
		case core.KeySpace:
			s.askUserToggleCursor(st)
			return true
		case core.KeyPgUp:
			s.askUserSwitch(st, st.index-1)
			return true
		case core.KeyPgDn:
			s.askUserSwitch(st, st.index+1)
			return true
		case core.KeyRune:
			if ev.Mods == 0 {
				switch ev.Rune {
				case 'j':
					s.askUserMoveCursor(st, 1)
					return true
				case 'k':
					s.askUserMoveCursor(st, -1)
					return true
				case ' ':
					s.askUserToggleCursor(st)
					return true
				}
			}
		}
		return false
	}

	s.askUser = st
	// The questionnaire is a pending inbox item (U2) until it is submitted
	// or cancelled; the modal keeps the floor, so the item has no open action.
	s.inboxAddNow(InboxItem{
		ID: "ask_user:" + id, Kind: InboxAskUser,
		Title:  "Question: " + req.Title,
		Detail: askUserFirstPrompt(req),
	})
	s.SetStatus("Waiting for your answer")
	r := route.Route{Kind: route.Dialog, ID: "askuser." + id}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
		return nil
	}
	s.askUserSwitch(st, 0)
	s.notifyAskUserQuestion(st, 0)
	return st
}

func (s *Shell) resolveAskUser(st *askUserState, status string) {
	if st == nil || st.resolved {
		return
	}
	st.resolved = true
	s.inboxResolveNow("ask_user:" + st.id)
	out := st.buildResponse(status)
	select {
	case st.resp <- out:
	default:
	}
	if s.askUser == st {
		s.askUser = nil
	}
	if !s.nav.Pop() && st.dialog != nil {
		st.dialog.Close()
	}
	if status == toolpkg.AskUserStatusSubmitted {
		s.toast(fmt.Sprintf("Submitted %d/%d answers", out.AnsweredCount, out.QuestionCount), s.theme.Success)
	} else {
		s.toast("Question cancelled", s.theme.Warning)
	}
	if s.opts.OnAskUserResolved != nil {
		s.opts.OnAskUserResolved(st.id, st.req, out)
	}
	if s.running {
		s.osc.working()
		s.SetStatus("Resuming run\u2026")
	} else {
		s.SetStatus("Ready")
	}
}

func (st *askUserState) current() toolpkg.AskUserQuestion {
	if st.index < 0 || st.index >= len(st.req.Questions) {
		return toolpkg.AskUserQuestion{}
	}
	return st.req.Questions[st.index]
}

func askQuestionAllowsFreeform(q toolpkg.AskUserQuestion) bool {
	return q.Kind == toolpkg.AskUserKindText || q.AllowFreeform
}

func askChoiceLabel(choice toolpkg.AskUserChoice, index int) string {
	if strings.TrimSpace(choice.Label) != "" {
		return choice.Label
	}
	if strings.TrimSpace(choice.ID) != "" {
		return choice.ID
	}
	return fmt.Sprintf("Choice %d", index+1)
}

func (st *askUserState) saveInput() {
	if st.input == nil || !askQuestionAllowsFreeform(st.current()) {
		return
	}
	if st.index >= 0 && st.index < len(st.freeform) {
		st.freeform[st.index] = st.input.Value()
	}
}

func (st *askUserState) selectedIDs(i int) map[string]struct{} {
	out := map[string]struct{}{}
	if i < 0 || i >= len(st.req.Questions) {
		return out
	}
	q := st.req.Questions[i]
	for ci := range st.selected[i] {
		id := ""
		if ci >= 0 && ci < len(q.Choices) {
			id = q.Choices[ci].ID
		}
		if id == "" {
			id = fmt.Sprintf("choice-%d", ci)
		}
		out[id] = struct{}{}
	}
	return out
}

// notifyAskUserQuestion lets IM mirrors push the current question to remote
// channels (an interactive card when it has choices, a text fallback otherwise).
func (s *Shell) notifyAskUserQuestion(st *askUserState, idx int) {
	if s == nil || s.opts.OnAskUserQuestion == nil || st == nil {
		return
	}
	if idx < 0 || idx >= len(st.req.Questions) {
		return
	}
	s.opts.OnAskUserQuestion(st.id, st.req, idx)
}

// ResolveAskUserRemote answers the open questionnaire from a remote surface
// (mobile tunnel, browser) with a prebuilt response. id must name the open
// questionnaire ("" matches any) so a late answer cannot resolve the next one.
// Returns false when no matching questionnaire is open.
func (s *Shell) ResolveAskUserRemote(id string, resp toolpkg.AskUserResponse) bool {
	if s == nil {
		return false
	}
	done := make(chan bool, 1)
	s.ui(func() {
		st := s.askUser
		if st == nil || st.resolved || (id != "" && st.id != id) {
			done <- false
			return
		}
		status := strings.TrimSpace(resp.Status)
		if status != toolpkg.AskUserStatusSubmitted && status != toolpkg.AskUserStatusCancelled {
			status = toolpkg.AskUserStatusSubmitted
		}
		if status == toolpkg.AskUserStatusSubmitted {
			parsed := parsedFromResponse(resp)
			st.applyParsedAnswers(parsed)
			st.syncInputFromParsed(parsed)
		}
		s.resolveAskUser(st, status)
		done <- true
	})
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

// parsedFromResponse maps a structured questionnaire response onto the dialog's
// per-question answer state. resp.Answers is aligned with req.Questions order
// (see agentruntime.BuildAskUserResponseFromTunnel).
func parsedFromResponse(resp toolpkg.AskUserResponse) []im.ParsedQuestionAnswer {
	out := make([]im.ParsedQuestionAnswer, len(resp.Answers))
	for i, a := range resp.Answers {
		selected := make(map[string]struct{}, len(a.SelectedChoiceIDs))
		for _, id := range a.SelectedChoiceIDs {
			selected[id] = struct{}{}
		}
		out[i] = im.ParsedQuestionAnswer{QuestionIndex: i, Selected: selected, Freeform: a.FreeformText}
	}
	return out
}

// PendingAskUser reports the open questionnaire (id and request), if any.
// Safe to call from any goroutine (marshals onto the UI thread).
func (s *Shell) PendingAskUser() (string, toolpkg.AskUserRequest, bool) {
	type pending struct {
		id  string
		req toolpkg.AskUserRequest
		ok  bool
	}
	ch := make(chan pending, 1)
	if s == nil {
		return "", toolpkg.AskUserRequest{}, false
	}
	s.ui(func() {
		st := s.askUser
		if st == nil || st.resolved {
			ch <- pending{}
			return
		}
		ch <- pending{id: st.id, req: st.req, ok: true}
	})
	select {
	case p := <-ch:
		return p.id, p.req, p.ok
	case <-time.After(2 * time.Second):
		return "", toolpkg.AskUserRequest{}, false
	}
}

// HasPendingAskUser reports whether a questionnaire dialog is currently open.
// Safe to call from any goroutine (marshals onto the UI thread).
func (s *Shell) HasPendingAskUser() bool {
	if s == nil {
		return false
	}
	done := make(chan bool, 1)
	s.ui(func() { done <- s.askUser != nil && !s.askUser.resolved })
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

// ResolveAskUserFromText applies a free-text reply (an IM message) to the open
// questionnaire, mirroring the legacy TUI's remote questionnaire path. It
// reports handled=false when nothing is pending. A parse error leaves the dialog
// open so the sender can retry; the error is returned for the caller to relay.
// On a partial answer the dialog moves to the next unanswered question and the
// IM mirrors are asked to push it.
func (s *Shell) ResolveAskUserFromText(text string) (handled bool, err error) {
	if s == nil || strings.TrimSpace(text) == "" {
		return false, nil
	}
	type outcome struct {
		handled bool
		err     error
	}
	done := make(chan outcome, 1)
	s.ui(func() {
		st := s.askUser
		if st == nil || st.resolved {
			done <- outcome{}
			return
		}
		parsed, completed, nextIdx, err := im.ApplyRemoteQuestionnaireAnswer(st.req, st.parsedAnswers(), text)
		if err != nil {
			done <- outcome{handled: true, err: err}
			return
		}
		st.applyParsedAnswers(parsed)
		if completed {
			st.syncInputFromParsed(parsed)
			s.resolveAskUser(st, toolpkg.AskUserStatusSubmitted)
			done <- outcome{handled: true}
			return
		}
		if nextIdx >= 0 && nextIdx < len(st.req.Questions) {
			s.askUserSwitch(st, nextIdx)
			st.syncInputFromParsed(parsed)
			s.notifyAskUserQuestion(st, nextIdx)
		}
		done <- outcome{handled: true}
	})
	select {
	case out := <-done:
		return out.handled, out.err
	case <-time.After(2 * time.Second):
		return false, nil
	}
}

// parsedAnswers snapshots the dialog's current answers in the IM parser's
// ID-keyed form.
func (st *askUserState) parsedAnswers() []im.ParsedQuestionAnswer {
	parsed := make([]im.ParsedQuestionAnswer, len(st.req.Questions))
	for i := range st.req.Questions {
		parsed[i] = im.ParsedQuestionAnswer{
			QuestionIndex: i,
			Selected:      st.selectedIDs(i),
			Freeform:      strings.TrimSpace(st.freeform[i]),
		}
	}
	return parsed
}

// syncInputFromParsed pushes the remotely parsed freeform of the current
// question into the input widget. saveInput (run by buildResponse and
// askUserSwitch) copies the widget value back into freeform, so without this a
// remote free-text answer would be overwritten by the stale widget value.
func (st *askUserState) syncInputFromParsed(parsed []im.ParsedQuestionAnswer) {
	if st.input == nil || st.index < 0 || st.index >= len(parsed) {
		return
	}
	if !askQuestionAllowsFreeform(st.current()) {
		return
	}
	st.input.SetValue(strings.TrimSpace(parsed[st.index].Freeform))
}

// applyParsedAnswers writes ID-keyed parsed answers back into the dialog's
// index-keyed selection state.
func (st *askUserState) applyParsedAnswers(parsed []im.ParsedQuestionAnswer) {
	for i := range st.req.Questions {
		st.selected[i] = map[int]bool{}
		if i >= len(parsed) {
			continue
		}
		q := st.req.Questions[i]
		for id := range parsed[i].Selected {
			for ci, c := range q.Choices {
				if c.ID == id || (c.ID == "" && id == fmt.Sprintf("choice-%d", ci)) {
					st.selected[i][ci] = true
				}
			}
		}
		if fb := strings.TrimSpace(parsed[i].Freeform); fb != "" {
			st.freeform[i] = fb
		}
	}
}

func (st *askUserState) answered(i int) bool {
	if i < 0 || i >= len(st.req.Questions) {
		return false
	}
	answer := im.BuildAskUserAnswer(st.req.Questions[i], st.selectedIDs(i), strings.TrimSpace(st.freeform[i]))
	return answer.Answered
}

func (st *askUserState) answeredCount() int {
	n := 0
	for i := range st.req.Questions {
		if st.answered(i) {
			n++
		}
	}
	return n
}

func (st *askUserState) buildResponse(status string) toolpkg.AskUserResponse {
	st.saveInput()
	parsed := make([]im.ParsedQuestionAnswer, len(st.req.Questions))
	for i := range st.req.Questions {
		parsed[i] = im.ParsedQuestionAnswer{
			QuestionIndex: i,
			Selected:      st.selectedIDs(i),
			Freeform:      strings.TrimSpace(st.freeform[i]),
		}
	}
	return im.BuildAskUserResponseWithStatus(st.req, parsed, status)
}

func (s *Shell) askUserSwitch(st *askUserState, idx int) {
	if st == nil || st.resolved || idx < 0 || idx >= len(st.req.Questions) {
		return
	}
	st.saveInput()
	st.index = idx
	q := st.current()
	if st.input != nil {
		st.input.SetValue(st.freeform[idx])
		if askQuestionAllowsFreeform(q) {
			ph := strings.TrimSpace(q.Placeholder)
			if ph == "" {
				if q.Kind == toolpkg.AskUserKindText {
					ph = "Type your answer\u2026"
				} else {
					ph = "Add notes (optional)\u2026"
				}
			}
			st.input.Placeholder = ph
			st.input.Node.Visible = true
			st.input.Node.MarkDirty()
			s.app.Focus(st.input.Node)
		} else {
			st.input.Node.Visible = false
			s.app.Focus(st.dialog.Root)
		}
	} else if st.dialog != nil {
		s.app.Focus(st.dialog.Root)
	}
	s.askUserRefresh(st)
}

func (s *Shell) askUserMoveCursor(st *askUserState, delta int) {
	if st == nil || st.resolved {
		return
	}
	q := st.current()
	if len(q.Choices) == 0 {
		return
	}
	cur := st.cursor[st.index] + delta
	if cur < 0 {
		cur = len(q.Choices) - 1
	} else if cur >= len(q.Choices) {
		cur = 0
	}
	st.cursor[st.index] = cur
	if q.Kind != toolpkg.AskUserKindMulti {
		st.selected[st.index] = map[int]bool{cur: true}
	}
	s.askUserRefresh(st)
}

func (s *Shell) askUserToggleCursor(st *askUserState) {
	if st == nil || st.resolved {
		return
	}
	q := st.current()
	if len(q.Choices) == 0 {
		return
	}
	ci := st.cursor[st.index]
	if ci < 0 || ci >= len(q.Choices) {
		return
	}
	if q.Kind == toolpkg.AskUserKindMulti {
		if st.selected[st.index][ci] {
			delete(st.selected[st.index], ci)
		} else {
			st.selected[st.index][ci] = true
		}
	} else {
		st.selected[st.index] = map[int]bool{ci: true}
	}
	s.askUserRefresh(st)
}

func (s *Shell) askUserPrimary(st *askUserState) {
	if st == nil || st.resolved {
		return
	}
	st.saveInput()
	q := st.current()
	// Convenience: Enter on a single-choice question selects the highlighted
	// radio option if nothing is chosen yet.
	if q.Kind == toolpkg.AskUserKindSingle && len(q.Choices) > 0 &&
		len(st.selected[st.index]) == 0 && strings.TrimSpace(st.freeform[st.index]) == "" {
		ci := st.cursor[st.index]
		if ci < 0 || ci >= len(q.Choices) {
			ci = 0
		}
		st.selected[st.index] = map[int]bool{ci: true}
	}
	if st.index < len(st.req.Questions)-1 {
		s.askUserSwitch(st, st.index+1)
		return
	}
	s.resolveAskUser(st, toolpkg.AskUserStatusSubmitted)
}

func (s *Shell) askUserRefresh(st *askUserState) {
	if st == nil {
		return
	}
	s.askUserRebuildChoices(st)
	s.askUserUpdateMeta(st)
}

func (s *Shell) askUserUpdateMeta(st *askUserState) {
	if st == nil || st.dialog == nil {
		return
	}
	th := s.theme
	q := st.current()
	total := len(st.req.Questions)
	answered := st.answeredCount()
	if st.progress != nil {
		st.progress.SetText(fmt.Sprintf("Question %d of %d \u00b7 %d/%d answered", st.index+1, total, answered, total))
	}
	for i, tab := range st.tabs {
		if i >= len(st.req.Questions) {
			continue
		}
		tq := st.req.Questions[i]
		label := fmt.Sprintf("%d %s", i+1, truncateRunes(tq.Title, 14))
		if st.answered(i) {
			label = "\u2713 " + label
		}
		tab.SetLabel(label)
		if i == st.index {
			tab.Style = core.Style{Fg: th.Text, Bg: th.AccentSoft, Bold: true}
			tab.Hover = core.Style{Fg: th.Text, Bg: th.Hover, Bold: true}
		} else {
			tab.Style = core.Style{Fg: th.Muted, Bg: th.Panel}
			tab.Hover = core.Style{Fg: th.Text, Bg: th.Hover}
		}
		tab.Node.MarkDirty()
	}
	if st.qtitle != nil {
		title := strings.TrimSpace(q.Title)
		show := title != "" && (len(st.req.Questions) > 1 || title != strings.TrimSpace(st.req.Title))
		st.qtitle.Node.Visible = show
		if show {
			st.qtitle.SetText(title)
		}
	}
	if st.prompt != nil {
		show := strings.TrimSpace(q.Prompt) != ""
		st.prompt.Node.Visible = show
		if show {
			st.prompt.SetText(strings.TrimSpace(q.Prompt))
		}
	}
	if st.hint != nil {
		free := askQuestionAllowsFreeform(q)
		var parts []string
		if len(q.Choices) > 0 {
			if q.Kind == toolpkg.AskUserKindMulti {
				parts = append(parts, "\u2191\u2193 move", "space toggle")
			} else {
				parts = append(parts, "\u2191\u2193 choose")
			}
			if free {
				parts = append(parts, "type notes")
			}
		} else {
			parts = append(parts, "type your answer")
		}
		if st.index < total-1 || len(st.req.Questions) > 1 {
			if st.index < total-1 {
				parts = append(parts, "enter next")
			} else {
				parts = append(parts, "enter submit")
			}
		} else {
			parts = append(parts, "enter submit")
		}
		if total > 1 {
			parts = append(parts, "pgup/pgdn switch")
		}
		parts = append(parts, "esc cancel")
		st.hint.SetText(strings.Join(parts, " \u00b7 "))
	}
	if st.primary != nil {
		if st.index < total-1 {
			st.primary.SetLabel(s.trUI("Next \u2192"))
		} else {
			st.primary.SetLabel(s.trUI("Submit"))
		}
	}
	if st.back != nil {
		st.back.Node.Visible = total > 1 && st.index > 0
	}
}

func (s *Shell) askUserRebuildChoices(st *askUserState) {
	if st == nil || st.choicesBox == nil {
		return
	}
	q := st.current()
	if len(q.Choices) == 0 {
		if len(st.rows) > 0 || len(st.choicesBox.ChildNodes) > 0 {
			st.choicesBox.ClearChildren()
			st.rows = nil
		}
		st.choicesBox.Visible = false
		return
	}
	st.choicesBox.Visible = true
	total := len(q.Choices)
	start := 0
	if total > askMaxVisibleChoices {
		start = st.cursor[st.index] - askMaxVisibleChoices/2
		if start < 0 {
			start = 0
		}
		if start > total-askMaxVisibleChoices {
			start = total - askMaxVisibleChoices
		}
	}
	end := total
	if start+askMaxVisibleChoices < end {
		end = start + askMaxVisibleChoices
	}
	qidx := st.index
	// Reuse row nodes while the window and question are unchanged so a
	// toggle does not invalidate hit targets mid-click.
	if st.rowsQuestion == qidx && st.rowsStart == start && st.rowsTotal == total && len(st.rows) == end-start {
		for _, r := range st.rows {
			r.MarkDirty()
		}
		return
	}
	st.choicesBox.ClearChildren()
	st.rows = nil
	st.rowsQuestion = qidx
	st.rowsStart = start
	st.rowsTotal = total
	for ci := start; ci < end; ci++ {
		ci := ci
		row := core.NewNode(fmt.Sprintf("ask.choice.%d.%d", qidx, ci))
		row.Style.Height = core.Px(1)
		row.Style.Width = core.Percent(100)
		row.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
			s.drawAskChoiceRow(st, n, ctx, qidx, ci)
		}
		row.EventFunc = func(n *core.Node, ev *core.Event) bool {
			return s.handleAskChoiceEvent(st, n, ev, qidx, ci)
		}
		st.choicesBox.AddChild(row)
		st.rows = append(st.rows, row)
	}
}

func (s *Shell) drawAskChoiceRow(st *askUserState, n *core.Node, ctx *core.DrawContext, qidx, ci int) {
	if qidx < 0 || qidx >= len(st.req.Questions) {
		return
	}
	th := s.theme
	q := st.req.Questions[qidx]
	if ci < 0 || ci >= len(q.Choices) {
		return
	}
	selected := st.selected[qidx][ci]
	cursor := st.index == qidx && st.cursor[qidx] == ci
	style := core.Style{Fg: th.Text}
	bg := core.Color{}
	if selected {
		style.Bold = true
		bg = th.AccentSoft
	}
	if cursor || n.Hovered {
		if bg.IsDefault() {
			bg = th.Hover
		}
		if cursor {
			style.Bold = true
		}
	}
	if !bg.IsDefault() {
		ctx.Fill(n.Bounds, core.Style{Bg: bg})
		style.Bg = bg
	}
	if cursor {
		style.Fg = th.Accent
	}
	mark := "\u25cb"
	if q.Kind == toolpkg.AskUserKindMulti {
		mark = "[ ]"
		if selected {
			mark = "[x]"
		}
	} else if selected {
		mark = "\u25cf"
	}
	prefix := "  "
	if cursor {
		prefix = "\u276f "
	}
	label := prefix + mark + " " + askChoiceLabel(q.Choices[ci], ci)
	ctx.Text(n.Bounds.X, n.Bounds.Y, textutil.Truncate(label, n.Bounds.W, "\u2026"), style, "")
}

func (s *Shell) handleAskChoiceEvent(st *askUserState, n *core.Node, ev *core.Event, qidx, ci int) bool {
	if ev.Type != core.EventMouse {
		return false
	}
	switch ev.Mouse.Action {
	case core.MouseEnter:
		n.Hovered = true
		n.MarkDirty()
		return true
	case core.MouseLeave:
		n.Hovered = false
		n.MarkDirty()
		return true
	case core.MouseClick:
		if st.resolved || st.index != qidx || qidx >= len(st.req.Questions) {
			return true
		}
		q := st.req.Questions[qidx]
		if ci < 0 || ci >= len(q.Choices) {
			return true
		}
		st.cursor[qidx] = ci
		if q.Kind == toolpkg.AskUserKindMulti {
			if st.selected[qidx][ci] {
				delete(st.selected[qidx], ci)
			} else {
				st.selected[qidx][ci] = true
			}
		} else {
			st.selected[qidx] = map[int]bool{ci: true}
		}
		s.askUserRefresh(st)
		return true
	}
	return false
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	if max == 1 {
		return "\u2026"
	}
	return string(r[:max-1]) + "\u2026"
}
