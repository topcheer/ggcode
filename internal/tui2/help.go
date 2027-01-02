package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

const helpText = `# Keyboard shortcuts

- **Ctrl+P** command palette · **Ctrl+B** sidebar · **Alt+F** filter sidebar
- **Alt+R** Room · **Alt+A** agents · **Alt+T** notification history · **Alt+B** bookmark (the Board in a fleet) · **Alt+I** latest image
- **Enter** send · **Ctrl+J** newline · **Esc** cancel run
- **$** or **!** shell command · **#** LAN chat · **@** file mention
- **Ctrl+R** prompt history · **Ctrl+F** find in transcript
- **PgUp/PgDn** scroll transcript · **Alt+Home/End** jump to top/bottom
- **Alt+E** expand newest tool/thinking row
- **Ctrl+O** running tool's full output · **Alt+P** pause/resume its follow · **Ctrl+X** abort the run
- **Shift+Tab** cycle permission mode
- **Alt+M** switch model · **Ctrl+G** cycle reasoning effort
- **Alt+↑/↓** previous/next session
- **Ctrl+N / Ctrl+L** new session
- **Ctrl+V** paste image or text · **Ctrl+Shift+C** copy · **Alt+C** copy reply · **Ctrl+Q** quit
- Approvals: **y** allow · **a** always · **n/Esc** deny · Questions: **↑↓/Space/Enter**
- **Ctrl+C** once closes a panel · twice quits/stops a run
- **macOS:** **⌥ Option** is **Alt** (Option+R is read as Alt+R). For chords Option cannot send (Alt+E/I/N, Alt+↑/↓) press **Esc**, release, then the key

# Slash commands

- Type **/** for inline command suggestions · **↑↓** choose · **Tab** complete
- **/help** — help · **/onboard** — reopen setup
- **/new** — start a new session · **/clear** — alias of /new
- **/find** — search the transcript
- **/history** — recall an earlier prompt
- **/toasts** — recent toast notifications
- **/bookmark** — bookmark the latest assistant response
- **/note <text>** — bookmark with a short note
- **/bookmarks** — jump to a bookmarked response
- **/themes** — preview and apply a TUI theme
- **/keys** — show keyboard shortcuts and configure overrides
- **/workspaces** — switch to a recent workspace (restarts TUI)
- **/group** — toggle sidebar grouping (recency / project)
- **/profiles** — switch config profile (restarts TUI)
- **/sessions** — browse and switch sessions
- **/search <query>** — search message text across all sessions
- **/mcp** — MCP servers panel (reconnect / refresh / enable / disable)
- **/lsp** — language server status per language (ready / not installed / unavailable / failed, binary path); i or Enter installs a missing server, r re-probes
- **/im** — unified IM workbench: add / edit / delete adapters, bind / rebind, pairing code, mute, enable/disable
- **/pc** — PrivateClaw relay sessions (also /privateclaw): list, new (label / group), invite QR, renew, close, bind this workspace
- **/agents** — live subagents & teammates streaming output
- **/skills** — browse skills and insert an invocation prompt
- **/tools** — browse registered tools and copy a tool name
- **/files** — workspace file browser (insert paths)
- **/instructions** — inspect system prompt, memory files and keyed instructions
- **/diff** — scrollable working-tree git diff
- **/checkpoints** — browse/revert file checkpoints (/undo, /redo, /undo-run)
- **/debug** — in-memory debug log
- **/tasks** / **/todo** — task board and todo list
- **/cron** — scheduled cron jobs (pause/resume/delete)
- **/plugins** — loaded plugins and their tools
- **/hooks** — configured hook events and actions
- **/info** — session model, mode, context usage and transcript stats
- **/stats** — session latency, token, tool and per-turn metrics
- **/inbox** — everything waiting for you (approvals, questions, LAN messages, cron results, reports), by priority
- **/config** — browse safe configuration settings
- **/tag <tag>...** / **/untag <tag>...** / **/tags** — manage session tags
- **/branch [N]** / **/fork [N]** — fork this session, optionally dropping N turns
- **/branches** — browse parent, sibling and child branches
- **/branch-switch <id>** — switch to another branch
- **/rewind [N]** — rewind N turns and revert recent checkpoints
- **/goal [text|clear|off]** — set/clear the strategist autopilot goal; no argument shows the goal + workspace graph
- **/share [start|status|stop]** - start/stop the mobile share tunnel; **/et [on|off|show|setup|login]** - public WebUI tunnel; **/webui** - open the local WebUI panel
- **/restart [debug]** — restart ggcode; **/update** — check for a newer release
- **/evidence** — cite claims in the last answer backed by tool evidence
- **/why [N]** — explain recent agent decisions
- **/refusals [clear|forget N]** — show or manage the refusal ledger
- **/traj [list|clear [global]|export [path]|import [path]]** — trajectory learnings
- **/runreport [all]** — evaluate session or cross-session run quality
- **/cost** — show token cost breakdown for the current session
- **/lanchat [status|peers|messages]** — LAN chat node/peers/recent messages
- **/theme [dark|light|high-contrast]** — show or persist the TUI theme
- **/export-training** — export a training sample from this session
- **/inspector** — panel hub listing every available view
- **/usage** — fetch vendor quota / balance usage for the current endpoint
- **/model** — switch model
- **/connect** — vendors, endpoints, API keys and models (also /providers, /endpoints)
- **/mode [supervised|bypass]** — show or set permission mode
- **/effort [auto|low|medium|high]** — cycle or set reasoning effort
- **/rename [title]** — rename the current session
- **/title [title]** — show or set the session title
- **/delete** — delete the current session
- **/pin** / **/unpin** — pin or unpin the current session
- **/compact** — summarize older messages to free context
- **/stop** — stop the running turn
- **/copy** — copy the last assistant response
- **/edit** — load the last prompt into the composer for editing
- **/retry** — resend the last prompt · **/regen** — drop the last answer and regenerate it
- **/skill suggest** / **/skill accept** — review recorded skill suggestions
- **/export** — copy the transcript as Markdown
- **/expand** — expand/collapse the newest tool or thinking row
- **/sidebar** — toggle the session sidebar
- **/quit** — exit ggcode

# Dialog navigation

- **Tab / Shift+Tab** move focus between inputs, lists and buttons
- **Enter / Space** activate a focused button
- **Esc** close the dialog or cancel
`

// filterHelpText keeps sections whose heading matches the query, or keeps a
// heading plus the matching lines inside that section. This makes the long
// shortcut reference searchable without losing the section context.
func filterHelpText(query, base string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return base
	}
	lines := strings.Split(base, "\n")
	var out []string
	var section []string
	flush := func() {
		if len(section) == 0 {
			return
		}
		heading := section[0]
		if strings.Contains(strings.ToLower(heading), q) {
			out = append(out, section...)
			section = nil
			return
		}
		matched := []string{heading}
		for _, line := range section[1:] {
			if strings.Contains(strings.ToLower(line), q) {
				matched = append(matched, line)
			}
		}
		if len(matched) > 1 {
			out = append(out, matched...)
		}
		section = nil
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "# ") {
			flush()
			section = []string{line}
			continue
		}
		section = append(section, line)
	}
	flush()
	return strings.Join(out, "\n")
}

func insertDialogFilter(dlg *widgets.Dialog, node *core.Node) {
	card := dlg.Card
	if len(card.ChildNodes) == 0 {
		card.AddChild(node)
		return
	}
	// Dialog cards are built as Header, Scroll, Footer. Put the filter between
	// the fixed header and the scrolling body so it stays visible.
	node.ParentNode = card
	card.ChildNodes = append([]*core.Node{card.ChildNodes[0], node}, card.ChildNodes[1:]...)
	card.MarkDirty()
}

// OpenHelp opens the keyboard shortcut and slash-command reference.
func (s *Shell) OpenHelp() {
	s.openHelp("")
}

// openHelp opens the help dialog, optionally pre-filtered by query (from
// `/help <query>`).
func (s *Shell) openHelp(query string) {
	if s.helpOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.helpOpen = true
	th := s.theme
	cleanup := func() {
		s.helpOpen = false
		s.helpDLG = nil
		s.helpMD = nil
	}
	var md *widgets.Markdown
	var dlg *widgets.Dialog
	var filter *widgets.Input
	base := helpDocumentFor(s.language)
	initial := strings.TrimSpace(query)
	filter = widgets.NewInput("help.filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Surface, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Filter help…"),
		OnChange: func(q string) {
			if md != nil {
				md.SetText(filterHelpText(q, base))
			}
			if dlg != nil && dlg.Scroll != nil {
				dlg.Scroll.ScrollToTop()
			}
		},
		OnCancel: func() {
			if strings.TrimSpace(filter.Value()) != "" {
				filter.SetValue("")
				if md != nil {
					md.SetText(base)
				}
				if dlg != nil && dlg.Scroll != nil {
					dlg.Scroll.ScrollToTop()
				}
				return
			}
			if dlg != nil {
				dlg.Close()
			}
		},
	})
	filter.Node.Style.FlexShrink = 0
	filter.Node.Style.Margin = core.Insets{Bottom: 1}
	dlg = widgets.NewDialog(widgets.DialogOptions{
		ID:          "help",
		Title:       s.trUI("Help & shortcuts"),
		Width:       74,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	insertDialogFilter(dlg, filter.Node)
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	if initial != "" {
		filter.SetValue(initial)
	}
	body := base
	if initial != "" {
		body = filterHelpText(initial, base)
	}
	md = s.newMarkdown("help.body", s.markdownOpts(body))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	scrollKeys := scrollBoxKeyHandler(dlg.Scroll)
	origFilterKey := filter.Node.KeyFunc
	filter.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyPgUp || ev.Key == core.KeyPgDn {
			if scrollKeys != nil && scrollKeys(ev) {
				return true
			}
		}
		if strings.TrimSpace(filter.Value()) == "" && scrollKeys != nil && scrollKeys(ev) {
			return true
		}
		if origFilterKey != nil {
			return origFilterKey(n, ev)
		}
		return false
	}
	hint := widgets.NewText("help.hint", widgets.TextOptions{
		Text:  s.trUI("type to filter \u00b7 pgup/pgdn scroll \u00b7 esc clear/close"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.helpDLG = dlg
	s.helpMD = md
	r := route.Route{Kind: route.Dialog, ID: "help"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: filter.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
