package tui2

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

type paletteCommand struct {
	id    string
	title string
	desc  string
	run   func()
}

// swallowBackdropClicks replaces widgets.Dialog's default backdrop handler,
// which closes the dialog on any click outside the card, with one that only
// consumes the click (the panel underneath never sees it either). Dialogs that
// answer a blocking question - a tool approval, an ask_user questionnaire -
// install it so a stray click is not an answer; only an explicit button or
// key resolves them.
func swallowBackdropClicks(_ *core.Node, ev *core.Event) bool {
	if ev.Type != core.EventMouse {
		return false
	}
	switch ev.Mouse.Action {
	case core.MouseDown, core.MouseUp, core.MouseClick:
		return true
	}
	return false
}

// OpenPalette opens the command palette modal unless another modal is active.
func (s *Shell) OpenPalette() {
	if s.paletteOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	s.paletteCmds = s.paletteCommands()
	s.paletteOpen = true
	th := s.theme
	cleanup := func() {
		s.paletteOpen = false
		s.paletteDLG = nil
		s.paletteIn = nil
		s.paletteSel = nil
		s.paletteCmds = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "palette",
		Title:       s.trUI("Commands"),
		Width:       68,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	filter := widgets.NewInput("palette.filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:  core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Filter commands\u2026"),
		OnChange:    s.filterPalette,
		OnSubmit:    func(string) { s.runSelectedPalette() },
		OnCancel:    func() { dlg.Close() },
	})
	sel := widgets.NewSelect("palette.list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.AccentSoft, Fg: th.Text, Bold: true},
		HoverStyle:    core.Style{Bg: th.Hover},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    8,
		OnSelect: func(item widgets.SelectItem, index int) {
			s.runPalette(item.ID)
		},
	})
	origFilterKey := filter.Node.KeyFunc
	filter.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		switch ev.Key {
		case core.KeyUp, core.KeyDown, core.KeyHome, core.KeyEnd:
			if sel.Node.KeyFunc != nil && sel.Node.KeyFunc(sel.Node, ev) {
				return true
			}
		}
		if origFilterKey != nil {
			return origFilterKey(n, ev)
		}
		return false
	}
	dlg.Body.Style.Gap = 1
	dlg.Body.AddChild(filter.Node)
	dlg.Body.AddChild(sel.Node)
	hint := widgets.NewText("palette.hint", widgets.TextOptions{
		Text:  s.trUI("\u2191\u2193 move \u00b7 enter run \u00b7 esc close"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	dlg.Footer.AddChild(hint.Node)

	s.paletteDLG = dlg
	s.paletteIn = filter
	s.paletteSel = sel
	s.filterPalette("")
	r := route.Route{Kind: route.Dialog, ID: "palette"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: filter.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
		return
	}
}

func (s *Shell) paletteCommands() []paletteCommand {
	cmds := []paletteCommand{
		{
			id: "session.new", title: "New session", desc: "Start a fresh conversation",
			run: s.NewSession,
		},
		{
			id: "chat.clear", title: "Clear transcript (view only)", desc: "Remove all rows from the current view; the model context is untouched (use New session for a fresh context)",
			run: s.ClearTranscript,
		},
		{
			id: "help.open", title: "Help & shortcuts", desc: "Show keyboard shortcuts and slash commands (/help)",
			run: s.OpenHelp,
		},
		{
			id: "mode.shell", title: "Shell command", desc: "Run a shell command in the workspace ($)",
			run: func() { s.enterComposerMode(composerShell) },
		},
		{
			id: "mode.chat", title: "LAN chat", desc: "Send a LAN chat message (#)",
			run: func() { s.enterComposerMode(composerChat) },
		},
		{
			id: "mention.files", title: "Insert file mention", desc: "Pick a workspace file to reference (@)",
			run: s.openMentionPicker,
		},
		{
			id: "info.open", title: "Session info", desc: "Show model, mode, context usage and transcript stats (/info)",
			run: s.OpenSessionInfo,
		},
		{
			id: "toasts.open", title: "Notification history", desc: "Show recent toast messages and missed events (Alt+T)",
			run: s.OpenToastHistory,
		},
		{
			id: "bookmarks.open", title: "Bookmarks", desc: "Jump to a bookmarked assistant response (/bookmarks)",
			run: s.OpenBookmarks,
		},
		{
			id: "bookmark.toggle", title: "Bookmark latest response", desc: "Bookmark or unbookmark the newest assistant reply (Alt+B)",
			run: s.toggleBookmarkLatest,
		},
		{
			id: "theme.picker", title: "Theme picker", desc: "Preview and apply a TUI theme live (/themes)",
			run: s.OpenThemePicker,
		},
		{
			id: "keys.open", title: "Keybindings", desc: "Show and customize keyboard shortcuts (/keys)",
			run: s.OpenKeybindings,
		},
		{
			id: "workspaces.open", title: "Workspaces", desc: "Switch to a recent workspace (restarts the TUI)",
			run: s.OpenWorkspaces,
		},
		{
			id: "sidebar.group", title: "Sidebar grouping", desc: "Toggle recency/project grouping (/group)",
			run: func() { s.setSidebarGrouping("") },
		},
		{
			id: "profiles.open", title: "Profiles", desc: "Switch config profile (restarts the TUI)",
			run: s.OpenProfiles,
		},
		{
			id: "branches.open", title: "Branches", desc: "Browse parent, sibling and child branches (/branches)",
			run: s.OpenBranches,
		},
		{
			id: "inspector.open", title: "Panel hub", desc: "Open any panel from one place (/inspector)",
			run: s.OpenInspector,
		},
		{
			id: "goal.open", title: "Goal graph", desc: "Show the workspace goal graph (/goal)",
			run: s.OpenGoal,
		},
		{
			id: "usage.open", title: "Vendor usage", desc: "Check vendor quota and balance usage (/usage)",
			run: s.OpenUsage,
		},
		{
			id: "stats.open", title: "Session metrics", desc: "Latency, token, tool and per-turn metrics (/stats)",
			run: s.OpenStats,
		},
		{
			id: "config.open", title: "Configuration", desc: "Browse safe configuration settings (/config)",
			run: s.OpenConfig,
		},
		{
			id: "search.sessions", title: "Search all sessions", desc: "Search message text across session history (/search)",
			run: func() { s.OpenSessionSearch("") },
		},
		{
			id: "sessions.open", title: "Switch session", desc: "Search and switch between open sessions (/sessions)",
			run: s.OpenSessions,
		},
		{
			id: "mcp.open", title: "MCP servers", desc: "Inspect, reconnect, refresh or toggle MCP servers (/mcp)",
			run: s.OpenMCP,
		},
		{
			id: "lsp.open", title: "Language servers", desc: "Inspect language server status and install missing servers (/lsp)",
			run: s.OpenLSP,
		},
		{
			id: "im.open", title: "IM adapters", desc: "Inspect, mute or toggle IM adapters (/im)",
			run: s.OpenIM,
		},
		{
			id: "pc.open", title: "PrivateClaw sessions", desc: "Create, invite, renew, close and bind PrivateClaw relay sessions (/pc)",
			run: s.OpenPC,
		},
		{
			id: "agents.open", title: "Agents & teams", desc: "Live subagent and swarm teammate streaming output (/agents)",
			run: s.OpenAgents,
		},
		{
			id: "skills.open", title: "Browse skills", desc: "Search skills and insert a ready-to-send prompt (/skills)",
			run: s.OpenSkills,
		},
		{
			id: "tools.open", title: "Browse tools", desc: "Search registered tools and copy a tool name (/tools)",
			run: s.OpenTools,
		},
		{
			id: "files.open", title: "Browse files", desc: "Browse the workspace and insert file paths (/files)",
			run: s.OpenFiles,
		},
		{
			id: "instructions.open", title: "Instructions & memory", desc: "Inspect system prompt, project memory files and keyed instructions (/instructions)",
			run: s.OpenInstructions,
		},
		{
			id: "diff.open", title: "View git diff", desc: "Scrollable working-tree diff (/diff)",
			run: s.OpenGitDiff,
		},
		{
			id: "checkpoints.open", title: "File checkpoints", desc: "Inspect and revert file checkpoints (/checkpoints)",
			run: s.OpenCheckpoints,
		},
		{
			id: "debug.open", title: "Debug log", desc: "Show recent in-memory debug entries (/debug)",
			run: s.OpenDebug,
		},
		{
			id: "tasks.open", title: "Tasks & todo", desc: "Inspect and update the task board and todo list (/tasks)",
			run: s.OpenTasks,
		},
		{
			id: "cron.open", title: "Scheduled jobs", desc: "Inspect, pause, resume or delete cron jobs (/cron)",
			run: s.OpenCron,
		},
		{
			id: "plugins.open", title: "Plugins", desc: "Browse loaded plugins and their tools (/plugins)",
			run: s.OpenPlugins,
		},
		{
			id: "hooks.open", title: "Hooks", desc: "Browse configured hook events and actions (/hooks)",
			run: s.OpenHooks,
		},
		{
			id: "sidebar.toggle", title: "Toggle sidebar", desc: "Show or hide the session list",
			run: s.ToggleSidebar,
		},
		{
			id: "message.copy_last", title: "Copy last response", desc: "Copy the latest assistant reply to the clipboard",
			run: s.copyLastResponse,
		},
		{
			id: "image.preview_latest", title: "Preview latest image", desc: "Open the newest transcript image fullscreen (Alt+I)",
			run: s.OpenLatestImagePreview,
		},
		{
			id: "transcript.export", title: "Copy transcript as Markdown", desc: "Export the visible transcript to the clipboard (/export)",
			run: s.copyTranscriptMarkdown,
		},
		{
			id: "prompt.edit_last", title: "Edit last prompt", desc: "Load the last prompt into the composer (/edit)",
			run: s.editLastPrompt,
		},
		{
			id: "prompt.retry_last", title: "Retry last prompt", desc: "Resend the last prompt (/retry)",
			run: s.retryLastPrompt,
		},
		{
			id: "find.open", title: "Find in transcript", desc: "Search messages, thinking and tool output",
			run: s.OpenFind,
		},
		{
			id: "history.open", title: "Prompt history", desc: "Recall and edit an earlier prompt (Ctrl+R)",
			run: s.OpenHistory,
		},
		{
			id: "model.open", title: "Switch model", desc: "Current: " + s.modelSummary() + " (Alt+M)",
			run: s.OpenModelPicker,
		},
		{
			id: "effort.cycle", title: "Cycle reasoning effort", desc: "Switch auto / low / medium / high (Ctrl+G)",
			run: s.cycleReasoningEffort,
		},
		{
			id: "transcript.toggle_last", title: "Toggle latest expandable row", desc: "Expand or collapse the newest tool/thinking row (Alt+E)",
			run: func() { s.ToggleLastExpandable() },
		},
		{
			id: "transcript.top", title: "Scroll transcript to top", desc: "Jump to the oldest messages (Alt+Home)",
			run: func() {
				if s.list != nil {
					s.list.ScrollToTop()
				}
			},
		},
		{
			id: "context.compact", title: "Compact context", desc: "Summarize older messages to free context (/compact)",
			run: s.compactContext,
		},
		{
			id: "transcript.bottom", title: "Scroll transcript to bottom", desc: "Jump to the newest messages (Alt+End)",
			run: func() {
				if s.list != nil {
					s.list.ScrollToBottom()
				}
			},
		},
		{
			id: "session.prev", title: "Previous session", desc: "Switch to the previous sidebar session (Alt+\u2191)",
			run: func() { s.CycleSession(-1) },
		},
		{
			id: "session.next", title: "Next session", desc: "Switch to the next sidebar session (Alt+\u2193)",
			run: func() { s.CycleSession(1) },
		},
		{
			id: "session.rename", title: "Rename current session", desc: "Change the title of \"" + s.activeSession().Title + "\"",
			run: s.OpenRenameSession,
		},
		func() paletteCommand {
			if s.activeSession().Pinned {
				return paletteCommand{
					id: "session.unpin", title: "Unpin current session",
					desc: "Remove the pin from \"" + s.activeSession().Title + "\"",
					run:  s.ToggleSessionPin,
				}
			}
			return paletteCommand{
				id: "session.pin", title: "Pin current session",
				desc: "Keep \"" + s.activeSession().Title + "\" at the top of the sidebar",
				run:  s.ToggleSessionPin,
			}
		}(),
		{
			id: "session.delete", title: "Delete current session", desc: "Permanently remove \"" + s.activeSession().Title + "\"",
			run: s.OpenDeleteSession,
		},
	}
	for _, sess := range s.sessions {
		if sess.ID == s.activeSess {
			continue
		}
		sess := sess
		cmds = append(cmds, paletteCommand{
			id:    "session.switch." + sess.ID,
			title: fmt.Sprintf(s.trUI("Switch session: %s"), sess.Title),
			desc:  "Open the session \"" + sess.Title + "\"",
			run:   func() { s.SelectSession(sess.ID) },
		})
	}
	if s.sidebarHistoryCollapsed() && s.sidebarHistorySessionCount() > 0 {
		cmds = append(cmds, paletteCommand{
			id:    "session.history",
			title: "Open session history",
			desc:  fmt.Sprintf("Pick one of the %d older sessions", s.sidebarHistorySessionCount()),
			run:   func() { s.OpenSidebarHistory(s.historyAnchor()) },
		})
	}
	mode := strings.ToUpper(strings.TrimSpace(s.info().Mode))
	if mode == "" {
		mode = "DEFAULT"
	}
	cmds = append(cmds,
		paletteCommand{
			id: "mode.cycle", title: "Cycle permission mode", desc: "Current: " + mode + " \u00b7 switch supervised/bypass",
			run: s.cycleMode,
		},
		paletteCommand{
			id: "composer.focus", title: "Focus composer", desc: "Return keyboard focus to the message input",
			run: func() { s.app.Focus(s.composer.Node) },
		},
		paletteCommand{
			// Shell.Quit, not app.Quit: an in-flight turn is cancelled first so
			// the exit cleanup can persist within its grace period, exactly like
			// Ctrl+Q, /quit and SIGHUP (RequestQuit). Binding app.Quit left the
			// agent goroutine writing at exit and skipped the final session sync.
			id: "app.quit", title: "Quit ggcode", desc: "Exit the opentui shell",
			run: s.Quit,
		},
	)
	return cmds
}

func (s *Shell) filterPalette(query string) {
	if s.paletteSel == nil {
		return
	}
	q := strings.ToLower(strings.TrimSpace(query))
	filtered := q != ""
	items := make([]widgets.SelectItem, 0, len(s.paletteCmds))
	for _, c := range s.orderedPaletteCommands(q) {
		hay := strings.ToLower(c.title + " " + c.desc + " " + paletteShortcutHints[c.id])
		if filtered && !strings.Contains(hay, q) {
			continue
		}
		items = append(items, widgets.SelectItem{
			ID:          c.id,
			Label:       s.trUI(c.title), // titles are catalog keys; descriptions stay English (L1b)
			Description: s.paletteDescription(c, filtered),
		})
	}
	s.paletteSel.SetItems(items)
}

func (s *Shell) runSelectedPalette() {
	if s.paletteSel == nil {
		return
	}
	item, ok := s.paletteSel.SelectedItem()
	if !ok {
		return
	}
	s.runPalette(item.ID)
}

func (s *Shell) runPalette(id string) {
	if !s.paletteOpen || s.paletteDLG == nil {
		return
	}
	var chosen *paletteCommand
	for i := range s.paletteCmds {
		if s.paletteCmds[i].id == id {
			c := s.paletteCmds[i]
			chosen = &c
			break
		}
	}
	s.paletteDLG.Close()
	if chosen != nil && chosen.run != nil {
		s.recordPaletteRecent(chosen.id)
		chosen.run()
	}
}

func (s *Shell) copyLastResponse() {
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind != EntryAssistant || strings.TrimSpace(e.Text) == "" {
			continue
		}
		if s.app.CopyText(e.Text) {
			s.SetStatus(s.trUI("Copied last response"))
		}
		return
	}
	s.toast(s.trUI("No assistant response to copy"), s.theme.Warning)
}

// --- permission approval modal -------------------------------------------

type approvalScope int

const (
	approvalOnce approvalScope = iota
	approvalToolAlways
	approvalProjectAlways
)

type approvalState struct {
	id       string
	toolName string
	input    string
	decision chan permission.Decision
	dialog   *widgets.Dialog
	scroll   *widgets.ScrollBox
	resolved bool
	// openedAt is when this modal appeared; remote bridges compare it with
	// inbound reply timestamps to drop answers to an earlier, expired prompt.
	openedAt time.Time
	// rule is what "Always allow [a]" recorded: a command prefix pattern for
	// shell commands, otherwise the tool name (shown in the toast).
	rule string
}

// allowToolForProject records a tool as always allowed for this project/session.
func (s *Shell) allowToolForProject(toolName string) {
	if strings.TrimSpace(toolName) == "" {
		return
	}
	s.projectAllowsMu.Lock()
	if s.projectAllows == nil {
		s.projectAllows = make(map[string]bool)
	}
	s.projectAllows[toolName] = true
	s.projectAllowsMu.Unlock()
}

func (s *Shell) projectAllowsTool(toolName string) bool {
	s.projectAllowsMu.Lock()
	defer s.projectAllowsMu.Unlock()
	return s.projectAllows[toolName]
}

// resetProjectAllows drops the session-wide "allow" memory: the dialog
// promises "until the session ends", so a new session and a session switch
// start with a clean slate instead of carrying the previous session's grants.
func (s *Shell) resetProjectAllows() {
	s.projectAllowsMu.Lock()
	s.projectAllows = nil
	s.projectAllowsMu.Unlock()
}

// approvalFloorBlocks reports whether the backend's permission policy keeps a
// dangerous floor for this call (ApprovalFloor). Session-wide grants never
// apply to it: one `p` on an earlier run_command must not let an extremely
// dangerous command run silently later, audited as user-approved.
func (s *Shell) approvalFloorBlocks(toolName, input string) bool {
	if floor, ok := s.backend.(ApprovalFloor); ok {
		return floor.BlocksAlwaysApprove(toolName, input)
	}
	return false
}

// requestApproval blocks the calling backend goroutine until the user resolves
// the permission modal or the run context is cancelled.
func (s *Shell) requestApproval(ctx context.Context, toolName, input string) permission.Decision {
	if s.projectAllowsTool(toolName) && !s.approvalFloorBlocks(toolName, input) {
		return permission.Allow
	}
	id := fmt.Sprintf("approval-%d", s.approvalID.Add(1))
	req := &pendingApproval{toolName: toolName, input: input, id: id, resp: make(chan permission.Decision, 1)}
	s.ui(func() { s.showOrQueueApproval(req) })
	select {
	case d := <-req.resp:
		return d
	case <-ctx.Done():
		d := permission.DecisionFromContext(ctx.Err())
		s.ui(func() { s.cancelApproval(id, d) })
		return d
	}
}

// pendingApproval is one backend approval request waiting for its modal.
type pendingApproval struct {
	id       string
	toolName string
	input    string
	resp     chan permission.Decision
}

// showOrQueueApproval opens the approval modal when the single slot is free and
// queues the request otherwise. Parallel tool calls can ask for approval at the
// same time; overwriting the active approval orphaned the earlier request (its
// buttons resolved an id that was no longer current), so the tool call behind
// it waited until the run was cancelled.
func (s *Shell) showOrQueueApproval(req *pendingApproval) {
	// A hidden panel (fleet) keeps the request queued until it is shown.
	if s.approval == nil && (s.opts.IsForeground == nil || s.opts.IsForeground()) {
		s.openApprovalDialog(req.id, req.toolName, req.input, req.resp)
		s.noteApprovalQueue()
		return
	}
	s.approvalQueue = append(s.approvalQueue, req)
	s.noteApprovalQueue()
}

// foreground reports whether this shell is the screen the human looks at.
func (s *Shell) foreground() bool {
	return s.opts.IsForeground == nil || s.opts.IsForeground()
}

// keyboardSide reports whether this shell may take the keyboard by itself
// (construction, Run's first tick, a finished turn): only the screen on
// display (IsVisible). IsForeground is wider - a hidden panel with a remote
// human bound to it opens its approvals right away - and a remote-bound
// panel's finished turn used to pull the keys off the Room (UX journey
// 2026-12-29). A shell without IsVisible falls back to foreground().
func (s *Shell) keyboardSide() bool {
	if s.opts.IsVisible != nil {
		return s.opts.IsVisible()
	}
	return s.foreground()
}

// noteApprovalQueue reports the number of open + queued approvals.
func (s *Shell) noteApprovalQueue() {
	if s.opts.OnApprovalQueue == nil {
		return
	}
	n := len(s.approvalQueue)
	if s.approval != nil {
		n++
	}
	s.opts.OnApprovalQueue(n)
}

// openNextApproval gives the freed modal slot to the next queued request.
func (s *Shell) openNextApproval() {
	if s.approval != nil || len(s.approvalQueue) == 0 || !s.foreground() {
		return
	}
	req := s.approvalQueue[0]
	s.approvalQueue = s.approvalQueue[1:]
	s.openApprovalDialog(req.id, req.toolName, req.input, req.resp)
	s.noteApprovalQueue()
}

// cancelApproval drops req from the queue (nobody will ever see its modal) or
// resolves it when it is the one on screen.
func (s *Shell) cancelApproval(id string, d permission.Decision) {
	for i, req := range s.approvalQueue {
		if req.id != id {
			continue
		}
		s.approvalQueue = append(s.approvalQueue[:i], s.approvalQueue[i+1:]...)
		select {
		case req.resp <- d:
		default:
		}
		s.noteApprovalQueue()
		return
	}
	s.resolveApproval(id, d, approvalOnce)
	s.noteApprovalQueue()
}

func (s *Shell) openApprovalDialog(id, toolName, input string, resp chan permission.Decision) {
	// A palette may have been opened while the agent was streaming; close it so
	// the approval modal has unobstructed focus.
	if s.paletteOpen && s.paletteDLG != nil {
		s.paletteDLG.Close()
	}
	// The model picker has no running gate either (legacy parity): an approval
	// that lands while it is open takes focus the same way.
	if s.modelOpen && s.modelDLG != nil {
		s.modelDLG.Close()
	}
	th := s.theme
	var st *approvalState
	// The permission dialog (which carries the diff preview for edit tools) is
	// the protocol's blocked:kind=permission boundary.
	s.osc.blocked(oscKindPermission, "Approval needed: "+toolName)
	cleanup := func() {
		if st != nil && !st.resolved {
			st.resolved = true
			select {
			case st.decision <- permission.Deny:
			default:
			}
		}
		if s.approval != nil && s.approval.id == id {
			s.approval = nil
			s.approvalResolvedAt = time.Now()
			s.noteApprovalQueue()
			s.inboxResolveNow("approval:" + id)
			// The modal went away without a user decision (session switch,
			// nav clear): hand the slot to the next queued request.
			s.ui(func() { s.openNextApproval() })
		}
	}
	title := s.trUI("Permission required")
	if label := strings.TrimSpace(s.opts.AgentLabel); label != "" {
		title = fmt.Sprintf("%s · %s", title, label)
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "approval",
		Title:       title,
		Width:       78,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Warning},
		OnClose:     cleanup,
	})
	// The action list is part of the body. Give the card a near-full height so
	// all four actions stay visible instead of being clipped by auto-sizing.
	dlg.Card.Style.Height = core.Percent(95)
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	// A click on the backdrop is not a Deny (same rule as the ask_user
	// questionnaire): Enter / y / a / n / Esc or a button decides.
	dlg.Root.EventFunc = swallowBackdropClicks
	dlg.Body.Style.Gap = 0
	dlg.Body.Style.FlexShrink = 0
	name := toolName
	if name == "" {
		name = "tool"
	}
	what := widgets.NewText("approval.what", widgets.TextOptions{
		Text:  fmt.Sprintf(s.trUI("Allow %s to run?"), name),
		Style: core.Style{Fg: th.Text, Bold: true},
		Wrap:  textutil.WrapWord,
	})
	what.Node.Style.Height = core.Px(1)
	dlg.Body.AddChild(what.Node)
	if label := toolDisplayLabel(toolName, input); label != "" && !strings.EqualFold(label, toolName) {
		summary := widgets.NewText("approval.summary", widgets.TextOptions{
			Text:  label,
			Style: core.Style{Fg: th.Text},
			Wrap:  textutil.WrapWord,
		})
		dlg.Body.AddChild(summary.Node)
	}
	risk := widgets.NewText("approval.risk", widgets.TextOptions{
		Text:  s.trUI("Review the arguments before allowing. Esc denies and keeps the run safe."),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.WrapWord,
	})
	// No fixed Height here (nor on the hint below): the wrapped risk line is
	// 77 cells in ko, two rows at the dialog's width, and Px(1) clipped the
	// second row (#6235 second opinion (6), pinned by
	// TestApprovalDialogRiskLineIsNotClipped). The dialog grows by that row.
	dlg.Body.AddChild(risk.Node)
	var approvalScroll *widgets.ScrollBox
	if path, preview, ok := approvalPreview(toolName, input); ok && preview != "" {
		previewLabel := widgets.NewText("approval.diff.label", widgets.TextOptions{
			Text:     s.trUI("Changes to ") + path,
			Style:    core.Style{Fg: th.Muted},
			Wrap:     textutil.NoWrap,
			Truncate: true,
		})
		dlg.Body.AddChild(previewLabel.Node)
		scroll := widgets.NewScrollBox("approval.diff.scroll", widgets.ScrollBoxOptions{
			Background:    core.Style{Bg: th.Panel},
			Scrollbar:     core.Style{Fg: th.Border, Dim: true},
			ShowScrollbar: true,
		})
		scroll.Node.Style.Height = core.Px(3)
		diffView := widgets.NewDiff("approval.diff", widgets.DiffOptions{
			Text:  preview,
			Style: core.Style{Fg: th.Text, Bg: th.Panel},
			Wrap:  true,
		})
		diffView.Node.Style.Width = core.Percent(100)
		scroll.Content.AddChild(diffView.Node)
		dlg.Body.AddChild(scroll.Node)
		approvalScroll = scroll
	} else if shown := toolArgsText(input); shown != "" {
		if len([]rune(shown)) > 1400 {
			shown = string([]rune(shown)[:1400]) + "\n\u2026"
		}
		scroll := widgets.NewScrollBox("approval.args.scroll", widgets.ScrollBoxOptions{
			Background:    core.Style{Bg: th.Panel},
			Scrollbar:     core.Style{Fg: th.Border, Dim: true},
			ShowScrollbar: true,
		})
		scroll.Node.Style.Height = core.Px(3)
		args := widgets.NewText("approval.args", widgets.TextOptions{
			Text:  shown,
			Style: core.Style{Fg: th.Warning},
			Wrap:  textutil.WrapWord,
		})
		args.Node.Style.Width = core.Percent(100)
		scroll.Content.AddChild(args.Node)
		dlg.Body.AddChild(scroll.Node)
		approvalScroll = scroll
	}
	hint := widgets.NewText("approval.hint", widgets.TextOptions{
		Text:  s.trUI("Choose an action below. Enter allows once; Esc denies."),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(hint.Node)

	addDialogActionList(dlg.Body, "approval", s.trUI("Actions"), s.approvalActions(toolName, input, func(scope approvalScope) {
		s.resolveApproval(id, permission.Allow, scope)
	}, func() {
		s.resolveApproval(id, permission.Deny, approvalOnce)
	}), th)
	dlg.Footer.AddChild(widgets.NewText("approval.footer", widgets.TextOptions{
		Text:  s.trUI("esc deny · enter allow"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	}).Node)

	scrollKeys := scrollBoxKeyHandler(approvalScroll)
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if scrollKeys != nil && scrollKeys(ev) {
			return true
		}
		switch ev.Key {
		case core.KeyEsc:
			s.resolveApproval(id, permission.Deny, approvalOnce)
			return true
		case core.KeyEnter:
			s.resolveApproval(id, permission.Allow, approvalOnce)
			return true
		case core.KeyRune:
			switch ev.Rune {
			case 'y', 'Y':
				s.resolveApproval(id, permission.Allow, approvalOnce)
				return true
			case 'a', 'A':
				s.resolveApproval(id, permission.Allow, approvalToolAlways)
				return true
			case 'p', 'P':
				// The session-wide grant is not offered for a call on the policy's
				// dangerous floor (it would not apply to it anyway).
				if !s.approvalFloorBlocks(toolName, input) {
					s.resolveApproval(id, permission.Allow, approvalProjectAlways)
					return true
				}
			case 'n', 'N':
				s.resolveApproval(id, permission.Deny, approvalOnce)
				return true
			}
		}
		return false
	}

	st = &approvalState{id: id, toolName: toolName, input: input, decision: resp, dialog: dlg, scroll: approvalScroll, openedAt: time.Now()}
	s.approval = st
	// The approval is a pending inbox item (U2) until it is answered or
	// closed; the modal keeps the floor, so the item has no open action.
	s.inboxAddNow(InboxItem{
		ID: "approval:" + id, Kind: InboxApproval,
		Title:  fmt.Sprintf(s.trUI("Approval needed: %s"), toolName),
		Detail: compactOneLine(input, 200),
	})
	s.SetStatus(fmt.Sprintf(s.trUI("Waiting for approval: %s"), name))
	if s.opts.ApprovalBridge != nil {
		s.opts.ApprovalBridge.ApprovalRequested(id, toolName, input)
	}
	r := route.Route{Kind: route.Dialog, ID: "approval." + id}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

// approvalActions builds the approval dialog's action list. The session-wide
// "allow" is offered only for calls that are not on the policy's dangerous
// floor (ApprovalFloor): it would never apply to those, so offering it would
// promise a silence the shell does not deliver.
func (s *Shell) approvalActions(toolName, input string, allow func(approvalScope), deny func()) []dialogAction {
	th := s.theme
	success := core.Style{Fg: th.Bg, Bg: th.Success, Bold: true}
	successHover := core.Style{Fg: th.Bg, Bg: th.Success, Bold: true, Reverse: true}
	warn := core.Style{Fg: th.Bg, Bg: th.Warning, Bold: true}
	warnHover := core.Style{Fg: th.Bg, Bg: th.Warning, Bold: true, Reverse: true}
	danger := core.Style{Fg: th.Bg, Bg: th.Danger, Bold: true}
	dangerHover := core.Style{Fg: th.Bg, Bg: th.Danger, Bold: true, Reverse: true}
	actions := []dialogAction{
		{
			Label: s.trUI("Allow once [y]"),
			Desc:  s.trUI("Run this tool one time."),
			Style: success, Hover: successHover,
			OnClick: func() { allow(approvalOnce) },
		},
		{
			Label: s.trUI("Always allow [a]"),
			Desc:  s.trUI("Save a rule (command prefix for shell commands) in permission_rules.json."),
			Style: warn, Hover: warnHover,
			OnClick: func() { allow(approvalToolAlways) },
		},
	}
	if !s.approvalFloorBlocks(toolName, input) {
		actions = append(actions, dialogAction{
			Label: s.trUI("Allow for this session [p]"),
			Desc:  s.trUI("Remember this tool until the session ends (not saved)."),
			Style: warn, Hover: warnHover,
			OnClick: func() { allow(approvalProjectAlways) },
		})
	}
	return append(actions, dialogAction{
		Label: s.trUI("Deny [n]"),
		Desc:  s.trUI("Do not run this tool."),
		Style: danger, Hover: dangerHover,
		OnClick: deny,
	})
}

func (s *Shell) resolveApproval(id string, decision permission.Decision, scope approvalScope) {
	st := s.approval
	if st == nil || st.id != id || st.resolved {
		return
	}
	st.resolved = true
	s.approvalResolvedAt = time.Now()
	s.noteApprovalQueue()
	if decision == permission.Allow {
		switch scope {
		case approvalToolAlways:
			if allower, ok := s.backend.(ToolAllower); ok {
				st.rule = allower.AllowToolAlways(st.toolName, st.input)
			}
		case approvalProjectAlways:
			s.allowToolForProject(st.toolName)
		}
	}
	if s.opts.ApprovalBridge != nil {
		decisionText := decision.String()
		if scope == approvalToolAlways && decision == permission.Allow {
			decisionText = "always"
		}
		s.opts.ApprovalBridge.ApprovalResolved(id, st.toolName, decisionText)
	}
	select {
	case st.decision <- decision:
	default:
	}
	defer func() {
		switch decision {
		case permission.Allow:
			switch scope {
			case approvalToolAlways:
				s.toast(s.alwaysAllowToast(st.toolName, st.rule), s.theme.Success)
			case approvalProjectAlways:
				s.toast(fmt.Sprintf(s.trUI("Allowing %s for this session"), st.toolName), s.theme.Success)
			default:
				s.toast(fmt.Sprintf(s.trUI("Allowed %s"), st.toolName), s.theme.Success)
			}
		case permission.Deny:
			s.toast(fmt.Sprintf(s.trUI("Denied %s"), st.toolName), s.theme.Danger)
		default:
			s.toast(fmt.Sprintf(s.trUI("Approval %s"), decision.String()), s.theme.Warning)
		}
		if s.approval != nil {
			// A queued approval took the freed slot; its own status stands.
			return
		}
		if s.running {
			s.osc.working()
			s.SetStatus(s.trUI("Resuming run\u2026"))
		} else {
			s.SetStatus(s.trUI("Ready"))
		}
	}()
	if !s.nav.Pop() && st.dialog != nil {
		st.dialog.Close()
	}
	if s.approval != nil && s.approval.id == id {
		s.approval = nil
		s.inboxResolveNow("approval:" + id)
	}
	// Parallel tool call waiting behind this one: show it now.
	s.openNextApproval()
}

// ResolveApprovalByID answers a pending approval from a remote surface that
// carries the request id (mobile tunnel). It returns false when no matching
// approval is pending, so the caller can tell the user the request expired.
func (s *Shell) ResolveApprovalByID(id string, decision permission.Decision, always bool) bool {
	if s == nil || strings.TrimSpace(id) == "" {
		return false
	}
	return s.resolveApprovalExternal(id, decision, always)
}

// ResolveCurrentApproval answers the currently pending approval from a remote
// surface that only carries a reply token (IM). It returns false when nothing
// is pending so the caller can treat the text as a normal message.
func (s *Shell) ResolveCurrentApproval(decision permission.Decision, always bool) bool {
	if s == nil {
		return false
	}
	done := make(chan bool, 1)
	s.ui(func() {
		if s.approval == nil {
			done <- false
			return
		}
		scope := approvalOnce
		if always {
			scope = approvalToolAlways
		}
		s.resolveApproval(s.approval.id, decision, scope)
		done <- true
	})
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

// ApprovalTimeline reports whether an approval modal is open, when it opened
// and when the previous one was resolved. Remote bridges (IM) use it to drop
// reply-shaped messages that were sent before the current prompt appeared or
// right after the previous one expired, so a late "y" cannot approve the
// next request. Safe to call from any goroutine.
func (s *Shell) ApprovalTimeline() (open bool, openedAt, resolvedAt time.Time) {
	if s == nil {
		return false, time.Time{}, time.Time{}
	}
	type timeline struct {
		open, resolved bool
		openedAt       time.Time
		resolvedAt     time.Time
	}
	done := make(chan timeline, 1)
	s.ui(func() {
		tl := timeline{resolvedAt: s.approvalResolvedAt}
		if s.approval != nil && !s.approval.resolved {
			tl.open = true
			tl.openedAt = s.approval.openedAt
		}
		done <- tl
	})
	select {
	case tl := <-done:
		return tl.open, tl.openedAt, tl.resolvedAt
	case <-time.After(2 * time.Second):
		return false, time.Time{}, time.Time{}
	}
}

func (s *Shell) resolveApprovalExternal(id string, decision permission.Decision, always bool) bool {
	done := make(chan bool, 1)
	s.ui(func() {
		if s.approval == nil || s.approval.id != id || s.approval.resolved {
			done <- false
			return
		}
		scope := approvalOnce
		if always {
			scope = approvalToolAlways
		}
		s.resolveApproval(id, decision, scope)
		done <- true
	})
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

// alwaysAllowToast names the rule "Always allow" recorded: the command prefix
// pattern for shell commands, the tool otherwise. The two shapes are catalog
// keys (S3#57) so zh users read the toast in Chinese.
func (s *Shell) alwaysAllowToast(toolName, rule string) string {
	if rule == "" || rule == toolName {
		return fmt.Sprintf(s.trUI("Always allowing %s (saved)"), toolName)
	}
	return fmt.Sprintf(s.trUI("Always allowing %s (%s, saved)"), toolName, rule)
}
