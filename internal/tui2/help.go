package tui2

import (
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

const helpText = `# Keyboard shortcuts

- **Ctrl+P** command palette · **Ctrl+B** sidebar
- **Enter** send · **Ctrl+J** newline · **Esc** cancel run
- **Ctrl+R** prompt history · **Ctrl+F** find in transcript
- **PgUp/PgDn** scroll transcript · **Alt+Home/End** jump to top/bottom
- **Alt+E** expand newest tool/thinking row
- **Shift+Tab** cycle permission mode
- **Alt+M** switch model · **Ctrl+G** cycle reasoning effort
- **Alt+↑/↓** previous/next session
- **Ctrl+N** new session · **Ctrl+L** clear transcript
- **Ctrl+Shift+C** copy · **Alt+I** image · **Alt+C** copy reply · **Ctrl+Q** quit
- Approvals: **y** allow · **a** always · **n/Esc** deny · Questions: **↑↓/Space/Enter**
- **Ctrl+C** once closes a panel · twice quits/stops a run

# Slash commands

- Type **/** for inline command suggestions · **↑↓** choose · **Tab** complete
- **/help** — help · **/onboard** — reopen setup
- **/clear** — clear the transcript
- **/new** — start a new session
- **/find** — search the transcript
- **/history** — recall an earlier prompt
- **/sessions** — browse and switch sessions
- **/search <query>** — search message text across all sessions
- **/mcp** — MCP servers panel (reconnect / refresh / enable / disable)
- **/im** — IM adapters panel (mute / enable / disable)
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
- **/config** — browse safe configuration settings
- **/tag <tag>...** / **/untag <tag>...** / **/tags** — manage session tags
- **/branch [N]** / **/fork [N]** — fork this session, optionally dropping N turns
- **/branches** — browse parent, sibling and child branches
- **/branch-switch <id>** — switch to another branch
- **/rewind [N]** — rewind N turns and revert recent checkpoints
- **/goal [text|clear|off]** — set/clear the strategist autopilot goal; no argument shows the goal + workspace graph
- **/share [start|status|stop]** — start/stop the share tunnel; **/webui** shows the local WebUI URL
- **/restart [debug]** — restart ggcode; **/update** — check for a newer release
- **/evidence** — cite claims in the last answer backed by tool evidence
- **/why [N]** — explain recent agent decisions
- **/refusals [clear|forget N]** — show or manage the refusal ledger
- **/traj [list|clear [global]|export [path]|import [path]]** — trajectory learnings
- **/runreport [all]** — evaluate session or cross-session run quality
- **/cost** — show token cost breakdown for the current session
- **/knight [status|budget|queue|skills|staging|policies|memory|audit|reflect|on|off]** — Knight guardian
- **/lanchat [status|peers|messages]** — LAN chat node/peers/recent messages
- **/theme [dark|light|high-contrast]** — show or persist the TUI theme
- **/export-training** — export a training sample from this session
- **/inspector** — panel hub listing every available view
- **/usage** — fetch vendor quota / balance usage for the current endpoint
- **/model** — switch model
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
- **/retry** — resend the last prompt
- **/export** — copy the transcript as Markdown
- **/expand** — expand/collapse the newest tool or thinking row
- **/sidebar** — toggle the session sidebar
- **/quit** — exit ggcode

# Dialog navigation

- **Tab / Shift+Tab** move focus between inputs, lists and buttons
- **Enter / Space** activate a focused button
- **Esc** close the dialog or cancel
`

// OpenHelp opens the keyboard shortcut and slash-command reference.
func (s *Shell) OpenHelp() {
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
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "help",
		Title:       "Help & shortcuts",
		Width:       74,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := widgets.NewMarkdown("help.body", s.markdownOpts(helpText))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("help.hint", widgets.TextOptions{
		Text:  "\u2191\u2193 pgup/pgdn scroll \u00b7 esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)

	s.helpDLG = dlg
	s.helpMD = md
	r := route.Route{Kind: route.Dialog, ID: "help"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
