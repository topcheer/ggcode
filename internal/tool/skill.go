package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/util"
)

type SkillLookup interface {
	Get(name string) (*commands.Command, bool)
}

type SkillNameLister interface {
	SkillNames() []string
}

type skillUsageRecorder interface {
	RecordUsage(name string)
}

type SkillExecutionMode string

const (
	SkillExecutionModeInline SkillExecutionMode = "inline"
	SkillExecutionModeFork   SkillExecutionMode = "fork"
	SkillExecutionModeMCP    SkillExecutionMode = "mcp"
)

type SkillExecutionEvent struct {
	Name   string
	Ref    string
	Scope  string
	Mode   SkillExecutionMode
	Result Result
	Err    error
}

type SkillTool struct {
	Skills              SkillLookup
	NameLister          SkillNameLister
	Runtime             MCPRuntime
	Provider            provider.Provider
	Tools               *Registry
	AgentFactory        subagent.AgentFactory
	WorkingDir          string
	OnUsage             func(provider.TokenUsage)
	OnMetric            func(metrics.MetricEvent)
	OnSkillUsed         func(ref string)
	OnSkillCompleted    func(event SkillExecutionEvent)
	SystemPromptBuilder func(task, agentType string) string
}

func (t SkillTool) Name() string { return "skill" }

func (t SkillTool) Description() string {
	return "Load a reusable skill workflow or prompt, or search available skills by keyword. Use this when a listed skill clearly matches the user's task, then continue using the returned guidance. To discover skills by keyword, prefix with '?' (e.g. skill: '?deploy'). To export a skill as a portable .ggskill bundle, use '#export:<name>'. To import a .ggskill bundle from a path or URL, use '#import:<path-or-url>'. Do not use for built-in CLI commands like /help or /clear."
}

func (t SkillTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"skill": {
			"type": "string",
			"description": "Skill name to load, '?' to search by keyword, '#export:<name>' to bundle a skill into a .ggskill file, or '#import:<path-or-url>' to extract a .ggskill bundle. Must match a listed reusable skill; do not pass built-in CLI/slash commands."
		},
		"args": {
			"type": "string",
			"description": "Optional user arguments passed to the skill"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"skill",
		"description"
	]
}`)
}

func (t SkillTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Skill string `json:"skill"`
		Args  string `json:"args"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if t.Skills == nil {
		return Result{IsError: true, Content: "skill system is unavailable"}, nil
	}

	if strings.HasPrefix(args.Skill, "?") {
		query := strings.TrimSpace(strings.TrimPrefix(args.Skill, "?"))
		return t.searchSkills(query), nil
	}

	if rest, ok := strings.CutPrefix(args.Skill, "#export:"); ok {
		return t.handleExportSkill(rest, strings.TrimSpace(args.Args)), nil
	}

	if rest, ok := strings.CutPrefix(args.Skill, "#import:"); ok {
		return t.handleImportSkill(rest, strings.TrimSpace(args.Args)), nil
	}
	cmd, errResult, resolved := t.resolveSkill(ctx, args.Skill, args.Args)
	if !resolved {
		return errResult, nil
	}
	// A fork-mode skill spawns a private sub-agent manager outside the host's
	// child factory, which would bypass the inherited policy and the child
	// tool boundary. Sub-agents and teammates may still load the same skill
	// inline; only the fork execution shape is unavailable to them.
	if strings.EqualFold(strings.TrimSpace(cmd.Context), "fork") && isChildActorContext(ctx) {
		return Result{IsError: true, Content: fmt.Sprintf(
			"skill %q uses fork execution, which is not available to sub-agents or teammates: a forked skill would spawn a private agent outside the child permission/tool boundary. Load the skill inline, or fork it from the parent session.",
			cmd.Name,
		)}, nil
	}
	if recorder, ok := t.Skills.(skillUsageRecorder); ok {
		recorder.RecordUsage(cmd.Name)
	}
	ref := skillRefForCommand(cmd)
	if t.OnSkillUsed != nil {
		t.OnSkillUsed(ref)
	}
	if cmd.LoadedFrom == commands.LoadedFromMCP {

		if t.Runtime == nil {
			msg := "MCP runtime unavailable: this skill was loaded from an MCP server whose runtime is not available in the current session. Reconnect the MCP server or use a local skill."
			t.notifySkillCompleted(cmd, SkillExecutionModeMCP, Result{IsError: true, Content: msg}, nil)
			return Result{IsError: true, Content: "skill '" + cmd.Name + "' requires the MCP runtime, which is unavailable"}, nil
		}
		result, _ := t.executeMCPPromptSkill(ctx, cmd.Name, strings.TrimSpace(args.Args))
		t.notifySkillCompleted(cmd, SkillExecutionModeMCP, result, nil)
		return result, nil
	}
	if strings.EqualFold(strings.TrimSpace(cmd.Context), "fork") {
		result, err := t.executeForkedSkill(ctx, cmd, strings.TrimSpace(args.Args))
		t.notifySkillCompleted(cmd, SkillExecutionModeFork, result, err)
		return result, err
	}
	workDir, _ := os.Getwd()
	content := cmd.Expand(map[string]string{
		"DIR":  workDir,
		"ARGS": strings.TrimSpace(args.Args),
	})
	content = strings.TrimSpace(content)

	if depHint := closureDependencyHint(cmd, t.Skills); depHint != "" {
		content = depHint + "\n\n" + content
	}

	if contractHint := buildContractHint(cmd); contractHint != "" {
		content = contractHint + "\n\n" + content
	}

	loadMsg := fmt.Sprintf("Skill %q loaded.", cmd.Name)
	if v := strings.TrimSpace(cmd.Version); v != "" {
		loadMsg = fmt.Sprintf("Skill %q (v%s) loaded.", cmd.Name, v)
	}
	result := Result{
		Content: fmt.Sprintf("%s Follow the instructions below to complete the task.", loadMsg),
		FollowUpMessages: []provider.Message{
			{
				Role: "user",
				Content: []provider.ContentBlock{
					{Type: "text", Text: wrapSkillSource(cmd.Name, cmd.Version, content)},
				},
			},
		},
	}
	t.notifySkillCompleted(cmd, SkillExecutionModeInline, result, nil)
	return result, nil
}

const skillSourceTag = "skill-source"

var skillSourceCloseRe = regexp.MustCompile(`(?i)<\s*/\s*skill-source\s*>`)

func wrapSkillSource(name, version, content string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "unknown"
	}
	attrs := fmt.Sprintf(" name=%q", name)
	if v := strings.TrimSpace(version); v != "" {
		attrs += fmt.Sprintf(" version=%q", v)
	}
	return fmt.Sprintf("<%s%s>\n%s\n</%s>", skillSourceTag, attrs, skillSourceCloseRe.ReplaceAllString(content, "<\u200b/skill-source>"), skillSourceTag)
}

func (t SkillTool) resolveSkill(ctx context.Context, name, rawArgs string) (*commands.Command, Result, bool) {
	cmd, ok := t.Skills.Get(name)
	if !ok {
		if strings.TrimSpace(name) != "" && t.Runtime != nil {
			if result, handled := t.executeMCPPromptSkill(ctx, strings.TrimSpace(name), strings.TrimSpace(rawArgs)); handled {
				return nil, result, false
			}
		}
		return nil, Result{IsError: true, Content: t.skillNotFoundMsg(name)}, false
	}
	if !cmd.Enabled {
		return nil, Result{IsError: true, Content: fmt.Sprintf("skill %q is disabled", cmd.Name)}, false
	}
	if cmd.DisableModelInvocation {
		return nil, Result{IsError: true, Content: fmt.Sprintf("skill %q is only available for direct user invocation", cmd.Name)}, false
	}

	if missing := checkRequiredTools(cmd.RequiresTools); len(missing) > 0 {
		return nil, Result{IsError: true, Content: fmt.Sprintf(
			"skill %q requires the following tools to be installed and on PATH: %s. Install them before invoking this skill.",
			cmd.Name, strings.Join(missing, ", "))}, false
	}
	return cmd, Result{}, true
}

// newForkSkillSubagentManager builds the private sub-agent manager of a
// fork-mode skill execution. Package-level so lifecycle tests can observe that
// every return path shuts the manager down; production always uses
// subagent.NewManager.
var newForkSkillSubagentManager = subagent.NewManager

func (t SkillTool) executeForkedSkill(ctx context.Context, cmd *commands.Command, args string) (Result, error) {
	if cmd == nil {
		return Result{IsError: true, Content: "skill is unavailable"}, nil
	}
	if t.Provider == nil || t.Tools == nil || t.AgentFactory == nil {
		return Result{IsError: true, Content: fmt.Sprintf("skill %q requires fork execution support, but it is unavailable", cmd.Name)}, nil
	}

	workDir, _ := os.Getwd()
	task := strings.TrimSpace(cmd.Expand(map[string]string{
		"DIR":  workDir,
		"ARGS": args,
	}))
	if task == "" {
		return Result{IsError: true, Content: fmt.Sprintf("skill %q has no executable content", cmd.Name)}, nil
	}

	mgr := newForkSkillSubagentManager(config.SubAgentConfig{MaxConcurrent: 1, Timeout: 5 * time.Minute})
	// This manager is private to the fork: shut it down on EVERY return path
	// (success, error, cancellation) so its watchdog/ticker goroutines stop
	// and the per-manager resources are released.
	defer mgr.Shutdown()
	id := mgr.Spawn(cmd.Name, task, cmd.Name, cmd.AllowedTools, ctx)
	allToolInfo := make([]subagent.ToolInfo, 0, len(t.Tools.List()))
	for _, tl := range t.Tools.List() {
		allToolInfo = append(allToolInfo, tl)
	}
	safego.Go("tool.skill.subagent", func() {
		subagent.Run(ctx, subagent.RunnerConfig{
			RefusalRules:        refusalRuleStateOf(ctx),
			Provider:            t.Provider,
			AllTools:            allToolInfo,
			Task:                task,
			AllowedTools:        cmd.AllowedTools,
			Manager:             mgr,
			RootSessionID:       util.SessionIDFromContext(ctx),
			SubAgentID:          id,
			AgentFactory:        t.AgentFactory,
			WorkingDir:          t.WorkingDir,
			OnUsage:             t.OnUsage,
			OnMetric:            t.OnMetric,
			SystemPromptBuilder: t.SystemPromptBuilder,
			BuildToolSet: func(allowedTools []string, _ []subagent.ToolInfo) interface{} {
				return t.forkedSkillToolSet(allowedTools)
			},
		})
	})

	result, err := subagent.Wait(ctx, mgr, id)
	if err != nil {
		if strings.TrimSpace(result) != "" {
			return Result{IsError: true, Content: strings.TrimSpace(result)}, nil
		}
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: strings.TrimSpace(result)}, nil
}

// forkedSkillToolSet builds the registry a fork-mode skill sub-agent runs
// with: the parent tool set intersected with the skill's allowed-tools, minus
// the tools every sub-agent is denied (subAgentBlockedTools). The blocklist
// wins over allowed-tools, so a skill cannot hand its sub-agent ask_user,
// spawn_agent or team/swarm tools.
func (t SkillTool) forkedSkillToolSet(allowedTools []string) *Registry {
	cloned := t.Tools.Clone()
	blockSubAgentTools(cloned)
	if len(allowedTools) > 0 {
		for _, name := range cloned.ToolNames() {
			if !sliceContains(allowedTools, name) {
				cloned.Unregister(name)
			}
		}
	}
	return cloned
}

func (t SkillTool) executeMCPPromptSkill(ctx context.Context, skillName, rawArgs string) (Result, bool) {
	server, promptName, ok := splitMCPSkillName(skillName)
	if !ok {
		return Result{}, false
	}
	args, err := parseMCPPromptArgs(rawArgs)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid MCP skill args: %v", err)}, true
	}
	result, err := t.Runtime.GetPrompt(ctx, server, promptName, args)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, true
	}
	_ = commands.RecordUsage(skillName)
	var sb strings.Builder
	if result.Description != "" {
		sb.WriteString(strings.TrimSpace(result.Description))
		sb.WriteString("\n\n")
	}
	for i, msg := range result.Messages {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString("[")
		sb.WriteString(firstNonEmptyString(msg.Role, "message"))
		sb.WriteString("]\n")
		sb.WriteString(firstNonEmptyString(msg.Text, msg.Raw))
	}
	content := strings.TrimSpace(sb.String())
	return Result{
		Content: fmt.Sprintf("MCP skill %q loaded. Follow the instructions below.", skillName),
		FollowUpMessages: []provider.Message{
			{
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: wrapSkillSource(skillName, "", content)}},
			},
		},
	}, true
}

func splitMCPSkillName(name string) (string, string, bool) {
	parts := strings.SplitN(strings.TrimSpace(name), ":", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", false
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), true
}

func parseMCPPromptArgs(raw string) (map[string]interface{}, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var obj map[string]interface{}
	if strings.HasPrefix(raw, "{") {
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			return nil, err
		}
		return obj, nil
	}
	return map[string]interface{}{"input": raw}, nil
}

func (t SkillTool) notifySkillCompleted(cmd *commands.Command, mode SkillExecutionMode, result Result, err error) {
	if t.OnSkillCompleted == nil {
		return
	}
	name := ""
	scope := ""
	ref := ""
	if cmd != nil {
		name = cmd.Name
		scope = skillScopeForCommand(cmd)
		ref = skillRefForCommand(cmd)
	}
	t.OnSkillCompleted(SkillExecutionEvent{
		Name:   name,
		Ref:    ref,
		Scope:  scope,
		Mode:   mode,
		Result: result,
		Err:    err,
	})
}

func skillRefForCommand(cmd *commands.Command) string {
	if cmd == nil {
		return ""
	}
	if scope := skillScopeForCommand(cmd); scope != "" {
		return scope + ":" + strings.TrimSpace(cmd.Name)
	}
	return strings.TrimSpace(cmd.Name)
}

func skillScopeForCommand(cmd *commands.Command) string {
	if cmd == nil {
		return ""
	}
	if cmd.Source == commands.SourceProject {
		return "project"
	}
	if cmd.LoadedFrom == commands.LoadedFromSkills && cmd.Source == commands.SourceUser {
		return "global"
	}
	return ""
}

func (t SkillTool) Clone() Tool {
	return SkillTool{
		Skills:              t.Skills,
		NameLister:          t.NameLister,
		Runtime:             t.Runtime,
		Provider:            t.Provider,
		Tools:               t.Tools,
		AgentFactory:        t.AgentFactory,
		WorkingDir:          t.WorkingDir,
		OnUsage:             t.OnUsage,
		OnMetric:            t.OnMetric,
		OnSkillUsed:         t.OnSkillUsed,
		OnSkillCompleted:    t.OnSkillCompleted,
		SystemPromptBuilder: t.SystemPromptBuilder,
	}
}

func (t SkillTool) skillNotFoundMsg(query string) string {
	q := strings.TrimSpace(query)
	base := fmt.Sprintf("skill %q not found", q)
	if t.NameLister == nil {
		return base
	}
	suggestions := suggestSkills(q, t.NameLister.SkillNames())
	if len(suggestions) == 0 {
		return base
	}
	var sb strings.Builder
	sb.WriteString(base)
	sb.WriteString(". Did you mean: ")
	for i, s := range suggestions {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(fmt.Sprintf("%q", s))
	}
	sb.WriteString("?")
	return sb.String()
}

func (t SkillTool) searchSkills(query string) Result {
	if t.NameLister == nil || t.Skills == nil {
		return Result{IsError: true, Content: "skill search is unavailable"}
	}
	names := t.NameLister.SkillNames()
	if len(names) == 0 {
		return Result{Content: "No skills are currently available."}
	}
	queryLower := strings.ToLower(strings.TrimSpace(query))
	matches := t.collectSkillMatches(names, queryLower)
	if len(matches) == 0 {
		return Result{Content: fmt.Sprintf("No skills found matching %q. Try a different keyword or browse all skills with skill: \"?\".", query)}
	}
	sortMatches(matches)
	total := len(matches)
	if len(matches) > maxSearchResults {
		matches = matches[:maxSearchResults]
	}
	return Result{Content: formatSkillSearchResults(matches, queryLower, query, total, t.Skills)}
}

type skillSearchMatch struct {
	name    string
	desc    string
	version string
	score   int
}

func (t SkillTool) collectSkillMatches(names []string, queryLower string) []skillSearchMatch {
	usageIdx := loadSkillUsageIndex(t.WorkingDir)
	var matches []skillSearchMatch
	for _, name := range names {
		cmd, ok := t.Skills.Get(name)
		if !ok || cmd == nil {
			continue
		}
		score, desc := scoreSkill(name, cmd, queryLower)
		if score > 0 {
			score -= stalePenalty(usageIdx, name, time.Now())
			if score < 1 {

				score = 1
			}
			matches = append(matches, skillSearchMatch{name: name, desc: desc, version: cmd.Version, score: score})
		}
	}
	return matches
}

type skillUsageLite struct {
	LastUsed time.Time `json:"last_used"`
}

type skillUsageIndex map[string]skillUsageLite

func loadSkillUsageIndex(workingDir string) skillUsageIndex {
	idx := skillUsageIndex{}
	if workingDir == "" {
		return idx
	}
	data, err := os.ReadFile(filepath.Join(workingDir, ".ggcode", "skill-usage.json"))
	if err != nil {
		return idx
	}
	var raw map[string]skillUsageLite
	if json.Unmarshal(data, &raw) != nil {
		return idx
	}
	return raw
}

func stalePenalty(idx skillUsageIndex, name string, now time.Time) int {
	entry, ok := idx[name]
	if !ok || entry.LastUsed.IsZero() {
		return 0
	}
	age := now.Sub(entry.LastUsed)
	switch {
	case age > 90*24*time.Hour:
		return 8
	case age > 30*24*time.Hour:
		return 4
	}
	return 0
}

func scoreSkill(name string, cmd *commands.Command, queryLower string) (int, string) {
	desc := strings.TrimSpace(cmd.Description)
	when := strings.TrimSpace(cmd.WhenToUse)
	if queryLower == "" {
		return 1, firstNonEmptyString(desc, when)
	}
	score := 0
	nameLower := strings.ToLower(name)
	if nameLower == queryLower {
		score += 20
	} else if strings.Contains(nameLower, queryLower) {
		score += 10
	}
	if desc != "" && strings.Contains(strings.ToLower(desc), queryLower) {
		score += 5
	}
	if when != "" && strings.Contains(strings.ToLower(when), queryLower) {
		score += 5
	}
	return score, firstNonEmptyString(desc, when)
}

func sortMatches(matches []skillSearchMatch) {
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].name < matches[j].name
	})
}

const maxSearchResults = 25

func formatSkillSearchResults(matches []skillSearchMatch, queryLower, query string, total int, lookup SkillLookup) string {
	var sb strings.Builder
	if queryLower == "" {
		sb.WriteString(fmt.Sprintf("Available skills (%d total):\n\n", total))
	} else {
		sb.WriteString(fmt.Sprintf("Skills matching %q (%d found):\n\n", query, total))
	}
	for _, m := range matches {
		sb.WriteString("- " + m.name)
		if m.version != "" {
			sb.WriteString(" (v" + m.version + ")")
		}
		if m.desc != "" {
			const maxDesc = 120
			if len(m.desc) > maxDesc {
				sb.WriteString(": " + m.desc[:maxDesc-3] + "...")
			} else {
				sb.WriteString(": " + m.desc)
			}
		}

		if queryLower != "" && lookup != nil {
			if closure := skillClosureForSearch(m.name, lookup); closure != "" {
				sb.WriteString("\n  " + closure)
			}
		}
		sb.WriteString("\n")
	}
	if total > maxSearchResults {
		sb.WriteString(fmt.Sprintf("\n... and %d more. Refine your query to narrow results.\n", total-maxSearchResults))
	}
	sb.WriteString("\nUse the skill tool with the exact skill name to load one.")
	return sb.String()
}

func checkRequiredTools(tools []string) []string {
	var missing []string
	for _, tool := range tools {
		tool = strings.TrimSpace(tool)
		if tool == "" {
			continue
		}
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	return missing
}

func buildContractHint(cmd *commands.Command) string {
	if cmd == nil {
		return ""
	}
	var lines []string
	if v := strings.TrimSpace(cmd.Precondition); v != "" {
		lines = append(lines, "Precondition (verify before starting): "+v)
	}
	if v := strings.TrimSpace(cmd.Postcondition); v != "" {
		lines = append(lines, "Postcondition (verify before declaring done): "+v)
	}
	if v := strings.TrimSpace(cmd.StateContract); v != "" {
		lines = append(lines, "State contract (cross-stage semantics): "+v)
	}
	for _, fm := range cmd.FailureModes {
		name := strings.TrimSpace(fm.Name)
		if name == "" {
			continue
		}
		entry := "Failure mode \"" + name + "\""
		if d := strings.TrimSpace(fm.Detect); d != "" {
			entry += " | detect: " + d
		}
		if r := strings.TrimSpace(fm.Recover); r != "" {
			entry += " | recover: " + r
		}
		lines = append(lines, entry)
	}
	if len(lines) == 0 {
		return ""
	}
	return "[skill contract] " + strings.Join(lines, "\n[skill contract] ")
}

func buildDependencyHint(cmd *commands.Command, lookup SkillLookup) string {
	if cmd == nil || len(cmd.Dependencies) == 0 {
		return ""
	}
	var available, missing, mismatched []string
	for _, dep := range cmd.Dependencies {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		dc := commands.ParseDependency(dep)
		if lookup != nil {
			if depCmd, ok := lookup.Get(dc.Name); ok && depCmd != nil && depCmd.Enabled {
				if dc.Version != "" && !commands.CheckVersionConstraint(depCmd.Version, dc.Op, dc.Version) {
					mismatched = append(mismatched, fmt.Sprintf(
						"%s (requires %s%s, found %s)",
						dc.Name, dc.Op, dc.Version, nonEmptyVersion(depCmd.Version)))
					continue
				}
				available = append(available, dc.Name)
				continue
			}
		}
		missing = append(missing, dc.Name)
	}
	var parts []string
	if len(available) > 0 {
		parts = append(parts, fmt.Sprintf("Prerequisite skills: %s. Load them via the skill tool if needed.", strings.Join(available, ", ")))
	}
	if len(mismatched) > 0 {
		parts = append(parts, fmt.Sprintf("Version mismatch: %s.", strings.Join(mismatched, "; ")))
	}
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("Note: declared dependencies not found or disabled: %s.", strings.Join(missing, ", ")))
	}
	return strings.Join(parts, " ")
}

func nonEmptyVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "none"
	}
	return v
}

func (t SkillTool) handleExportSkill(rest, args string) Result {
	name := strings.TrimSpace(rest)
	if name == "" {
		return Result{IsError: true, Content: "usage: skill #export:<name> [output-path]"}
	}
	cmd, ok := t.Skills.Get(name)
	if !ok || cmd == nil {
		return Result{IsError: true, Content: t.skillNotFoundMsg(name)}
	}

	outPath := strings.TrimSpace(args)
	if outPath == "" {
		outPath = name + ".ggskill"
	}
	if !strings.HasSuffix(outPath, ".ggskill") {
		outPath += ".ggskill"
	}
	manifest, path, err := exportSkill(cmd, outPath)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to export skill %q: %v", name, err)}
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Skill %q exported successfully.\n", name))
	sb.WriteString(fmt.Sprintf("Bundle: %s\n", path))
	sb.WriteString(fmt.Sprintf("Files: %d\n", len(manifest.Files)))
	if len(manifest.Skipped) > 0 {
		sb.WriteString(fmt.Sprintf("Skipped: %d (symlinks pointing outside the skill directory or not regular files)\n", len(manifest.Skipped)))
		for _, s := range manifest.Skipped {
			sb.WriteString(fmt.Sprintf("  - %s\n", s))
		}
	}
	if manifest.Version != "" {
		sb.WriteString(fmt.Sprintf("Version: %s\n", manifest.Version))
	}
	sb.WriteString("\nShare the .ggskill file with teammates or import it elsewhere with: skill #import:<path-or-url>")
	return Result{Content: sb.String()}
}

func (t SkillTool) handleImportSkill(rest, args string) Result {
	source := strings.TrimSpace(rest)
	if source == "" {
		return Result{IsError: true, Content: "usage: skill #import:<path-or-url> [dest-dir]"}
	}
	destDir := strings.TrimSpace(args)
	if destDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("cannot determine home directory: %v", err)}
		}
		destDir = filepath.Join(home, ".ggcode", "skills")
	}
	manifest, skillDir, err := importSkill(source, destDir)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to import skill: %v", err)}
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Skill %q imported successfully.\n", manifest.Name))
	sb.WriteString(fmt.Sprintf("Location: %s\n", skillDir))
	if manifest.Version != "" {
		sb.WriteString(fmt.Sprintf("Version: %s\n", manifest.Version))
	}
	if manifest.Description != "" {
		sb.WriteString(fmt.Sprintf("Description: %s\n", manifest.Description))
	}

	if warns := scanSkillDir(skillDir); len(warns) > 0 {
		sb.WriteString(fmt.Sprintf("\nWarning: security scan flagged %d issue(s) - review before invoking this skill:\n", len(warns)))
		for _, w := range warns {
			sb.WriteString(fmt.Sprintf("  - %s\n", w))
		}
	}
	sb.WriteString("\nThe skill is now available. Use the skill tool to load it.")
	return Result{Content: sb.String()}
}
