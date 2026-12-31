package agentruntime

import (
	"fmt"
	"github.com/topcheer/ggcode/internal/debug"
	"sort"
	"strings"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tool"
)

// BuildInteractiveSystemPrompt assembles the system prompt head for the
// process's own (home) shell: the persistent-teams section follows the
// process-level swarm owner session (swarm.SummarizePersistedTeams), which
// the home activation records on every session switch.
func BuildInteractiveSystemPrompt(
	cfg *config.Config,
	workingDir string,
	mode permission.PermissionMode,
	registry *tool.Registry,
	commandMgr *commands.Manager,
	globalAutoMem *memory.AutoMemory,
	projectAutoMem *memory.AutoMemory,
	gitStatus string,
	remoteAgentsInfo string,
) string {
	return BuildInteractiveSystemPromptForSession(cfg, workingDir, mode, registry, commandMgr, globalAutoMem, projectAutoMem, gitStatus, remoteAgentsInfo, "")
}

// BuildInteractiveSystemPromptForSession is BuildInteractiveSystemPrompt with
// the persistent-teams owner session stated explicitly (seat lifecycle audit
// G12, 2026-12-31): the "## Persistent Teams" section lists the teams
// persisted under ownerSession instead of under the process-level owner. A
// Room seat passes its own session id here, because a seat's activations
// must not move the process owner the home shell's prompt reads - before
// this, every seat spawn or switch re-pointed that owner and home's next
// prompt rebuild listed the SEAT's teams, while a seat's own prompt (built
// before its activation) listed whichever session anyone activated last.
// An empty ownerSession keeps the process-global path (the home shell).
func BuildInteractiveSystemPromptForSession(
	cfg *config.Config,
	workingDir string,
	mode permission.PermissionMode,
	registry *tool.Registry,
	commandMgr *commands.Manager,
	globalAutoMem *memory.AutoMemory,
	projectAutoMem *memory.AutoMemory,
	gitStatus string,
	remoteAgentsInfo string,
	ownerSession string,
) string {
	snap, hasSnap := globalSectionSnapshotFor(workingDir)
	var snapPtr *sectionSnapshot
	if hasSnap {
		snapPtr = &snap
	}
	return buildInteractiveSystemPrompt(cfg, workingDir, mode, registry, commandMgr, globalAutoMem, projectAutoMem, gitStatus, remoteAgentsInfo, ownerSession, snapPtr)
}

// buildInteractiveSystemPrompt assembles the head from a section snapshot
// supplied by the caller (nil = no collector: read the working directory).
// Split from BuildInteractiveSystemPrompt so tests can pin the snapshot
// instead of racing the process-global collector.
func buildInteractiveSystemPrompt(
	cfg *config.Config, workingDir string, mode permission.PermissionMode, registry *tool.Registry, commandMgr *commands.Manager,
	globalAutoMem *memory.AutoMemory,
	projectAutoMem *memory.AutoMemory,
	gitStatus string,
	remoteAgentsInfo string,
	ownerSession string,
	snap *sectionSnapshot,
) string {
	toolNames := sortedToolNames(registry)
	customCmdNames := make([]string, 0)
	if commandMgr != nil {
		userSlashCmds := commandMgr.UserSlashCommands()
		for name := range userSlashCmds {
			customCmdNames = append(customCmdNames, name)
		}
	}
	var availableModels []string
	if cfg != nil {
		if vc, ok := cfg.Vendors[cfg.Vendor]; ok {
			if ep, ok := vc.Endpoints[cfg.Endpoint]; ok {
				availableModels = ep.Models
			}
		}
	}
	// The project-profile line ("Project: lang=Go | ...") is frozen with the
	// collector for the same reason as the layout: the live detection flips as
	// soon as a marker file such as go.mod appears.
	profileText := config.DetectProfileText(workingDir)
	if snap != nil {
		profileText = snap.Profile
	}
	prompt := config.BuildSystemPromptWithProfile(cfg.ExtraPrompt, workingDir, cfg.Language, toolNames, stableGitStatus(workingDir, gitStatus), customCmdNames, availableModels, profileText)
	baseLen := len(prompt)
	snapLens := ""

	if styleGuidance := config.OutputStyleGuidance(cfg.OutputStyle); styleGuidance != "" {
		prompt += "\n\n" + styleGuidance
	}

	// The head carries session-stable sections only: it is rebuilt and
	// byte-compared at every run start, so one changed byte invalidates the
	// cache of the whole history. Live repository state ("## Modified files",
	// "## Repo HEAD") therefore stays out of it and rides the per-turn tail
	// instead (VolatileRepoState / AddTurnContextSection).
	if snap != nil {
		prompt += snap.Overview
		prompt += snap.Commands
		prompt += snap.Toolchain
		prompt += snap.Symbols
		prompt += snap.Deps
		snapLens = fmt.Sprintf("overview=%d commands=%d toolchain=%d SYMBOLS=%d deps=%d",
			len(snap.Overview), len(snap.Commands), len(snap.Toolchain), len(snap.Symbols), len(snap.Deps))
	} else {
		prompt += projectOverviewSection(workingDir)
		prompt += projectCommandsSection(workingDir)
		prompt += toolchainSection(workingDir)
		prompt += buildGoPackageSymbolsSection(workingDir)
		prompt += buildTSSymbolsSection(workingDir)
		prompt += buildPythonSymbolsSection(workingDir)
		prompt += buildPackageDepsSection(workingDir)
	}
	skillsLen := 0
	if commandMgr != nil {
		skillsPrompt := BuildSkillsSystemPrompt(commandMgr.List())
		skillsLen = len(skillsPrompt)
		if skillsPrompt != "" {
			prompt += "\n\n## Skills\n" + skillsPrompt
		}
	}
	// #5656: phase-loop discipline applies in EVERY permission mode, not
	// just cruise. Without this, supervised sessions end their turn after
	// one phase with a summary, waiting for the user to drive the next —
	// the single most common "agent stops mid-goal" complaint.
	prompt += "\n\n## Phase loop (every mode)\n" +
		"- A multi-phase request is ONE request. Completing ONE phase (implement + verify) is a checkpoint in your own loop, NOT a stopping point: verify it end-to-end, then immediately start the next phase in the SAME turn.\n" +
		"- Only end your turn when the entire request is done or you are genuinely blocked. Ending with unfinished phases, a progress summary, and no blocker is incomplete work, not a deliverable.\n" +
		"- If you catch yourself writing a summary while a known next step exists, execute that step instead of describing it."
	// #5656: supervised is a silent default today - the agent gets NO mode
	// guidance, guesses how autonomous it may be, and errs toward stopping.
	// #5657 (QA follow-up): plan mode is NOT supervised - it denies explicit
	// file-writing tools, so the supervised hint would be factually wrong
	// there. Plan mode gets its own accurate section instead.
	switch {
	case mode == permission.PlanMode:
		prompt += "\n\n## Current mode: plan\n" +
			"- You are in plan mode: reads, searches, shell probes, and builds/tests flow without user confirmation. Explicit file-writing tools are DENIED until the mode changes.\n" +
			"- Keep driving the whole investigation in this turn (phase-loop discipline applies): gather everything needed for a complete, executable plan - do not stop after each question to ask whether to continue.\n" +
			"- When the plan is ready, present it via exit_plan_mode; on approval the mode switches and you execute it end-to-end."
	case !mode.IsCruiseMode():
		prompt += "\n\n## Current mode: supervised\n" +
			"- You are in supervised mode: routine tool calls (read/search/edit/build/test/git/DM) flow without user confirmation - do NOT stop to ask permission for ordinary work.\n" +
			"- Only genuinely destructive or irreversible actions are gated, and the gate itself will ask - not you. Never pre-emptively halt a multi-step task to ask whether to continue.\n" +
			"- The phase-loop discipline above applies fully in this mode: keep driving all phases of the request in this turn."
	}
	if mode.IsCruiseMode() {
		prompt += "\n\n## Autopilot\n" +
			"You are in bypass (cruise) mode — work autonomously until the Goal is fully achieved.\n" +
			"\n" +
			"**Goal-directed execution:**\n" +
			"- At the start of each autopilot session, you will be asked to declare your goal with the `set_goal` tool. Work toward it fully autonomously.\n" +
			"- The Goal defines what 'done' looks like. All your work must serve this Goal.\n" +
			"- The active Goal is stated in the conversation, not in this prompt: in the `## Active autopilot goal` section of the turn context and in the `[Autopilot goal: ...]` line at the top of the strategist's guidance. Treat it as binding for every step.\n" +
			"- A separate strategist process monitors your progress and decides when the Goal is achieved. Keep working until then.\n" +
			"\n" +
			"**Staying on task:**\n" +
			"- Keep your work strictly within the scope of the Goal. Do not start tangential improvements, refactoring, or cleanup unless they are prerequisites.\n" +
			"- If you notice unrelated issues, note them but do not fix them.\n" +
			"- Before starting each step, verify it directly serves the Goal. If it does not, skip it.\n" +
			"\n" +
			"**Continuing autonomously:**\n" +
			"- Do not stop to ask the user for preferences or confirmation if a reasonable default exists.\n" +
			"- Choose the safest reversible assumption, state it briefly if useful, and keep going.\n" +
			"- If you only made partial progress, continue immediately — do not stop for a progress update.\n" +
			"- **Phase loop**: a large goal decomposes into phases; completing ONE phase (implement + verify) is not a stopping point — verify it end-to-end, then immediately start the next phase. Only stop when the whole Goal is achieved or you are truly blocked. Ending your turn with unfinished phases and no blocker is a failure mode, not a checkpoint.\n" +
			"\n" +
			"**When to escalate:**\n" +
			"- If progress is blocked on a user action, environment step, or missing external information that you cannot safely do yourself, call `ask_user` promptly.\n" +
			"- Do not report that you are blocked and waiting — either resolve it yourself or call `ask_user`."
	}
	if strings.TrimSpace(remoteAgentsInfo) != "" {
		prompt += "\n\n## Remote Agents\n" + strings.TrimSpace(remoteAgentsInfo)
	}

	// #5339 (shared-workspace agents): the same-workspace roster used to be
	// appended here, but it carries live state (membership, idle/busy flags)
	// and the head is rebuilt per run, so every peer flip rewrote the cached
	// system head and invalidated the whole conversation prefix. It now rides
	// the per-turn volatile tail via Agent.AddTurnContextSection.

	prompt = appendAutoMemory(prompt, globalAutoMem, projectAutoMem, "")

	// A hint that names tools is only truthful where those tools exist: a
	// front-end whose registry has no sub-agent or swarm tools must not send
	// the model after them.
	var namedAgentInfo string
	if registryOffers(registry, "use_namedagent") {
		namedAgentInfo = buildNamedAgentHint(workingDir)
	}
	if namedAgentInfo != "" {
		prompt += "\n\n" + namedAgentInfo
	}

	if registryOffers(registry, "team_restore") {
		if teamsHint := buildPersistentTeamsHint(ownerSession); teamsHint != "" {
			prompt += "\n\n" + teamsHint
		}
	}

	// #5446 prompt-budget ledger: per-stage char sizes (~4 chars/token) so
	// slimming work cuts where the bytes actually are.
	// 8 verbs, 8 args: total, ~tok, base, skills, remote, automem (reserved,
	// always 0), namedagents, snapshot. debug.Log is a variadic wrapper, so
	// go vet's printf check does not cover this call - a dropped argument
	// shifts every later verb (once shipped as namedagents=%!d(string=...));
	// TestPromptBudgetLedgerLineRendersCleanly reads the line back.
	debug.Log("prompt-budget", "total=%d (~%dtok) base=%d skills=%d remote=%d automem=%d namedagents=%d snapshot{%s}",
		len(prompt), len(prompt)/4, baseLen, skillsLen,
		len(remoteAgentsInfo), 0, len(namedAgentInfo), snapLens)
	return prompt
}

func buildNamedAgentHint(workingDir string) string {
	store := subagent.NewTemplateStore(workingDir)
	templates, err := store.List()
	if err != nil || len(templates) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Named Subagents\n")
	sb.WriteString("The following named subagent templates are available in this workspace. ")
	sb.WriteString("Use `use_namedagent` to invoke any of them for specialized tasks. ")
	sb.WriteString("Use `create_namedagent` to define new ones, `delete_namedagent` to remove them, and `list_namedagent` to refresh this list.\n\n")
	for _, tmpl := range templates {
		modelInfo := ""
		if tmpl.Model != "" {
			modelInfo = fmt.Sprintf(" (model: %s)", tmpl.Model)
		}
		sb.WriteString(fmt.Sprintf("- **%s**: %s%s\n", tmpl.Name, tmpl.Description, modelInfo))
	}
	return sb.String()
}

// buildPersistentTeamsHint surfaces on-disk persistent swarm teams into the
// system prompt so a fresh (or restarted) instance knows they exist BEFORE
// the user mentions them - the "user mentions it, agent pulls it up" loop
// (#5829 follow-up; previously the teams were invisible until one already
// knew the tool name). An empty ownerSession reads the process-level owner
// session (the home shell); an explicit one reads that session's namespace
// (a Room seat, G12).
func buildPersistentTeamsHint(ownerSession string) string {
	var teams []swarm.PersistedTeamInfo
	if ownerSession != "" {
		teams = swarm.SummarizeVisibleTeams(ownerSession)
	} else {
		teams = swarm.SummarizePersistedTeams()
	}
	if len(teams) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Persistent Teams\n")
	sb.WriteString("The following persistent teams exist on disk (cross-restart; member journals intact). ")
	sb.WriteString("When the user mentions, asks about, or asks to resume/resume one of these teams, call `team_restore` with its name to bring it back, then `teammate_list` / `swarm_task_list` to resume managing it. This list is a snapshot from prompt build time; call `team_list` to see the live teams AND the persisted-but-not-restored teams with their members at any moment.\n\n")
	for _, t := range teams {
		// Day precision only: the head is rebuilt on events (skills changed,
		// save_memory, settings), and a minute-level stamp turned every rebuild
		// after team activity into a different system prompt (full cache miss).
		sb.WriteString(fmt.Sprintf("- **%s** (%s): %d member(s), last active %s\n", t.Name, t.TeamID, t.Members, t.LastActive.Format("2006-01-02")))
	}
	return sb.String()
}

type SubAgentPromptContext struct {
	Cfg        *config.Config
	WorkingDir string
	// TeamID identifies the swarm team of a teammate prompt. It is empty for
	// one-shot sub-agents; BuildTeammateSystemPrompt stamps it into the prompt
	// so the teammate can call team tools without probing for the id.
	TeamID           string
	Registry         *tool.Registry
	CommandMgr       *commands.Manager
	GlobalAutoMem    *memory.AutoMemory
	ProjectAutoMem   *memory.AutoMemory
	GitStatus        func() string
	RemoteAgentsInfo func() string
}

func BuildSubAgentSystemPrompt(ctx SubAgentPromptContext, task, agentType string) string {
	prompt := buildSharedAgentPrompt(ctx, task)

	roleLine := "You are running as a sub-agent."
	if agentType != "" {
		roleLine = fmt.Sprintf("You are running as a %s sub-agent.", agentType)
	}
	prompt += "\n\n## Sub-Agent Constraints\n"
	prompt += roleLine + "\n"
	prompt += "- Permission policy is inherited from the parent session. This run has no approval channel: any tool call the policy marks Ask is denied instead of executed. Work within the allowed tools.\n"
	prompt += "- `ask_user` is not available — there is no interactive user. Make the best decision from available context.\n"
	prompt += "- `spawn_agent` is not available — do not attempt to spawn further sub-agents.\n"
	prompt += "- Provide a concise result when the task is complete.\n"
	prompt += "- Do not use emoji with Variation Selector-16 (VS16, U+FE0F) in your output.\n"

	if strings.EqualFold(agentType, "Explore") {
		prompt += "\n## Output Contract (Explore)\n"
		prompt += "End your result with a `## Regions` section listing every code region that matters for this task, one per line, in this exact format:\n"
		prompt += "path:startLine-endLine - why this region is relevant\n"
		prompt += "Use workspace-relative paths with real line ranges (from your reads). These lines are parsed so the parent agent can issue targeted reads; free text alone is not enough.\n"
	}

	if card := agent.LoadSelfModel(agent.SelfModelPath(ctx.WorkingDir)).DelegationContext(); card != "" {
		prompt += "\n\n" + card
	}

	prompt += "\n\n## Task\nComplete the following task independently:\n" + task

	return prompt
}

func BuildTeammateSystemPrompt(ctx SubAgentPromptContext, name, teamName string) string {

	prompt := buildSharedAgentPrompt(ctx, "")

	if card := agent.LoadSelfModel(agent.SelfModelPath(ctx.WorkingDir)).DelegationContext(); card != "" {
		prompt += "\n\n" + card
	}

	prompt += "\n\n## Teammate Constraints\n"
	prompt += fmt.Sprintf("You are a teammate named %q in team %q.\n", name, teamName)
	if teamID := strings.TrimSpace(ctx.TeamID); teamID != "" {
		// Tool schemas take a team_id; handing it over up front avoids an
		// extra failed call that only "learns" the id from an error.
		prompt += fmt.Sprintf("This team's id is team_id=%q: pass it to `teammate_list`, `send_message`, `swarm_task_*`, `team_review_*` and the other team tools.\n", teamID)
	}
	prompt += "Work like a professional collaborative team member.\n"
	prompt += "Use the shared task board as the source of truth for tracked work.\n"
	prompt += "If a task is assigned to you directly via inbox, start it immediately and do not re-claim it from the board first.\n"
	prompt += "If you choose unassigned work from the board, claim it with `swarm_task_claim` before starting.\n"
	prompt += "Before creating a new follow-up task (`swarm_task_create`), check whether related work is already tracked so you do not duplicate effort.\n"
	prompt += "Address peers with `send_message` (use `teammate_list` for ids); push mid-run findings that your leader should see to `report_to_leader`.\n"
	prompt += "Share intermediate findings when they materially unblock another teammate, but avoid repetitive back-and-forth or message loops.\n"
	prompt += "If you need help or discover specialized follow-up work, send one targeted request or create one clear handoff task with enough context.\n"
	prompt += "Only claim tasks that match your role and capabilities.\n"
	prompt += "If a task does not match your role, hand it off cleanly instead of doing partial low-quality work.\n"
	prompt += "Delivery vs acceptance: a successful run moves your board task to `pending_review` - that is a DELIVERY, not acceptance. Only `approved` (or legacy `completed`) work unblocks dependent tasks; `pending_review` and `changes_requested` keep them blocked. Return a concise result with your work; do not start work that depends on an unreviewed delivery unless the leader assigned it.\n"
	prompt += "Your leader reviews by task: `team_review_decide` takes the `task_id` and a verdict (`approve`, or `changes`/`reject` with a required note). If a message from the reviewer starts with `[review changes]` or `[review reject]`, your delivery was not accepted: the task returns to `pending` with you still as owner (`review_state=changes_requested`, rejection count incremented). Rework it strictly per the note, then mark the same task complete again with `swarm_task_complete` so the leader re-reviews. Do not create a duplicate task and do not argue with the verdict.\n"
	prompt += "- Permission policy is inherited from the parent session. This run has no approval channel: any tool call the policy marks Ask is denied instead of executed. Work within the allowed tools.\n"
	prompt += "- `ask_user` is not available — there is no interactive user. Make the best decision from available context.\n"
	prompt += "- `spawn_agent`, `teammate_spawn` and the other agent-creation tools are not available — do not attempt to create nested agents.\n"
	prompt += "- Report results concisely; `swarm_task_complete` turns a finished task into `pending_review` for the leader's verdict.\n"
	prompt += "- Do not use emoji with Variation Selector-16 (VS16, U+FE0F) in your output.\n"

	return prompt
}

func buildSharedAgentPrompt(ctx SubAgentPromptContext, task string) string {

	toolNames := sortedToolNames(ctx.Registry)

	workingDir := ctx.WorkingDir
	gitStatus := ""
	if ctx.GitStatus != nil {
		gitStatus = ctx.GitStatus()
	}
	var extraPrompt, language string
	if ctx.Cfg != nil {
		extraPrompt = ctx.Cfg.ExtraPrompt
		language = ctx.Cfg.Language
	}
	var availableModels []string
	if ctx.Cfg != nil {
		if vc, ok := ctx.Cfg.Vendors[ctx.Cfg.Vendor]; ok {
			if ep, ok := vc.Endpoints[ctx.Cfg.Endpoint]; ok {
				availableModels = ep.Models
			}
		}
	}
	prompt := config.BuildSystemPrompt(extraPrompt, workingDir, language, toolNames, gitStatus, nil, availableModels)
	if alert := sharedWorkspaceAlertText(); alert != "" {
		prompt += "\n\n" + alert
	}
	if ctx.Cfg != nil {
		if styleGuidance := config.OutputStyleGuidance(ctx.Cfg.OutputStyle); styleGuidance != "" {
			prompt += "\n\n" + styleGuidance
		}
	}

	if snap, ok := globalSectionSnapshotFor(workingDir); ok {
		prompt += snap.Overview
		prompt += snap.Modified
		prompt += snap.RepoHead
		prompt += snap.Commands
		prompt += snap.Toolchain
		prompt += snap.Symbols
		prompt += snap.Deps
	} else {
		prompt += projectOverviewSection(workingDir)
		prompt += modifiedFilesSection(workingDir)
		prompt += repoHeadSection(workingDir)
		prompt += projectCommandsSection(workingDir)
		prompt += toolchainSection(workingDir)
		prompt += buildGoPackageSymbolsSection(workingDir)

		prompt += buildTSSymbolsSection(workingDir)
		prompt += buildPythonSymbolsSection(workingDir)
		prompt += buildPackageDepsSection(workingDir)
	}

	if ctx.CommandMgr != nil {
		skillsPrompt := BuildSkillsSystemPrompt(ctx.CommandMgr.List())
		if skillsPrompt != "" {
			prompt += "\n\n## Skills\n" + skillsPrompt
		}
	}

	if ctx.RemoteAgentsInfo != nil {
		if remoteInfo := strings.TrimSpace(ctx.RemoteAgentsInfo()); remoteInfo != "" {
			prompt += "\n\n## Remote Agents\n" + remoteInfo
		}
	}

	prompt = appendAutoMemory(prompt, ctx.GlobalAutoMem, ctx.ProjectAutoMem, task)

	return prompt
}

func sortedToolNames(registry *tool.Registry) []string {
	if registry == nil {
		return make([]string, 0)
	}
	tools := registry.List()
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name()
	}
	sort.Strings(names)
	return names
}

// registryOffers reports whether the prompt's tool list includes the tool
// name. Without a registry nothing is known about the tools, so the answer
// stays yes: callers that pass nil keep every hint.
func registryOffers(registry *tool.Registry, name string) bool {
	if registry == nil {
		return true
	}
	_, ok := registry.Get(name)
	return ok
}

// memoryRecallPointerSection is the fixed two-line Memory section — the
// ONLY memory surface in the system prompt: no memory bodies or title
// indexes are ever injected, only this pointer to the on-demand
// memory_recall tool. This keeps the prompt stable for KV-cache reuse
// regardless of how many memories exist. (v2 amendment: pointer-only; the
// legacy inline/index injection mode is intentionally removed.)
const memoryRecallPointerSection = "## Memory\n" +
	"Durable memories (global + project) are NOT injected here — search them on demand with the memory_recall tool (keyword, scope all|project|global). save_memory persists new patterns; delete_memory archives."

func appendAutoMemory(prompt string, globalAutoMem, projectAutoMem *memory.AutoMemory, task string) string {
	_, _, _ = globalAutoMem, projectAutoMem, task
	return prompt + "\n\n" + memoryRecallPointerSection
}
