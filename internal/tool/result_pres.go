package tool

import (
	"fmt"
	"regexp"
	"strings"
)

// ResultBlocks builds the structured expanded-row blocks for a tool result.
// ok is false when no family parser knows the tool, in which case the caller
// keeps the generic fields/JSON presentation. Errors (isError) keep their
// text; parsers only add structure when the shape is recognised.
func ResultBlocks(toolName, rawArgs, result string, isError bool) ([]PresBlock, bool) {
	// Restored sessions carry the model-facing spotlight fence; humans only
	// want the tool's real output.
	result = StripUntrustedOutput(result)
	if strings.TrimSpace(result) == "" {
		return nil, false
	}
	if _, short, ok := SplitMCPToolName(toolName); ok {
		return mcpResultBlocks(short, result, isError), true
	}
	switch toolName {
	case "run_command", "bash", "powershell", "code_execution":
		return commandOutputBlocks(result, isError), true
	case "start_command", "wait_command", "read_command_output", "stop_command", "write_command_input":
		return jobBlocks(result, isError), true
	case "read_file":
		return readFileBlocks(ToolArgsPath(toolName, rawArgs), result, isError), true
	case "multi_file_read":
		return multiFileReadBlocks(result, isError), true
	case "todo_write":
		return todoBlocks(rawArgs, result, isError), true
	case "spawn_agent", "use_namedagent":
		return spawnBlocks(result, isError), true
	case "wait_agent":
		return agentStatusBlocks(result, isError), true
	case "list_agents":
		return listAgentsBlocks(result, isError), true
	case "subagent_context":
		return subagentContextBlocks(result, isError), true
	case "teammate_results", "team_review_digest":
		return reportBlocks(result, isError), true
	case "send_message", "report_to_leader", "leader_inbox":
		return guidanceBlocks(result, isError), true
	case "cron_list", "teammate_list", "swarm_task_list", "task_list":
		return listBlocks(toolName, result, isError), true
	case "task_create", "task_update", "task_get", "swarm_task_create", "swarm_task_claim", "swarm_task_complete",
		"cron_create", "ask_user", "batch_replace", "file_ops", "multi_file_edit", "multi_file_write", "team_create":
		return jsonObjectBlocks(toolName, result, isError)
	case "cron_get", "runtime", "current_time", "screenshot", "mobile_device":
		return keyValueBlocks(result, isError), true
	case "enter_worktree":
		return worktreeBlocks(result, isError), true
	case "cron_update", "cron_delete", "cron_pause", "cron_resume", "git_add", "save_memory", "delete_memory",
		"sleep", "lanchat", "im", "desktop_control", "restart", "exit_worktree", "cancel_agent", "teammate_shutdown",
		"team_delete", "stop_share", "start_share", "clipboard", "compact_context", "set_goal", "complete_goal", "wait_for_external", "remember_refusal", "forget_refusal":
		return shortResultBlocks(toolName, result, isError), true
	case "git_status", "git_log", "git_commit", "git_diff", "git_show", "git_blame", "pr_delta", "merge_worktree",
		"git_stash_list", "git_branch_list", "git_remote", "git_stash":
		return gitBlocks(toolName, result, isError), true
	case "grep", "search_files":
		return searchHitBlocks(result, isError), true
	case "glob", "list_directory":
		return listingBlocks(toolName, result, isError), true
	case "web_search":
		return webSearchBlocks(result, isError), true
	case "web_fetch":
		return webFetchBlocks(result, isError), true
	case "browser":
		return browserBlocks(result, isError), true
	case "memory_recall", "list_memory", "session_recall", "recall_experience", "recall_toolflow", "recall_compacted":
		return memoryBlocks(toolName, result, isError), true
	case "ci_status":
		return ciStatusBlocks(result, isError), true
	case "lsp_symbols", "lsp_workspace_symbols", "lsp_document_highlights", "lsp_references", "lsp_implementation",
		"lsp_incoming_calls", "lsp_outgoing_calls", "symbols", "code_health", "dep_graph", "scan_todos":
		return lspBlocks(result, isError), true
	}
	return nil, false
}

func toneFor(isError bool) Role {
	if isError {
		return RoleDanger
	}
	return RoleText
}

func toneOrMuted(isError bool) Role {
	if isError {
		return RoleDanger
	}
	return RoleMuted
}

// textOrNotes is the shared fallback: the tool's output in a panel (status
// words coloured), then harness notes in muted text.
func textOrNotes(result string, tone Role) []PresBlock {
	out, notes := SplitHarnessNotes(result)
	var blocks []PresBlock
	if s := strings.TrimRight(out, "\n"); s != "" {
		blocks = append(blocks, proseOrOutput(s, tone, true))
	}
	if s := strings.TrimRight(notes, "\n"); s != "" {
		blocks = append(blocks, textBlock(s, RoleMuted))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, proseOrOutput(strings.TrimRight(result, "\n"), tone, true))
	}
	return blocks
}

// --- Shell output -------------------------------------------------------------

func commandOutputBlocks(result string, isError bool) []PresBlock {
	out, notes := SplitHarnessNotes(result)
	var blocks []PresBlock
	if s := strings.TrimRight(out, "\n"); s != "" {
		if IsUnifiedDiff(s) {
			blocks = append(blocks, PresBlock{Kind: BlockDiff, Text: s})
		} else {
			blocks = append(blocks, proseOrOutput(s, toneFor(isError), true))
		}
	}
	if s := strings.TrimRight(notes, "\n"); s != "" {
		blocks = append(blocks, textBlock(s, RoleMuted))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, proseOrOutput(strings.TrimRight(result, "\n"), toneFor(isError), true))
	}
	return blocks
}

// --- Background jobs ------------------------------------------------------------

var jobFieldRe = regexp.MustCompile(`^(Job ID|Command|Status|Duration|Timeout|Total lines|Recent output): ?(.*)$`)

// JobInfo is the fixed header block the background-command tools return.
type JobInfo struct {
	ID         string
	Command    string
	Status     string
	Duration   string
	Timeout    string
	TotalLines string
	Output     string
}

// ParseJobResult splits the "Job ID: … / Command: … / Status: … / Recent
// output:" header from the captured output. ok is false when the text does
// not start with a Job ID line.
func ParseJobResult(result string) (JobInfo, bool) {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	info := JobInfo{}
	if len(lines) == 0 {
		return info, false
	}
	if m := jobFieldRe.FindStringSubmatch(lines[0]); m == nil || m[1] != "Job ID" {
		return info, false
	} else {
		info.ID = m[2]
	}
	i := 1
	for ; i < len(lines); i++ {
		m := jobFieldRe.FindStringSubmatch(lines[i])
		if m == nil {
			// Continuation lines of a multi-line Command are indented.
			if strings.HasPrefix(lines[i], "    ") && info.Command != "" {
				info.Command += "\n" + strings.TrimPrefix(lines[i], "    ")
				continue
			}
			break
		}
		switch m[1] {
		case "Command":
			info.Command = m[2]
		case "Status":
			info.Status = m[2]
		case "Duration":
			info.Duration = m[2]
		case "Timeout":
			info.Timeout = m[2]
		case "Total lines":
			info.TotalLines = m[2]
		case "Recent output:":
			info.Output = strings.Join(lines[i+1:], "\n")
			return info, true
		}
	}
	// Either a blank line then the output, or no output section at all.
	if i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	info.Output = strings.Join(lines[i:], "\n")
	return info, true
}

func jobBlocks(result string, isError bool) []PresBlock {
	info, ok := ParseJobResult(result)
	if !ok {
		return textOrNotes(result, toneFor(isError))
	}
	var blocks []PresBlock
	if info.Status != "" || info.Duration != "" || info.TotalLines != "" {
		spans := []Span{}
		if info.Status != "" {
			spans = append(spans, span("Status  ", RoleMuted), Span{Text: info.Status, Role: statusRole(info.Status), Bold: true})
		}
		if info.Duration != "" {
			spans = append(spans, span("   Duration  ", RoleMuted), span(info.Duration, RoleText))
		}
		if info.TotalLines != "" {
			spans = append(spans, span("   Lines  ", RoleMuted), span(info.TotalLines, RoleText))
		}
		blocks = append(blocks, richBlock(spans))
	}
	// The command the job runs, as the header shows only the id (start_command's
	// header carries the description instead).
	if info.Command != "" {
		blocks = append(blocks, codeBlock(info.Command, "sh", 0))
	}
	if strings.TrimSpace(info.Output) != "" {
		blocks = append(blocks, commandOutputBlocks(info.Output, isError)...)
	}
	if len(blocks) == 0 {
		blocks = append(blocks, textBlock(strings.TrimRight(result, "\n"), RoleMuted))
	}
	return blocks
}

// --- File reads ---------------------------------------------------------------

func readFileBlocks(path, result string, isError bool) []PresBlock {
	if isError {
		return []PresBlock{proseOrOutput(strings.TrimRight(result, "\n"), RoleDanger, false)}
	}
	if nl, ok := ParseNumberedLines(result); ok {
		return []PresBlock{codeBlock(strings.Join(nl.Lines, "\n"), langForPath(path), nl.Start)}
	}
	return []PresBlock{fileBodyBlock(path, strings.TrimRight(result, "\n"))}
}

// fileBodyBlock renders unnumbered file content: a code block in the file's
// language (markdown included) so it sits in a panel like the inputs, falling
// back to a plain output panel for unknown extensions.
func fileBodyBlock(path, body string) PresBlock {
	if lang := langForPath(path); lang != "" {
		return codeBlock(body, lang, 0)
	}
	return proseOrOutput(body, RoleText, false)
}

var fileMarkerRe = regexp.MustCompile(`^=== FILE: (.*) ===$`)
var summaryKVRe = regexp.MustCompile(`(\w+)=(\d+)`)

func multiFileReadBlocks(result string, isError bool) []PresBlock {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	var blocks []PresBlock
	i := 0
	if len(lines) > 0 && strings.HasPrefix(lines[0], "[multi_file_read summary]") {
		spans := []Span{span("summary  ", RoleMuted)}
		for i, m := range summaryKVRe.FindAllStringSubmatch(lines[0], -1) {
			if i > 0 {
				spans = append(spans, span("   ", RoleMuted))
			}
			spans = append(spans, span(m[2]+" ", RoleText), span(m[1], RoleMuted))
		}
		blocks = append(blocks, richBlock(spans))
		i = 1
	}
	var segPath string
	var segLines []string
	flush := func() {
		if segPath == "" {
			return
		}
		body := strings.Trim(strings.TrimRight(strings.Join(segLines, "\n"), "\n"), "\n")
		count := 0
		for _, l := range strings.Split(body, "\n") {
			if strings.TrimSpace(l) != "" {
				count++
			}
		}
		blocks = append(blocks, richBlock([]Span{span(segPath, RoleText), span(fmt.Sprintf("   %d lines", count), RoleMuted)}))
		if nl, ok := ParseNumberedLines(body); ok {
			blocks = append(blocks, codeBlock(strings.Join(nl.Lines, "\n"), langForPath(segPath), nl.Start))
		} else if body != "" {
			blocks = append(blocks, fileBodyBlock(segPath, body))
		}
	}
	for ; i < len(lines); i++ {
		if m := fileMarkerRe.FindStringSubmatch(lines[i]); m != nil {
			flush()
			segPath, segLines = m[1], nil
			continue
		}
		if segPath != "" {
			segLines = append(segLines, lines[i])
		}
	}
	flush()
	if len(blocks) == 0 {
		return []PresBlock{textBlock(strings.TrimRight(result, "\n"), toneFor(isError))}
	}
	return blocks
}

// --- todo_write ------------------------------------------------------------------

func todoBlocks(rawArgs, result string, isError bool) []PresBlock {
	var blocks []PresBlock
	if first := strings.SplitN(strings.TrimRight(result, "\n"), "\n", 2)[0]; first != "" {
		role := RoleMuted
		if isError {
			role = RoleDanger
		}
		blocks = append(blocks, richBlock([]Span{span(first, role)}))
	}
	args := parseToolArgs(rawArgs)
	if todos, ok := args["todos"].([]any); ok && !isError {
		items := make([]CheckItem, 0, len(todos))
		for _, t := range todos {
			m, ok := t.(map[string]any)
			if !ok {
				continue
			}
			content := argStr(m, "content")
			switch strings.ToLower(argStr(m, "status")) {
			case "done", "completed", "x":
				items = append(items, CheckItem{Status: CheckDone, Text: content})
			case "in_progress", "active", ">", "working":
				items = append(items, CheckItem{Status: CheckActive, Text: content})
			default:
				items = append(items, CheckItem{Status: CheckPending, Text: content})
			}
		}
		if len(items) > 0 {
			blocks = append(blocks, PresBlock{Kind: BlockChecklist, Items: items})
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, textBlock(strings.TrimRight(result, "\n"), toneFor(isError)))
	}
	return blocks
}

// --- Agents ------------------------------------------------------------------------

var spawnIDRe = regexp.MustCompile(`(?:spawned with ID:|started with ID:) (\S+)`)

func spawnBlocks(result string, isError bool) []PresBlock {
	if isError {
		return []PresBlock{proseOrOutput(strings.TrimRight(result, "\n"), RoleDanger, false)}
	}
	m := spawnIDRe.FindStringSubmatch(result)
	if m == nil {
		return []PresBlock{proseOrOutput(strings.TrimRight(result, "\n"), RoleText, false)}
	}
	blocks := []PresBlock{richBlock(fieldLine("ID", m[1], RoleAccent, true))}
	for _, line := range strings.Split(strings.TrimRight(result, "\n"), "\n") {
		if strings.Contains(line, m[1]) || strings.TrimSpace(line) == "" {
			continue
		}
		blocks = append(blocks, richBlock([]Span{span(strings.TrimSpace(line), RoleMuted)}))
	}
	return blocks
}

var agentTitleRe = regexp.MustCompile(`^ *(.+?) \[([^\]]+)\](?: \(([^)]*)\))?$`)
var agentFieldRe = regexp.MustCompile(`^ +(ID|Task|Tool calls|Phase|Progress|Status|Elapsed): ?(.*)$`)

// agentBlock is "title [state] (elapsed)" followed by indented fields.
type agentBlock struct {
	Title, State, Elapsed string
	Fields                map[string]string
	FieldOrder            []string
}

func parseAgentBlock(lines []string) (agentBlock, int, bool) {
	ab := agentBlock{Fields: map[string]string{}}
	if len(lines) == 0 {
		return ab, 0, false
	}
	m := agentTitleRe.FindStringSubmatch(lines[0])
	if m == nil {
		return ab, 0, false
	}
	ab.Title, ab.State, ab.Elapsed = m[1], m[2], m[3]
	n := 1
	for ; n < len(lines); n++ {
		f := agentFieldRe.FindStringSubmatch(lines[n])
		if f == nil {
			break
		}
		if _, seen := ab.Fields[f[1]]; !seen {
			ab.FieldOrder = append(ab.FieldOrder, f[1])
		}
		ab.Fields[f[1]] = f[2]
	}
	return ab, n, true
}

func agentTitleLine(ab agentBlock) []Span {
	spans := []Span{{Text: ab.Title, Role: RoleText, Bold: true}}
	spans = append(spans, span("  [", RoleMuted), Span{Text: ab.State, Role: statusRole(ab.State)}, span("]", RoleMuted))
	if ab.Elapsed != "" {
		spans = append(spans, span("  ("+ab.Elapsed+")", RoleMuted))
	}
	return spans
}

func agentStatusBlocks(result string, isError bool) []PresBlock {
	if isError {
		return []PresBlock{proseOrOutput(strings.TrimRight(result, "\n"), RoleDanger, false)}
	}
	out, notes := SplitHarnessNotes(result)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	ab, n, ok := parseAgentBlock(lines)
	if !ok {
		return textOrNotes(result, RoleText)
	}
	blocks := []PresBlock{richBlock(agentTitleLine(ab))}
	if task := ab.Fields["Task"]; task != "" {
		blocks = append(blocks, proseOrOutput(task, RoleText, false))
	}
	for _, k := range ab.FieldOrder {
		if k == "Task" {
			continue
		}
		role := RoleText
		if k == "ID" {
			role = RoleAccent
		}
		blocks = append(blocks, richBlock(fieldLine(k, ab.Fields[k], role, k == "ID")))
	}
	if rest := strings.TrimRight(strings.Join(lines[n:], "\n"), "\n"); rest != "" {
		blocks = append(blocks, proseOrOutput(rest, RoleText, false))
	}
	if s := strings.TrimRight(notes, "\n"); s != "" {
		blocks = append(blocks, textBlock(s, RoleMuted))
	}
	return blocks
}

var agentCountRe = regexp.MustCompile(`^(\d+) agent run\(s\):$`)

func listAgentsBlocks(result string, isError bool) []PresBlock {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	var blocks []PresBlock
	start := 0
	if len(lines) > 0 {
		if m := agentCountRe.FindStringSubmatch(strings.TrimSpace(lines[0])); m != nil {
			blocks = append(blocks, richBlock([]Span{span(m[1]+" agent run(s)", RoleMuted)}))
			start = 1
		} else if strings.TrimSpace(lines[0]) == "No agent runs have been spawned." {
			return []PresBlock{richBlock([]Span{span("No agent runs have been spawned.", RoleMuted)})}
		}
	}
	var cur []string
	var rows [][]string
	var roles [][]Role
	flush := func() {
		if len(cur) == 0 {
			return
		}
		ab, _, ok := parseAgentBlock(cur)
		if !ok {
			return
		}
		rows = append(rows, []string{ab.Fields["ID"], ab.State, ab.Elapsed, ab.Title})
		roles = append(roles, []Role{RoleAccent, statusRole(ab.State), RoleMuted, RoleText})
	}
	for _, l := range lines[start:] {
		if strings.TrimSpace(l) == "" {
			flush()
			cur = nil
			continue
		}
		cur = append(cur, l)
	}
	flush()
	if len(rows) == 0 {
		if len(blocks) == 0 {
			return []PresBlock{textBlock(strings.TrimRight(result, "\n"), toneFor(isError))}
		}
		return append(blocks, textBlock(strings.TrimRight(strings.Join(lines[start:], "\n"), "\n"), RoleText))
	}
	blocks = append(blocks, PresBlock{Kind: BlockTable, Table: &Table{
		Headers: []string{"ID", "State", "Elapsed", "Task"},
		Rows:    rows, CellRoles: roles,
	}})
	return blocks
}

var contextMetaRe = regexp.MustCompile(`^(current tool:|tool calls=|--- .* ---$|progress:)`)

func subagentContextBlocks(result string, isError bool) []PresBlock {
	out, notes := SplitHarnessNotes(result)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 {
		return textOrNotes(result, toneFor(isError))
	}
	blocks := []PresBlock{richBlock([]Span{span(lines[0], RoleMuted)})}
	var meta []string
	var body []string
	for _, l := range lines[1:] {
		if contextMetaRe.MatchString(strings.TrimSpace(l)) {
			meta = append(meta, l)
			continue
		}
		body = append(body, l)
	}
	if len(meta) > 0 {
		mlines := make([][]Span, 0, len(meta))
		for _, m := range meta {
			mlines = append(mlines, []Span{span(m, RoleMuted)})
		}
		blocks = append(blocks, richBlock(mlines...))
	}
	if s := strings.TrimRight(strings.Join(body, "\n"), "\n"); s != "" {
		blocks = append(blocks, proseOrOutput(s, RoleText, false))
	}
	if s := strings.TrimRight(notes, "\n"); s != "" {
		blocks = append(blocks, textBlock(s, RoleMuted))
	}
	return blocks
}

// guidanceBlocks renders runtime guidance written for the model (not the
// user) as muted text.
func guidanceBlocks(result string, isError bool) []PresBlock {
	return []PresBlock{textBlock(strings.TrimRight(result, "\n"), toneOrMuted(isError))}
}

var reportHeaderRe = regexp.MustCompile(`^─+ (.+?) ─+$`)

// reportBlocks renders teammate reports: "─── name (tm-N, last active …) ───"
// separators become muted meta lines, the report text stays as text.
func reportBlocks(result string, isError bool) []PresBlock {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	var blocks []PresBlock
	var body []string
	flush := func() {
		if s := strings.TrimRight(strings.Join(body, "\n"), "\n"); s != "" {
			blocks = append(blocks, textBlock(s, toneFor(isError)))
		}
		body = nil
	}
	for _, l := range lines {
		if m := reportHeaderRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			flush()
			blocks = append(blocks, richBlock([]Span{span(m[1], RoleMuted)}))
			continue
		}
		body = append(body, l)
	}
	flush()
	if len(blocks) == 0 {
		blocks = append(blocks, textBlock(strings.TrimRight(result, "\n"), toneFor(isError)))
	}
	return blocks
}

// --- Lists: cron / teammates / swarm tasks / tasks ------------------------------------

var listLineRe = regexp.MustCompile(`^- (\S+) \[([^\]]+)\]\s?(.*)$`)
var cronNextRe = regexp.MustCompile(`^(.*?) next=(\S+)$`)
var teammateRe = regexp.MustCompile(`^(.*?) \(last active ([^)]+)\)$`)
var swarmTaskRe = regexp.MustCompile(`^(.*?) → (\S+)$`)

func listBlocks(toolName, result string, isError bool) []PresBlock {
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	var rows [][]string
	var roles [][]Role
	var other []string
	head := "" // a leading count line ("2 scheduled job(s):") is the table's caption
	for i, l := range lines {
		m := listLineRe.FindStringSubmatch(l)
		if m == nil {
			if strings.TrimSpace(l) == "" {
				continue
			}
			if head == "" && len(rows) == 0 && strings.HasSuffix(strings.TrimSpace(l), ":") && i == firstNonBlank(lines) {
				head = strings.TrimSpace(l)
				continue
			}
			other = append(other, l)
			continue
		}
		id, state, rest := m[1], m[2], m[3]
		role := statusRole(strings.Split(state, ",")[0])
		var row []string
		switch toolName {
		case "cron_list":
			cron, next := rest, ""
			if mm := cronNextRe.FindStringSubmatch(rest); mm != nil {
				cron, next = mm[1], mm[2]
			}
			row = []string{id, state, cron, next}
		case "teammate_list":
			name, active := rest, ""
			if mm := teammateRe.FindStringSubmatch(rest); mm != nil {
				name, active = mm[1], mm[2]
			}
			row = []string{id, state, name, active}
		default:
			subject, owner := rest, ""
			if mm := swarmTaskRe.FindStringSubmatch(rest); mm != nil {
				subject, owner = mm[1], mm[2]
			}
			row = []string{id, state, subject, owner}
		}
		rows = append(rows, row)
		roles = append(roles, []Role{RoleAccent, role, RoleText, RoleMuted})
	}
	var headers []string
	switch toolName {
	case "cron_list":
		headers = []string{"ID", "State", "Cron", "Next"}
	case "teammate_list":
		headers = []string{"ID", "State", "Name", "Last active"}
	default:
		headers = []string{"ID", "Status", "Subject", "Owner"}
	}
	var blocks []PresBlock
	if head != "" && len(rows) > 0 {
		blocks = append(blocks, richBlock([]Span{span(head, RoleMuted)}))
	} else if head != "" {
		other = append([]string{head}, other...)
	}
	if len(rows) > 0 {
		blocks = append(blocks, PresBlock{Kind: BlockTable, Table: &Table{Headers: headers, Rows: rows, CellRoles: roles}})
	}
	if len(other) > 0 {
		tone := RoleText
		if len(rows) == 0 {
			tone = toneOrMuted(isError) // "No tasks." / "No scheduled jobs."
		}
		blocks = append(blocks, textBlock(strings.Join(other, "\n"), tone))
	}
	if len(blocks) == 0 {
		blocks = append(blocks, textBlock(strings.TrimRight(result, "\n"), RoleMuted))
	}
	return blocks
}

func firstNonBlank(lines []string) int {
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			return i
		}
	}
	return 0
}

func statusRole(s string) Role {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "completed", "done", "success", "ok", "online", "passed", "active", "answered", "submitted",
		"written", "changed", "merged", "created", "started", "resolved", "approved", "available", "connected",
		"applied", "updated", "succeeded":
		return RoleSuccess
	case "running", "working", "in_progress", "queued", "pending...", "in review", "fetching", "writing", "thinking":
		return RoleWarning
	case "failed", "failure", "error", "cancelled", "canceled", "crashed", "offline", "errored", "timed out", "rejected", "blocked":
		return RoleDanger
	case "paused", "idle", "pending", "skipped", "disabled", "waiting", "unknown", "",
		"no-match", "unchanged", "not-found":
		return RoleMuted
	default:
		return RoleAccent
	}
}
