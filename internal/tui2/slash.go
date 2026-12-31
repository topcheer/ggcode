package tui2

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/safego"
)

// handleSlashCommand executes local slash commands typed in the composer.
// It returns true when text was a slash command (known or unknown) so it is
// never forwarded to the model as a prompt.
func (s *Shell) handleSlashCommand(text string) bool {
	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return false
	}
	if s.opts.OnCommand != nil && s.opts.OnCommand(text) {
		return true
	}
	cmd := strings.ToLower(fields[0])
	arg := strings.TrimSpace(text[len(fields[0]):])
	switch cmd {
	case "/help", "/?", "/commands":
		s.openHelp(arg)
	case "/onboard":
		s.OpenOnboarding()
	case "/info", "/status":
		s.OpenSessionInfo()
	case "/toasts", "/toast-history":
		s.OpenToastHistory()
	case "/bookmark":
		s.bookmarkLatest(arg)
	case "/note":
		s.bookmarkLatest(arg)
	case "/bookmarks":
		s.OpenBookmarks()
	case "/themes":
		s.OpenThemePicker()
	case "/keys":
		s.OpenKeybindings()
	case "/workspaces", "/ws":
		s.OpenWorkspaces()
	case "/group":
		s.setSidebarGrouping(arg)
	case "/profiles":
		s.OpenProfiles()
	case "/usage":
		s.OpenUsage()
	case "/stats":
		s.OpenStats()
	case "/clear", "/reset":
		// Legacy /clear started a fresh session (context, agent state and
		// history); emptying only the view left the model with the whole
		// context behind an empty transcript (tui2-retirement audit S1#24,
		// S2#7). Ctrl+L is bound to NewSession for the same reason.
		s.NewSession()
	case "/new":
		s.NewSession()
	case "/quit", "/exit":
		s.Quit()
	case "/model", "/models", "/provider":
		// An argument switches (or filters) straight away; bare, the picker
		// opens (audit follow-up 4: the argument used to be dropped).
		s.handleModelSlash(cmd, arg)
	case "/connect", "/providers", "/endpoints":
		// /provider stays on the picker: the slash guide documents it as the
		// switch command for both the local TUI and IM, and the IM registry
		// keeps it as a remote switch.
		s.OpenConnect()
	case "/pc", "/privateclaw":
		// PrivateClaw relay sessions (A9): list / create / invite / renew /
		// close / bind over the existing adapter client.
		s.OpenPC()
	case "/find":
		s.OpenFind()
	case "/history":
		s.OpenHistory()
	case "/copy":
		s.copyLastResponse()
	case "/retry":
		s.retryLastPrompt()
	case "/regen", "/regenerate":
		s.regenerateLast()
	case "/allow":
		s.handleAllowSlash(arg)
	case "/edit":
		s.editLastPrompt()
	case "/export":
		s.copyTranscriptMarkdown()
	case "/sidebar":
		s.ToggleSidebar()
	case "/expand":
		s.ToggleLastExpandable()
	case "/delete":
		s.OpenDeleteSession()
	case "/pin":
		s.SetSessionPinned(true)
	case "/unpin":
		s.SetSessionPinned(false)
	case "/compact":
		s.compactContext()
	case "/agents", "/subagents", "/swarm", "/teammates":
		s.OpenAgents()
	case "/mcp":
		if !s.handleMCPAnswerSlash(arg) {
			s.OpenMCP()
		}
	case "/lsp":
		s.OpenLSP()
	case "/im":
		s.OpenIM()
	case "/qq":
		s.OpenIMFiltered("qq")
	case "/telegram", "/tg":
		s.OpenIMFiltered("telegram")
	case "/discord":
		s.OpenIMFiltered("discord")
	case "/feishu", "/lark":
		s.OpenIMFiltered("feishu")
	case "/slack":
		s.OpenIMFiltered("slack")
	case "/dingtalk", "/ding":
		s.OpenIMFiltered("dingtalk")
	case "/wechat":
		s.OpenIMFiltered("wechat")
	case "/wecom":
		s.OpenIMFiltered("wecom")
	case "/matrix":
		s.OpenIMFiltered("matrix")
	case "/mattermost", "/mm":
		s.OpenIMFiltered("mattermost")
	case "/signal":
		s.OpenIMFiltered("signal")
	case "/irc":
		s.OpenIMFiltered("irc")
	case "/nostr":
		s.OpenIMFiltered("nostr")
	case "/twitch":
		s.OpenIMFiltered("twitch")
	case "/whatsapp", "/wa":
		s.OpenIMFiltered("whatsapp")
	case "/skills":
		if !s.handleSkillsSlash(arg) {
			s.OpenSkills()
		}
	case "/init":
		s.handleInitSlash()
	case "/export-trace":
		s.handleExportTraceSlash(arg)
	case "/bug":
		s.handleBugSlash()
	case "/commit":
		s.handleCommitSlash(arg)
	case "/chat":
		s.OpenLanChat()
	case "/guidance":
		s.handleGuidanceSlash(arg)
	case "/forecast":
		s.handleForecastSlash(arg)
	case "/lang":
		s.handleLanguageSlash(arg)
	case "/style":
		s.handleStyleSlash(arg)
	case "/nick":
		s.handleNickSlash(arg)
	case "/review":
		s.handleReviewSlash()
	case "/reflect":
		s.handleReflectSlash()
	case "/skill":
		s.handleSkillSlash(arg)
	case "/continue-task":
		s.handleContinueTaskSlash()
	case "/image":
		s.handleImageSlash(arg)
	case "/notify":
		s.handleNotifySlash(arg)
	case "/tmux":
		s.handleTmuxSlash(arg)
	case "/impersonate":
		s.OpenImpersonate()
	case "/stream":
		s.OpenStream()
	case "/tools":
		s.OpenTools()
	case "/files":
		s.OpenFiles()
	case "/sessions", "/resume":
		// /resume <arg> switches straight to the one session an id prefix or
		// a title match names (several: the picker, pre-filtered); /sessions and
		// a bare /resume open the picker (audit finding: the argument used to
		// be dropped).
		if cmd == "/resume" {
			s.handleResumeSlash(arg)
		} else {
			s.OpenSessions()
		}
	case "/search":
		s.OpenSessionSearch(arg)
	case "/config":
		s.OpenConfig()
	case "/branch", "/fork":
		s.branchSession(false, arg)
	case "/rewind":
		s.branchSession(true, arg)
	case "/branches":
		s.OpenBranches()
	case "/branch-switch":
		s.switchBranchByID(strings.TrimSpace(arg))
	case "/tag":
		s.applySessionTags(strings.Fields(arg), nil)
	case "/untag":
		s.applySessionTags(nil, strings.Fields(arg))
	case "/tags":
		s.showSessionTags()
	case "/goal":
		s.handleGoalSlash(arg)
	case "/share", "/tunnel", "/unshare", "/webui", "/restart", "/update":
		s.handleLifecycleSlash(cmd, arg)
	case "/et":
		s.handleETunnelSlash(arg)
	case "/evidence":
		s.runDiagnostic("evidence", arg)
	case "/why":
		s.runDiagnostic("why", arg)
	case "/refusals":
		s.runDiagnostic("refusals", arg)
	case "/traj":
		s.runDiagnostic("traj", arg)
	case "/export-training":
		s.runDiagnostic("export-training", arg)
	case "/runreport":
		s.runDiagnostic("runreport", arg)
	case "/cost":
		s.runDiagnostic("cost", arg)
	case "/lanchat":
		if a := strings.TrimSpace(arg); a == "approvals" || a == "approval" {
			s.OpenLANChatApprovals()
			return true
		}
		s.runDiagnostic("lanchat", arg)
	case "/inbox", "/pending":
		s.OpenInbox()
	case "/theme":
		s.applyTheme(arg)
	case "/inspector", "/panels":
		s.OpenInspector()
	case "/instructions", "/context", "/rules":
		s.OpenInstructions()
	case "/memory":
		if !s.handleMemorySlash(arg) {
			s.OpenInstructions()
		}
	case "/diff":
		s.OpenGitDiff()
	case "/checkpoints":
		s.OpenCheckpoints()
	case "/undo":
		s.undoLastCheckpoint()
	case "/undo-run":
		s.undoCheckpointRun()
	case "/redo":
		s.redoCheckpoint()
	case "/debug":
		s.handleDebugSlash(arg)
	case "/mem", "/memstat":
		s.handleMemSlash(arg)
	case "/tasks", "/todo":
		s.OpenTasks()
	case "/cron":
		s.OpenCron()
	case "/plugins":
		s.OpenPlugins()
	case "/hooks":
		if !s.handleHooksSlash(arg) {
			s.OpenHooks()
		}
	case "/stop", "/cancel":
		if s.running {
			s.CancelRun()
			s.SetStatus("Cancelling\u2026")
		} else {
			s.toast("Nothing is running", s.theme.Muted)
		}
	case "/rename", "/title":
		s.handleRenameSlash(cmd, arg)
	case "/mode":
		s.handleModeSlash(arg)
	case "/effort":
		s.handleEffortSlash(arg)
	default:
		// Project commands from .ggcode/commands/*.md (F1): dispatch before
		// the unknown-command reply; a catalog that does not know the name
		// lets it fall through.
		if s.dispatchCustomCommand(fields[0], arg) {
			return true
		}
		text := fmt.Sprintf(s.trUI("Unknown command %s. Type /help or press Ctrl+P for commands."), fields[0])
		if hint := suggestSlashCommand(cmd); hint != "" {
			text = fmt.Sprintf(s.trUI("Unknown command %s. Did you mean %s? Type /help or press Ctrl+P for commands."), fields[0], hint)
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true)
		s.SetStatus("Unknown command")
	}
	return true
}

// suggestSlashCommand names the accepted command closest to a mistyped one:
// the first match within two edits (case-insensitive, leading slash and any
// typed arguments ignored), or "" when nothing is that close. A three-letter
// name only earns a one-edit match and a shorter one none - two edits of a
// tiny word land on almost any command.
func suggestSlashCommand(cmd string) string {
	// Only the command word matters; anything typed after it is ignored.
	words := strings.Fields(strings.TrimSpace(cmd))
	if len(words) == 0 {
		return ""
	}
	typed := strings.ToLower(strings.TrimPrefix(words[0], "/"))
	if len(typed) < 3 {
		return ""
	}
	maxDist := 2
	if len(typed) < 4 {
		maxDist = 1
	}
	best, bestDist := "", maxDist+1
	for _, name := range knownSlashCommandNames() {
		if d := editDistance(typed, strings.TrimPrefix(name, "/")); d < bestDist {
			best, bestDist = name, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between a and b (lower-case
// inputs), capped at max+1 so a far candidate is cheap to reject.
func editDistance(a, b string) int {
	if a == b {
		return 0
	}
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func (s *Shell) handleRenameSlash(cmd, arg string) {
	if cmd == "/title" && arg == "" {
		title := strings.TrimSpace(s.activeSession().Title)
		if title == "" {
			title = "(untitled)"
		}
		s.appendEntry(&Entry{
			Kind: EntrySystem,
			Text: fmt.Sprintf("Current session title: %s\nUsage: /title <new title>", title),
		}, true)
		s.SetStatus("Session title: " + title)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if arg == "" {
		s.OpenRenameSession()
		return
	}
	s.applySessionRename(s.activeSession().ID, arg)
}

func (s *Shell) handleModeSlash(arg string) {
	if arg == "" {
		mode := strings.ToUpper(strings.TrimSpace(s.info().Mode))
		if mode == "" {
			mode = "DEFAULT"
		}
		s.appendEntry(&Entry{
			Kind: EntrySystem,
			Text: fmt.Sprintf("Permission mode: %s\nUsage: /mode supervised | bypass (Shift+Tab cycles)", mode),
		}, true)
		s.SetStatus("Permission mode: " + mode)
		return
	}
	setter, ok := s.backend.(PermissionModeSetter)
	if !ok {
		s.toast("Permission mode is not switchable in this session", s.theme.Warning)
		return
	}
	mode, err := setter.SetPermissionMode(arg)
	if err != nil {
		s.toast(err.Error(), s.theme.Danger)
		s.SetStatus("Mode: " + err.Error())
		return
	}
	s.updateInfo()
	label := strings.ToUpper(strings.TrimSpace(mode))
	s.toast("Permission mode: "+label, s.theme.Success)
	s.SetStatus("Permission mode: " + label)
}

func (s *Shell) handleEffortSlash(arg string) {
	if arg == "" {
		s.cycleReasoningEffort()
		return
	}
	setter, ok := s.backend.(ReasoningEffortSetter)
	if !ok {
		s.toast("Reasoning effort is not supported in this session", s.theme.Warning)
		return
	}
	effort, ok := setter.SetReasoningEffort(arg)
	if !ok {
		msg := fmt.Sprintf("Invalid or unsupported reasoning effort %q (use auto, minimal, low, medium, high)", arg)
		s.appendEntry(&Entry{Kind: EntryError, Text: msg}, true)
		s.toast(msg, s.theme.Danger)
		s.SetStatus("Invalid reasoning effort")
		return
	}
	label := strings.ToLower(strings.TrimSpace(effort))
	if label == "" {
		label = "auto (adaptive)"
	}
	s.toast("Reasoning effort: "+label, s.theme.Cyan)
	s.ProjectSystemLine("Reasoning effort: " + label)
	s.SetStatus("Reasoning effort: " + label)
}

// lastUserPromptFromMessages returns the newest non-empty user prompt in a
// loaded transcript, so /edit and /retry work right after switching sessions.
func lastUserPromptFromMessages(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(msgs[i].Role), "user") {
			if text := strings.TrimSpace(msgs[i].Text); text != "" {
				return text
			}
		}
	}
	return ""
}

// retryLastPrompt resends the most recent user prompt (legacy /retry).
func (s *Shell) retryLastPrompt() {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	prompt := strings.TrimSpace(s.lastPrompt)
	if prompt == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Nothing to retry yet."}, true)
		s.SetStatus("Nothing to retry")
		return
	}
	s.Submit(prompt)
}

// editLastPrompt loads the last user prompt into the composer for editing.
func (s *Shell) editLastPrompt() {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	prompt := strings.TrimSpace(s.lastPrompt)
	if prompt == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Nothing to edit yet."}, true)
		s.SetStatus("Nothing to edit")
		return
	}
	if s.composer != nil {
		s.composer.SetValue(prompt)
		s.composer.Node.MarkDirty()
		s.onComposerChange(prompt)
	}
	s.app.Focus(s.composer.Node)
	s.SetStatus("Editing last prompt \u00b7 enter to send")
}

// compactContext summarizes older messages asynchronously and reports the
// token savings in a system row.
func (s *Shell) compactContext() {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		s.toast("Already compacting context", s.theme.Warning)
		return
	}
	compactor, ok := s.backend.(ContextCompactor)
	if !ok {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Context compaction is unavailable in this session."}, true)
		s.SetStatus("Compaction unavailable")
		return
	}
	s.compacting = true
	s.SetStatus("Compacting context\u2026")
	s.startSpinner()
	// safego.Go only adds panic recovery; compaction still runs off the UI
	// thread and every Shell mutation below still goes through s.ui.
	safego.Go("tui2-context-compact", func() {
		defer func() {
			if r := recover(); r != nil {
				// Leave no "compacting" state behind when the compactor panics:
				// otherwise every later submit is refused with "Compacting
				// context · please wait" until the shell restarts. Re-panic so
				// safego still reports it.
				s.ui(func() {
					if !s.compacting {
						return
					}
					s.compacting = false
					if !s.running {
						s.stopSpinner()
					}
					s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf("Compact failed: %v", r), Done: true}, true)
					s.SetStatus("Compact failed")
					s.toast("Compact failed", s.theme.Danger)
					s.startNextQueued()
				})
				panic(r)
			}
		}()
		before, after, err := compactor.CompactContext(context.Background())
		s.ui(func() {
			if !s.compacting {
				return
			}
			s.compacting = false
			if !s.running {
				s.stopSpinner()
			}
			// Prompts queued while compacting (cron, busy IM messages) start now.
			defer s.startNextQueued()
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Compact failed: " + err.Error()}, true)
				s.SetStatus("Compact failed")
				s.toast("Compact failed", s.theme.Danger)
				return
			}
			if after >= before {
				s.appendEntry(&Entry{
					Kind: EntrySystem,
					Text: fmt.Sprintf("Context already compact (%s tokens) \u2014 nothing to summarize", compactTokens(before)),
				}, true)
				s.updateInfo()
				s.SetStatus("Nothing to compact")
				s.toast("Nothing to compact", s.theme.Muted)
				return
			}
			saved := before - after
			s.appendEntry(&Entry{
				Kind: EntrySystem,
				Text: fmt.Sprintf("Context compacted: %s \u2192 %s tokens (saved %s)",
					compactTokens(before), compactTokens(after), compactTokens(saved)),
			}, true)
			s.updateInfo()
			s.SetStatus("Context compacted \u00b7 saved " + compactTokens(saved) + " tokens")
			s.toast("Context compacted", s.theme.Success)
		})
	})
}

func (s *Shell) handleAllowSlash(arg string) {
	toolName := strings.TrimSpace(arg)
	if toolName == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Usage: /allow <tool>\nExample: /allow bash"}, true)
		s.SetStatus("Allow tool: missing tool name")
		return
	}
	allower, ok := s.backend.(ToolAllower)
	if !ok {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Tool allow overrides are not available in this session."}, true)
		s.SetStatus("Allow tool unavailable")
		return
	}
	rule := allower.AllowToolAlways(toolName, "")
	if rule == "" {
		rule = toolName
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Always allowing tool: " + rule + " (saved to permission_rules.json)"}, true)
	s.SetStatus("Always allowing tool: " + rule)
	s.toast(s.alwaysAllowToast(toolName, rule), s.theme.Success)
}

func (s *Shell) handleInitSlash() {
	// Slash commands are dispatched before Submit's running check, so the
	// guard lives here like in /retry, /regen, /branch: a second startTurnAs
	// would overwrite s.cancel and activeTurn, and the first turn's finish
	// would be dropped by finishTurn's turn guard.
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	if s.opts.OnInitProject == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Project initialization is not available in this session."}, true)
		s.SetStatus("Init unavailable")
		return
	}
	s.SetStatus("Initializing project memory")
	prompt, err := s.opts.OnInitProject()
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Init failed: " + err.Error()}, true)
		s.SetStatus("Init failed")
		s.toast("Init failed", s.theme.Danger)
		return
	}
	if s.backend == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Project initialization requires an agent backend."}, true)
		s.SetStatus("Init unavailable")
		return
	}
	// The prompt is built-in, not the user's own words: show "/init" in the
	// transcript and keep the generated prompt out of the refusal ledger.
	s.appendEntry(&Entry{Kind: EntryUser, Text: "/init"}, true)
	if inhibitor, ok := s.backend.(RefusalInhibitor); ok {
		inhibitor.InhibitNextRefusalRuleWrite()
	}
	s.startTurn(prompt, nil)
}

func (s *Shell) handleExportTraceSlash(arg string) {
	if s.opts.OnExportTrace == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Trace export is not available in this session."}, true)
		return
	}
	otel := false
	fields := strings.Fields(arg)
	if len(fields) > 0 && (fields[0] == "--otel" || fields[0] == "--otlp") {
		otel = true
		fields = fields[1:]
	}
	id := strings.TrimSpace(strings.Join(fields, " "))
	result, err := s.opts.OnExportTrace(id, otel)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Trace export failed: " + err.Error()}, true)
		s.SetStatus("Trace export failed")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
	s.SetStatus("Trace exported")
}

func (s *Shell) handleBugSlash() {
	if s.opts.OnBugReport == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Bug report is not available in this session."}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.opts.OnBugReport()}, true)
	s.SetStatus("Bug report")
}

func (s *Shell) handleCommitSlash(arg string) {
	if s.opts.OnCommitPrompt == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Commit workflow is not available in this session."}, true)
		return
	}
	amend := false
	custom := strings.Builder{}
	for _, field := range strings.Fields(arg) {
		if field == "--amend" {
			amend = true
			continue
		}
		custom.WriteString(field)
		custom.WriteByte(' ')
	}
	prompt, err := s.opts.OnCommitPrompt(amend, strings.TrimSpace(custom.String()))
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Commit preparation failed: " + err.Error()}, true)
		s.SetStatus("Commit preparation failed")
		return
	}
	s.Submit(prompt)
}

func (s *Shell) handleGuidanceSlash(arg string) {
	if s.opts.OnGuidance == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Guidance stats are not available in this session."}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.opts.OnGuidance(arg)}, true)
	s.SetStatus("Guidance stats")
}

func (s *Shell) handleForecastSlash(arg string) {
	if s.opts.OnForecast == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Forecast is not available in this session."}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.opts.OnForecast(arg)}, true)
	s.SetStatus("Forecast")
}

// handleLanguageSlash applies /lang <code>. Every code with a shipped catalog
// (and the aliases CanonicalLanguage accepts) switches live; anything else
// gets the usage line. The persisted value is the canonical code.
func (s *Shell) handleLanguageSlash(arg string) {
	lang := strings.ToLower(strings.TrimSpace(arg))
	if lang == "" {
		s.OpenSettingsForm()
		return
	}
	canon, ok := CanonicalLanguage(lang)
	if !ok {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trUI("Usage: /lang en|zh|zh-TW|ja|ko|es|fr|de|ru|pt|vi")}, true)
		return
	}
	if s.opts.OnLanguageChange == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trUI("Language switching is not available in this session.")}, true)
		return
	}
	s.SetLanguage(canon)
	if err := s.opts.OnLanguageChange(canon); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("Language change failed: %s"), err.Error())}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: languageSwitchedMessage(canon)}, true)
	s.SetStatus(fmt.Sprintf(s.trUI("Language: %s"), canon))
}

func (s *Shell) handleStyleSlash(arg string) {
	style := strings.ToLower(strings.TrimSpace(arg))
	if style == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Output styles: default | concise | detailed | socratic\nUsage: /style <name>"}, true)
		return
	}
	if s.opts.OnStyleChange == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Output style switching is not available in this session."}, true)
		return
	}
	if err := s.opts.OnStyleChange(style); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Style change failed: " + err.Error()}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Output style: " + style}, true)
	s.SetStatus("Output style: " + style)
}

func (s *Shell) handleNickSlash(arg string) {
	if s.opts.OnNickChange == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "LAN chat is not available (A2A not enabled)"}, true)
		return
	}
	text, err := s.opts.OnNickChange(arg)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Nickname change failed: " + err.Error()}, true)
		return
	}
	if text != "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true)
		s.SetStatus("LAN chat identity")
	}
}

func (s *Shell) handleReviewSlash() {
	if s.opts.OnReviewPrompt == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Code review workflow is not available in this session."}, true)
		return
	}
	prompt, err := s.opts.OnReviewPrompt()
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Review preparation failed: " + err.Error()}, true)
		return
	}
	s.Submit(prompt)
}

func (s *Shell) handleReflectSlash() {
	if s.opts.OnReflect == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Reflection is not available in this session."}, true)
		return
	}
	text, err := s.opts.OnReflect()
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Reflection failed: " + err.Error()}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true)
	s.SetStatus("Reflection")
}

func (s *Shell) handleSkillSlash(arg string) {
	name := strings.TrimSpace(arg)
	if name == "" {
		s.OpenSkills()
		return
	}
	if parts := strings.Fields(name); parts[0] == "suggest" || parts[0] == "suggestions" || parts[0] == "accept" {
		s.handleSkillSuggestionCommand(parts)
		return
	}
	cat, ok := s.backend.(SkillCatalog)
	if !ok {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Skill catalog is not available in this session."}, true)
		return
	}
	for _, skill := range cat.Skills() {
		if strings.EqualFold(skill.Name, name) {
			s.composer.SetValue(fmt.Sprintf("Use the %q skill: ", skill.Name))
			s.app.Focus(s.composer.Node)
			s.SetStatus("Skill prompt inserted: " + skill.Name)
			return
		}
	}
	s.appendEntry(&Entry{Kind: EntryError, Text: "Unknown skill: " + name}, true)
}

func (s *Shell) handleContinueTaskSlash() {
	if s.opts.TaskProvider == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Task board is not available in this session."}, true)
		return
	}
	var task *TaskInfo
	for i := range s.opts.TaskProvider() {
		t := s.opts.TaskProvider()[i]
		if t.Status == "in_progress" || t.Status == "pending" {
			task = &t
			break
		}
	}
	if task == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "No in-progress task to continue."}, true)
		return
	}
	s.Submit(fmt.Sprintf("Continue task %q: %s", task.Subject, task.Description))
}

func (s *Shell) handleNotifySlash(arg string) {
	if s.opts.OnNotifyChange == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Notification settings are not available in this session."}, true)
		return
	}
	result, err := s.opts.OnNotifyChange(arg)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Notification update failed: " + err.Error()}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
	s.SetStatus("Notifications")
}

func (s *Shell) handleTmuxSlash(arg string) {
	if s.opts.OnTmuxCommand == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "tmux integration is not available in this session."}, true)
		return
	}
	result, err := s.opts.OnTmuxCommand(arg)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "tmux command failed: " + err.Error()}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
	s.SetStatus("tmux")
}
