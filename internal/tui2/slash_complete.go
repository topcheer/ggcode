package tui2

import (
	"fmt"
	"sort"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// slashCommandSpec is one bar entry: name is the composer text Tab completes
// to (a command, or a command with its arguments - "/agent spawn -"), desc
// explains it.
type slashCommandSpec struct {
	name string
	desc string
}

// SlashSuggestion is one argument completion a host offers for its command
// (see SetSlashArgCompleter): Name shows in the bar, Desc explains it.
type SlashSuggestion struct {
	Name string
	Desc string
}

// slashCommandSpecs is the completion order shown while typing a slash
// command. Aliases (/?, /reset, /models, ...) are still accepted when run.
var slashCommandSpecs = []slashCommandSpec{
	{"/help", "Show keyboard shortcuts and slash commands"},
	{"/new", "Start a new session"},
	{"/model", "Switch model or provider"},
	{"/connect", "Manage vendors, endpoints, API keys and discovered models"},
	{"/mode", "Show or set permission mode"},
	{"/effort", "Cycle or set reasoning effort"},
	{"/find", "Search the transcript"},
	{"/history", "Recall an earlier prompt"},
	{"/toasts", "Show recent toast notifications"},
	{"/inbox", "Everything waiting for you: approvals, questions, LAN messages, cron results, sub-agent and worker reports"},
	{"/bookmark", "Bookmark the latest assistant response"},
	{"/note", "Bookmark the latest response with a note"},
	{"/bookmarks", "Jump to a bookmarked response"},
	{"/themes", "Preview and apply a TUI theme"},
	{"/keys", "Show and customize keyboard shortcuts"},
	{"/workspaces", "Switch to a recent workspace"},
	{"/group", "Toggle sidebar grouping (recency/project)"},
	{"/profiles", "Switch config profile"},
	{"/sessions", "Browse and switch sessions"},
	{"/search", "Search message text across all sessions"},
	{"/mcp", "Open MCP servers panel; /mcp answers lists Esc-deferred server questions, /mcp answer <id> <text> answers one, /mcp discard <id> drops it"},
	{"/lsp", "Show language server status and install missing servers"},
	{"/im", "Open IM adapters panel"},
	{"/pc", "Manage PrivateClaw relay sessions (create, invite QR, renew, close, bind)"},
	{"/agents", "Live subagent and teammate streaming panel"},
	{"/agent add", "add several agents at once by picking old sessions (any directory)"},
	{"/agent", "spawn <role> [--workspace W|--worktree] [--model M] [--session ID|--new] · close <name> · list · subscribe <name> mentions|all|none · /agent <name> <text>"},
	{"/room", "Room mode: /room turns it on (room + home), /room close turns it off and deletes the saved Room, /room setname <name> renames it"},
	{"/continue", "Lift the conversation limit: agents may speak again"},
	{"/all", "Tell every agent (<text>)"},
	{"/skills", "Browse and insert skills; /skills list shows states, /skills enable|disable <name> persists a switch"},
	{"/tools", "Browse registered tools"},
	{"/files", "Browse workspace files and insert paths"},
	{"/instructions", "Show system prompt, memory files and keyed instructions"},
	{"/rules", "Alias for /instructions"},
	{"/diff", "Open working-tree git diff"},
	{"/checkpoints", "Browse and revert file checkpoints"},
	{"/undo", "Undo the latest file checkpoint"},
	{"/redo", "Redo the last undone checkpoint"},
	{"/debug", "Open the in-memory debug log"},
	{"/mem", "Memory summary; /mem dump writes a heap profile, /mem gc frees now"},
	{"/tasks", "Browse the task board and todo list"},
	{"/cron", "Browse scheduled cron jobs"},
	{"/plugins", "Browse loaded plugins"},
	{"/hooks", "Browse configured hooks; /hooks list prints indices, /hooks enable|disable|toggle|inject|edit|delete <n> edits them"},
	{"/info", "Show session model, mode and usage"},
	{"/stats", "Show session latency, tool and turn metrics"},
	{"/config", "Browse safe configuration settings"},
	{"/branch", "Fork this session (optionally dropping N turns)"},
	{"/fork", "Alias for /branch"},
	{"/branches", "Browse parent, sibling and child branches"},
	{"/branch-switch", "Switch to a branch by session id"},
	{"/rewind", "Rewind the session and revert recent file checkpoints"},
	{"/tag", "Add one or more tags to the current session"},
	{"/untag", "Remove tags from the current session"},
	{"/tags", "Show the current session tags"},
	{"/goal", "Set the strategist autopilot goal, or show it with no argument"},
	{"/share", "Start the share/WebUI tunnel (status|stop)"},
	{"/unshare", "Stop the share tunnel"},
	{"/webui", "Open WebUI panel: local URL, public etunnel, copy or open browser"},
	{"/et", "Control public etunnel in the WebUI panel (on|off|show|setup|login)"},
	{"/restart", "Restart ggcode (debug)"},
	{"/update", "Check for a newer ggcode release"},
	{"/evidence", "Cite claims in the last answer backed by tool evidence"},
	{"/why", "Explain recent agent decisions"},
	{"/refusals", "Show or manage the persisted refusal ledger"},
	{"/traj", "List, clear, export or import trajectory learnings"},
	{"/runreport", "Evaluate run quality for this session or all sessions"},
	{"/cost", "Show token cost breakdown for this session"},
	{"/lanchat", "LAN chat status and peers; /lanchat approvals decides pending @agent requests"},
	{"/theme", "Show or select the TUI theme (dark/light/high-contrast)"},
	{"/export-training", "Export a training sample from this session"},
	{"/inspector", "Open the panel hub for all views"},
	{"/usage", "Check vendor quota and balance usage"},
	{"/copy", "Copy the last assistant response"},
	{"/edit", "Edit the last prompt in the composer"},
	{"/retry", "Resend the last prompt"},
	{"/regen", "Drop the last answer and regenerate it"},
	{"/regenerate", "Alias of /regen"},
	{"/skill", "suggest | accept <idx> [confirm|draft] [name]: review recorded skill suggestions"},
	{"/export", "Copy the transcript as Markdown"},
	{"/rename", "Rename the current session"},
	{"/title", "Show or set the session title"},
	{"/delete", "Delete the current session"},
	{"/pin", "Pin the current session to the sidebar top"},
	{"/unpin", "Unpin the current session"},
	{"/compact", "Compress older conversation context"},
	{"/clear", "Start a new session (legacy /clear)"},
	{"/sidebar", "Toggle the session sidebar"},
	{"/expand", "Expand or collapse the newest tool/thinking row"},
	{"/stop", "Stop the running turn"},
	{"/quit", "Exit ggcode"},
	{"/onboard", "Reopen model, permission mode and theme setup"},
	// Commands the dispatcher accepted long before the bar listed them
	// (audit follow-up 3); aliases carry the house "Alias for" wording.
	{"/allow", "Always allow a tool (saved to permission_rules.json)"},
	{"/bug", "Report a bug"},
	{"/chat", "Open LAN chat"},
	{"/continue-task", "Continue the in-progress task"},
	{"/context", "Alias for /instructions"},
	{"/memory", "Show loaded memory context; /memory forget|restore <key>, /memory forgotten, /memory clear [confirm] correct auto memory"},
	{"/export-trace", "Export a session trace (--otel for OTLP)"},
	{"/forecast", "Forecast the remaining work"},
	{"/guidance", "Show guidance stats"},
	{"/image", "Attach an image (path), list or clear pending images"},
	{"/impersonate", "Open the impersonation panel"},
	{"/init", "Initialize project memory (AGENTS.md)"},
	{"/lang", "Switch the interface language"},
	{"/nick", "Set the LAN chat nickname"},
	{"/notify", "Show or change notification settings"},
	{"/reflect", "Reflect on the recent work"},
	{"/review", "Review the working-tree changes"},
	{"/commit", "Prepare a commit (--amend, custom message)"},
	{"/stream", "Open the stream panel"},
	{"/style", "Show or set the output style"},
	{"/tmux", "Run a tmux command"},
	{"/undo-run", "Undo the latest run's file changes"},
	{"/memstat", "Alias for /mem"},
}

// slashCommandAliases maps every switch-accepted name the completion bar
// deliberately leaves unlisted (house rule: an alias runs but is not
// suggested) to the listed command it runs. TestSlashSwitchCasesAreKnownToCompletion
// pins that each case of handleSlashCommand is listed in slashCommandSpecs or
// present here, and the unknown-command suggestion (suggestSlashCommand) draws
// from both so a mistyped alias is recognised too.
var slashCommandAliases = map[string]string{
	"/?": "/help", "/commands": "/help",
	"/status": "/info", "/toast-history": "/toasts",
	"/ws": "/workspaces", "/reset": "/clear",
	"/exit": "/quit", "/models": "/model", "/provider": "/model",
	"/providers": "/connect", "/endpoints": "/connect",
	"/privateclaw": "/pc",
	"/subagents":   "/agents", "/swarm": "/agents", "/teammates": "/agents",
	"/qq": "/im", "/telegram": "/im", "/tg": "/im", "/discord": "/im", "/feishu": "/im", "/lark": "/im",
	"/slack": "/im", "/dingtalk": "/im", "/ding": "/im", "/wechat": "/im", "/wecom": "/im", "/matrix": "/im",
	"/mattermost": "/im", "/mm": "/im", "/signal": "/im", "/irc": "/im", "/nostr": "/im", "/twitch": "/im",
	"/whatsapp": "/im", "/wa": "/im",
	"/resume": "/sessions", "/tunnel": "/share", "/pending": "/inbox", "/panels": "/inspector",
	"/cancel": "/stop", "/todo": "/tasks",
}

// knownSlashCommandNames is every name the dispatcher accepts: the listed
// commands (the first word of each spec, so "/agent add" yields "/agent")
// followed by the aliases in lexical order, so an equally close pair of
// candidates always suggests the same one.
func knownSlashCommandNames() []string {
	names := make([]string, 0, len(slashCommandSpecs)+len(slashCommandAliases))
	seen := make(map[string]bool, len(slashCommandSpecs))
	for _, c := range slashCommandSpecs {
		name := c.name
		if i := strings.IndexByte(name, ' '); i >= 0 {
			name = name[:i]
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	aliases := make([]string, 0, len(slashCommandAliases))
	for alias := range slashCommandAliases {
		if !seen[alias] {
			aliases = append(aliases, alias)
		}
	}
	sort.Strings(aliases)
	return append(names, aliases...)
}

func (s *Shell) buildSlashBar(root *core.Node) {
	th := s.theme
	s.slashBar = widgets.NewText("tui2.slashbar", widgets.TextOptions{
		Style:    core.Style{Fg: th.Accent, Bg: th.Panel},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.slashBar.Node.Style.Height = core.Px(1)
	s.slashBar.Node.Style.FlexShrink = 0
	s.slashBar.Node.Style.Padding = core.Symmetric(0, 1)
	s.slashBar.Node.Style.Width = core.Percent(100)
	s.slashBar.Node.Visible = false
	root.AddChild(s.slashBar.Node)
}

// onComposerChange refreshes inline slash-command suggestions.
func (s *Shell) onComposerChange(text string) {
	s.noteActivity()
	if s.slashBar == nil {
		return
	}
	s.scheduleDraftSave(text)
	if !s.historyLoading {
		s.historyNav = -1
	}
	matches := s.suggest(text)
	if len(matches) == 0 {
		s.hideSlashSuggestions()
		return
	}
	s.slashList = matches
	// Prefer an exact command match (for example /mode over /model), then
	// the first prefix match. Up/Down move the selection without changing
	// the typed text.
	s.slashIdx = 0
	prefix := strings.ToLower(strings.TrimPrefix(text, "/"))
	for i, c := range matches {
		if strings.TrimPrefix(c.name, "/") == prefix {
			s.slashIdx = i
			break
		}
	}
	s.slashBar.Node.Visible = true
	s.renderSlashBar()
	s.slashBar.Node.MarkDirty()
	s.app.RequestRender()
}

// suggest is the completion of a composer text, free of UI state: the
// command names for a bare "/prefix" (built-ins, then the project commands),
// or - for a command with words after it - what the host's argument
// completer offers. An entry's name is the text Tab applies (a trailing
// space is added by the caller).
func (s *Shell) suggest(text string) []slashCommandSpec {
	if !strings.HasPrefix(text, "/") {
		return nil
	}
	if i := strings.IndexAny(text, " \t"); i > 0 {
		cmd := strings.ToLower(text[1:i])
		return suggestArgs(s.slashArgs[cmd], cmd, text[i+1:])
	}
	if strings.ContainsAny(text, " \t\n\r") {
		return nil
	}
	prefix := strings.ToLower(strings.TrimPrefix(text, "/"))
	matches := make([]slashCommandSpec, 0, len(slashCommandSpecs))
	for _, c := range slashCommandSpecs {
		if strings.HasPrefix(strings.ToLower(strings.TrimPrefix(c.name, "/")), prefix) {
			matches = append(matches, c)
		}
	}
	// Project commands (F1) complete alongside the built-ins.
	return append(matches, s.customCommandMatches(prefix)...)
}

// SlashSuggest is the completion for a composer text anywhere - the Room
// view's composer asks the host's shell through it. Name is the text Tab
// applies, trailing space included; Desc explains it.
func (s *Shell) SlashSuggest(text string) []SlashSuggestion {
	specs := s.suggest(text)
	out := make([]SlashSuggestion, len(specs))
	for i, c := range specs {
		out[i] = SlashSuggestion{Name: c.name + " ", Desc: c.desc}
	}
	return out
}

func (s *Shell) renderSlashBar() {
	if s.slashBar == nil || len(s.slashList) == 0 {
		return
	}
	if s.slashIdx < 0 || s.slashIdx >= len(s.slashList) {
		s.slashIdx = 0
	}
	c := s.slashList[s.slashIdx]
	text := fmt.Sprintf("\u25b8 %s  %s", c.name, c.desc)
	if len(s.slashList) > 1 {
		text += fmt.Sprintf("  (%d/%d \u00b7 \u2191\u2193 \u00b7 tab complete)", s.slashIdx+1, len(s.slashList))
	} else {
		text += "  (tab complete)"
	}
	s.slashBar.SetText(text)
}

// SetSlashArgCompleter registers argument completion for a command the
// host owns (without the slash): once the composer holds "/<cmd> ", the
// shell asks fn for the words after the command - args are the complete
// words typed so far, partial the word being typed ("" right after a
// space). nil removes it. The shell is not the fleet's owner; the host is.
func (s *Shell) SetSlashArgCompleter(cmd string, fn func(args []string, partial string) []SlashSuggestion) {
	if s.slashArgs == nil {
		s.slashArgs = map[string]func(args []string, partial string) []SlashSuggestion{}
	}
	if fn == nil {
		delete(s.slashArgs, cmd)
		return
	}
	s.slashArgs[cmd] = fn
}

// suggestArgs builds the entries for "/<cmd> <typed>" from a host's
// completer: the bar lists them with the whole line as the name, so Tab
// applies the line; a partial last word narrows them.
func suggestArgs(fn func(args []string, partial string) []SlashSuggestion, cmd, typed string) []slashCommandSpec {
	if fn == nil {
		return nil
	}
	words := strings.Fields(typed)
	partial := ""
	if !strings.HasSuffix(typed, " ") && len(words) > 0 {
		partial = words[len(words)-1]
		words = words[:len(words)-1]
	}
	head := "/" + cmd
	for _, w := range words {
		head += " " + w
	}
	head += " "
	var matches []slashCommandSpec
	for _, c := range fn(words, partial) {
		if c.Name == "" || (partial != "" && !strings.HasPrefix(strings.ToLower(c.Name), strings.ToLower(partial))) {
			continue
		}
		matches = append(matches, slashCommandSpec{name: head + c.Name, desc: c.Desc})
	}
	return matches
}

func (s *Shell) hideSlashSuggestions() {
	if s.slashBar != nil && s.slashBar.Node.Visible {
		s.slashBar.Node.Visible = false
		s.slashBar.Node.MarkDirty()
		if s.app != nil {
			s.app.RequestRender()
		}
	}
	s.slashList = nil
	s.slashIdx = 0
}

// handleSlashNavKey intercepts Up/Down/Tab while suggestions are visible.
func (s *Shell) handleSlashNavKey(ev *core.KeyEvent) bool {
	if s.slashBar == nil || !s.slashBar.Node.Visible || len(s.slashList) == 0 {
		return false
	}
	switch ev.Key {
	case core.KeyEsc:
		// Dismiss suggestions without clearing the typed text; returning
		// false lets the composer still cancel a running turn on Esc.
		s.hideSlashSuggestions()
		return false
	case core.KeyUp:
		s.slashIdx = (s.slashIdx - 1 + len(s.slashList)) % len(s.slashList)
		s.renderSlashBar()
		s.slashBar.Node.MarkDirty()
		return true
	case core.KeyDown:
		s.slashIdx = (s.slashIdx + 1) % len(s.slashList)
		s.renderSlashBar()
		s.slashBar.Node.MarkDirty()
		return true
	case core.KeyTab:
		if ev.Mods != 0 {
			return false
		}
		cmd := s.slashList[s.slashIdx].name
		s.hideSlashSuggestions()
		if s.composer != nil {
			s.composer.SetValue(cmd + " ")
			s.composer.Node.MarkDirty()
		}
		return true
	}
	return false
}
