package tui2

import (
	"fmt"
	"math"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

func (s *Shell) sessionInfoText() string {
	info := s.info()
	active := s.activeSession()
	title := strings.TrimSpace(active.Title)
	if title == "" {
		title = s.opts.SessionName
	}
	if title == "" {
		title = "default"
	}
	sid := strings.TrimSpace(active.ID)
	if sid == "" {
		sid = info.SessionID
	}
	model := strings.TrimSpace(info.Model)
	if model == "" {
		model = s.opts.Model
	}
	vendor := strings.TrimSpace(info.Vendor)
	if vendor == "" {
		vendor = s.opts.Vendor
	}
	endpoint := strings.TrimSpace(info.Endpoint)
	mode := strings.ToUpper(strings.TrimSpace(info.Mode))
	if mode == "" {
		mode = "DEFAULT"
	}
	wd := strings.TrimSpace(info.WorkingDir)
	if wd == "" {
		wd = "(unknown)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- **Session:** %s\n", title)
	fmt.Fprintf(&b, "- **Session ID:** %s\n", sid)
	modelDetail := model
	if modelDetail == "" {
		modelDetail = "(not configured)"
	}
	if vendor != "" {
		modelDetail += " \u00b7 " + vendor
		if endpoint != "" {
			modelDetail += " / " + endpoint
		}
	}
	fmt.Fprintf(&b, "- **Model:** %s\n", modelDetail)
	fmt.Fprintf(&b, "- **Permission mode:** %s\n", mode)
	effort := strings.ToLower(strings.TrimSpace(info.ReasoningEffort))
	if effort == "" {
		effort = "auto (adaptive)"
	}
	fmt.Fprintf(&b, "- **Reasoning effort:** %s\n", effort)
	fmt.Fprintf(&b, "- **Working directory:** %s\n", wd)
	if info.ContextWindow > 0 {
		ratio := float64(info.ContextUsed) / float64(info.ContextWindow)
		if ratio < 0 {
			ratio = 0
		}
		pct := int(math.Round(ratio * 100))
		fmt.Fprintf(&b, "- **Context:** %d%% (%s / %s tokens)\n", pct, compactTokens(info.ContextUsed), compactTokens(info.ContextWindow))
	} else {
		b.WriteString("- **Context:** not reported\n")
	}
	if info.InputTokens > 0 || info.OutputTokens > 0 || info.CacheReadTokens > 0 || info.CacheWriteTokens > 0 {
		usage := fmt.Sprintf("%s input \u00b7 %s output tokens", compactTokens(info.InputTokens), compactTokens(info.OutputTokens))
		if info.CacheReadTokens > 0 || info.CacheWriteTokens > 0 {
			usage += fmt.Sprintf(" \u00b7 %s cache read \u00b7 %s cache write", compactTokens(info.CacheReadTokens), compactTokens(info.CacheWriteTokens))
		}
		fmt.Fprintf(&b, "- **Last turn usage:** %s\n", usage)
	} else {
		b.WriteString("- **Last turn usage:** no usage data yet\n")
	}
	users, assistants, tools, agents, others := 0, 0, 0, 0, 0
	for _, e := range s.entries {
		switch e.Kind {
		case EntryUser:
			users++
		case EntryAssistant:
			assistants++
		case EntryTool:
			tools++
		case EntrySubagent:
			agents++
		default:
			others++
		}
	}
	rows := fmt.Sprintf("%d rows", len(s.entries))
	if len(s.entries) == 1 {
		rows = "1 row"
	}
	fmt.Fprintf(&b, "- **Transcript:** %s (%d user, %d assistant, %d tool, %d agent, %d other)\n", rows, users, assistants, tools, agents, others)
	if n := len(s.queued); n > 0 {
		fmt.Fprintf(&b, "- **Queued prompts:** %d\n", n)
	}
	return b.String()
}

// OpenSessionInfo opens the read-only session/usage summary dialog.
func (s *Shell) OpenSessionInfo() {
	if s.infoOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.infoOpen = true
	th := s.theme
	cleanup := func() {
		s.infoOpen = false
		s.infoDLG = nil
		s.infoMD = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "session-info",
		Title:       s.trUI("Session info"),
		Width:       70,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Cyan},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := widgets.NewMarkdown("session.info.body", s.markdownOpts(s.sessionInfoText()))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("session.info.hint", widgets.TextOptions{
		Text:  "\u2191\u2193 pgup/pgdn scroll \u00b7 esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.infoDLG = dlg
	s.infoMD = md
	r := route.Route{Kind: route.Dialog, ID: "session.info"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
