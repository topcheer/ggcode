package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// toolOutputPanel is the modal view of one tool row's streamed output (U1
// "jump to sidebar/fullscreen", PR-R1b): the whole tail the row only shows the
// newest lines of, following the newest line; Esc returns to the transcript.
// It keeps updating while the call runs and shows the result once it ends.
type toolOutputPanel struct {
	dlg   *widgets.Dialog
	body  *widgets.Text
	hint  *widgets.Text
	entry *Entry
}

// OpenRunningToolOutput opens the full-output panel for the newest running
// tool row (ctrl+o); pressed again it closes the open panel. A pending
// approval wins over the toggle, and behind any other layer the key says so
// instead of silently doing nothing.
func (s *Shell) OpenRunningToolOutput() {
	if !s.runningToolKeysAllowed() {
		return
	}
	if p := s.toolPanel; p != nil {
		p.dlg.Close()
		return
	}
	e := s.newestRunningTool(nil)
	if e == nil {
		s.toast(s.trUI("No running tool"), s.theme.Muted)
		return
	}
	s.OpenToolOutputPanel(e)
}

// OpenToolOutputPanel opens the panel for one tool row (the row's "full
// output" segment).
func (s *Shell) OpenToolOutputPanel(e *Entry) {
	if s == nil || e == nil || e.Kind != EntryTool || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	th := s.theme
	cleanup := func() {
		s.toolPanel = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "tool.output",
		Title:       s.toolOutputPanelTitle(&e.Tool),
		Width:       96,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	body := widgets.NewText("tool.output.body", widgets.TextOptions{
		Text:  s.toolOutputPanelText(&e.Tool),
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	body.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(body.Node)
	bindDialogScrollKeys(dlg)
	// Follow the newest line while output streams; scrolling up turns the
	// follow off and scrolling back to the bottom re-arms it (ScrollBox).
	dlg.Scroll.StickyBottom = true
	dlg.Scroll.ScrollToBottom()
	hint := widgets.NewText("tool.output.hint", widgets.TextOptions{
		Text:  s.trUI("esc close · follows the newest line"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.toolPanel = &toolOutputPanel{dlg: dlg, body: body, hint: hint, entry: e}
	r := route.Route{Kind: route.Dialog, ID: "tool.output"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

// toolOutputPanelText is what the panel shows: the result once the call
// finished, otherwise the whole streamed tail.
func (s *Shell) toolOutputPanelText(t *ToolState) string {
	if !t.Running && strings.TrimSpace(t.Result) != "" {
		return t.Result
	}
	if out := strings.TrimSpace(t.Output); out != "" {
		return t.Output
	}
	if t.Running {
		return s.trUI("waiting for result…")
	}
	return s.trUI("no output")
}

// toolOutputPanelTitle names the row and its state.
func (s *Shell) toolOutputPanelTitle(t *ToolState) string {
	label := toolDisplayLabel(t.Name, t.Args)
	if label == "" {
		label = t.Name
	}
	switch {
	case t.Running:
		return label + " · " + s.trUI("output (streaming)")
	case t.Cancelled:
		return label + " · " + s.trUI("cancelled")
	case t.IsError:
		return label + " · " + s.trUI("failed")
	}
	return label + " · " + s.trUI("output")
}

// refreshToolOutputPanel pushes the row's current output into the open panel
// (every streamed batch, and the final result). No-op while closed.
func (s *Shell) refreshToolOutputPanel() {
	p := s.toolPanel
	if p == nil || p.entry == nil {
		return
	}
	t := &p.entry.Tool
	p.body.SetText(s.toolOutputPanelText(t))
	p.dlg.Title.SetText(s.toolOutputPanelTitle(t))
	if !t.Running {
		p.hint.SetText(s.trUI("esc close"))
	}
}
