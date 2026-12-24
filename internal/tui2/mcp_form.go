package tui2

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

type mcpFormState struct {
	editName string
	dlg      *widgets.Dialog
	name     *widgets.Input
	typ      *widgets.Input
	command  *widgets.Input
	url      *widgets.Input
	args     *widgets.Input
	env      *widgets.Textarea
	headers  *widgets.Textarea
	errText  *widgets.Text
}

// OpenMCPForm opens a create/edit form for an MCP server configuration.
func (s *Shell) OpenMCPForm(editName string) {
	if s.mcpForm != nil || s.approval != nil {
		return
	}
	if s.opts.MCPConfigProvider == nil || s.opts.OnMCPSave == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("MCP configuration editing is unavailable in this session.")}, true)
		s.SetStatus("MCP editing unavailable")
		return
	}
	reopenPanel := s.mcpPanel != nil
	if reopenPanel {
		// A login in progress must survive this round trip: the panel's
		// OnClose keeps the flows while the flag is up. Dialog.Close runs
		// OnClose synchronously, so the flag can come straight back down.
		s.mcpKeepFlowsOnClose = true
		s.mcpPanel.close()
		s.mcpKeepFlowsOnClose = false
	}
	var cfg MCPServerConfigInfo
	if editName != "" {
		found := false
		for _, c := range s.opts.MCPConfigProvider() {
			if c.Name == editName {
				cfg = c
				found = true
				break
			}
		}
		if !found {
			// The panel closed with the keep flag up, so its OnClose left the
			// login flows alive for a form that is not opening after all: end
			// them here exactly like a plain panel close would have, instead of
			// leaving a poll running with no panel to cancel or show it (#6224
			// review).
			if reopenPanel {
				s.mcpOAuthCancelAll()
			}
			s.toast(s.trUI("MCP server not found"), s.theme.Warning)
			return
		}
	}
	if cfg.Type == "" {
		cfg.Type = "stdio"
	}
	title := "New MCP server"
	if editName != "" {
		title = "Edit MCP server"
	}
	th := s.theme
	st := &mcpFormState{editName: editName}
	cleanup := func() {
		s.mcpForm = nil
		st.dlg = nil
		if reopenPanel {
			s.ui(func() { s.OpenMCP() })
		}
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "mcp.form",
		Title:       title,
		Width:       92,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Card.Style.Height = core.Percent(92)
	dlg.Body.Style.Gap = 1
	errText := widgets.NewText("mcp.form.error", widgets.TextOptions{Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord})
	errText.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(errText.Node)
	st.errText = errText
	addLabel := func(id, text string) {
		l := widgets.NewText(id, widgets.TextOptions{Text: text, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
		l.Node.Style.Height = core.Px(1)
		dlg.Body.AddChild(l.Node)
	}
	input := func(id, value, placeholder string) *widgets.Input {
		in := widgets.NewInput(id, widgets.InputOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: placeholder, Value: value,
			OnSubmit: func(string) { s.saveMCPForm(st) }, OnCancel: dlg.Close,
		})
		dlg.Body.AddChild(in.Node)
		return in
	}
	textarea := func(id, value, placeholder string) *widgets.Textarea {
		ta := widgets.NewTextarea(id, widgets.TextareaOptions{
			Style: core.Style{Bg: th.Panel, Fg: th.Text}, FocusStyle: core.Style{Bg: th.Panel, Fg: th.Text},
			CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg}, Placeholder: placeholder, Value: value,
			MinLines: 2, MaxLines: 6, EnterSubmits: false, OnCancel: dlg.Close,
		})
		dlg.Body.AddChild(ta.Node)
		return ta
	}
	addLabel("mcp.form.name.label", "Name")
	st.name = input("mcp.form.name", cfg.Name, "unique server name")
	addLabel("mcp.form.type.label", "Transport (stdio, http, sse, ws)")
	st.typ = input("mcp.form.type", cfg.Type, "stdio")
	addLabel("mcp.form.command.label", "Command (stdio)")
	st.command = input("mcp.form.command", cfg.Command, "npx, uvx, node, …")
	addLabel("mcp.form.url.label", "URL (http/sse/ws)")
	st.url = input("mcp.form.url", cfg.URL, "https://…")
	addLabel("mcp.form.args.label", "Arguments (space separated, quote args with spaces)")
	st.args = input("mcp.form.args", joinArgsQuoted(cfg.Args), "-y server-package")
	addLabel("mcp.form.env.label", "Environment (KEY=VALUE per line)")
	st.env = textarea("mcp.form.env", mapLines(cfg.Env, "="), "API_KEY=…")
	addLabel("mcp.form.headers.label", "Headers (KEY: VALUE per line)")
	st.headers = textarea("mcp.form.headers", mapLines(cfg.Headers, ": "), "Authorization: Bearer …")
	hint := widgets.NewText("mcp.form.hint", widgets.TextOptions{Text: "ctrl+s save · esc cancel", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap})
	hint.Node.Style.FlexGrow = 1
	dlg.Footer.AddChild(hint.Node)
	saveBtn := widgets.NewButton("mcp.form.save", widgets.ButtonOptions{Label: "Save", Style: core.Style{Fg: th.Success, Bold: true}, Padding: core.Symmetric(0, 1), OnClick: func() { s.saveMCPForm(st) }})
	cancelBtn := widgets.NewButton("mcp.form.cancel", widgets.ButtonOptions{Label: "Cancel", Style: core.Style{Fg: th.Muted}, Padding: core.Symmetric(0, 1), OnClick: dlg.Close})
	saveBtn.Node.Style.FlexShrink = 0
	cancelBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(saveBtn.Node)
	dlg.Footer.AddChild(cancelBtn.Node)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && (ev.Rune == 's' || ev.Rune == 'S') {
			s.saveMCPForm(st)
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	st.dlg = dlg
	s.mcpForm = st
	r := route.Route{Kind: route.Dialog, ID: "mcp.form"}
	s.nav.Bind(r, opentui.ViewBinding{Node: dlg.Root, Focus: st.name.Node, Modal: true, Close: dlg.Close, OnClose: cleanup})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

// splitArgsQuoted splits an argument line on whitespace while keeping quoted
// runs together, so `--header "Authorization: Bearer x"` stays two args instead
// of four. Input without quotes parses exactly like strings.Fields (the
// previous behavior); the quotes themselves are dropped.
func splitArgsQuoted(text string) []string {
	var args []string
	var cur strings.Builder
	quoted := false
	flush := func() {
		if cur.Len() > 0 {
			args = append(args, cur.String())
			cur.Reset()
		}
	}
	for _, r := range text {
		switch {
		case quoted:
			if r == '"' {
				quoted = false
			} else {
				cur.WriteRune(r)
			}
		case r == '"':
			quoted = true
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return args
}

// joinArgsQuoted renders args back into the one-line input. Args containing
// whitespace are double-quoted so splitArgsQuoted round-trips them; every
// other arg is rendered exactly like strings.Join(args, " ").
func joinArgsQuoted(args []string) string {
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t") && !strings.Contains(arg, `"`) {
			arg = `"` + arg + `"`
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ")
}

func mapLines(m map[string]string, sep string) string {
	if len(m) == 0 {
		return ""
	}
	var b strings.Builder
	for k, v := range m {
		b.WriteString(k + sep + v + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func parseMapLines(text, sep string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if i := strings.Index(line, sep); i > 0 {
			out[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+len(sep):])
		}
	}
	return out
}

func (s *Shell) saveMCPForm(st *mcpFormState) {
	if st == nil {
		return
	}
	st.errText.SetText("")
	cfg := MCPServerConfigInfo{
		Name:    strings.TrimSpace(st.name.Value()),
		Type:    strings.ToLower(strings.TrimSpace(st.typ.Value())),
		Command: strings.TrimSpace(st.command.Value()),
		URL:     strings.TrimSpace(st.url.Value()),
		Args:    splitArgsQuoted(st.args.Value()),
		Env:     parseMapLines(st.env.Value(), "="),
		Headers: parseMapLines(st.headers.Value(), ":"),
	}
	if cfg.Name == "" {
		st.errText.SetText("Name is required.")
		s.app.Focus(st.name.Node)
		return
	}
	switch cfg.Type {
	case "", "stdio":
		cfg.Type = "stdio"
		if cfg.Command == "" {
			st.errText.SetText("Command is required for stdio servers.")
			s.app.Focus(st.command.Node)
			return
		}
	case "http", "sse", "ws":
		if cfg.URL == "" {
			st.errText.SetText("URL is required for " + cfg.Type + " servers.")
			s.app.Focus(st.url.Node)
			return
		}
	default:
		st.errText.SetText(fmt.Sprintf("Unsupported transport %q (use stdio, http, sse or ws).", cfg.Type))
		s.app.Focus(st.typ.Node)
		return
	}
	if err := s.opts.OnMCPSave(cfg); err != nil {
		st.errText.SetText(compactOneLine(err.Error(), 120))
		return
	}
	st.dlg.Close()
	// The toasts carry a server name, so they go through trUI with the %s
	// key; SetStatus runs trUI on its text itself.
	if st.editName == "" {
		s.toast(fmt.Sprintf(s.trUI("Created MCP server %s"), cfg.Name), s.theme.Success)
		s.SetStatus("MCP server created")
	} else {
		s.toast(fmt.Sprintf(s.trUI("Updated MCP server %s"), cfg.Name), s.theme.Success)
		s.SetStatus("MCP server updated")
	}
}
