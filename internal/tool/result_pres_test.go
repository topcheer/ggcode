package tool

import (
	"encoding/json"
	"strings"
	"testing"
)

// The samples below mirror real session-log shapes (see
// specs/tui2-tool-render-design.md §3).

func TestSplitHarnessNotes(t *testing.T) {
	tests := []struct {
		name         string
		in           string
		wantOut      string
		wantNotesHas string
	}{
		{"plain", "hello\n", "hello\n", ""},
		{"fallback", "applied\n\n[fallback] ...long text...\n", "applied\n", "[fallback]"},
		{"non-atomic", "done\n\n[non-atomic] description\n\n[Harness Rules]\n- rule\n", "done\n", "[Harness Rules]"},
		{"only note", "[provenance: x]\n", "", "[provenance: x]"},
		{"looks like note mid line", "a [fallback] b\n", "a [fallback] b\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, notes := SplitHarnessNotes(tc.in)
			if out != tc.wantOut {
				t.Fatalf("out = %q, want %q", out, tc.wantOut)
			}
			if !strings.Contains(notes, tc.wantNotesHas) {
				t.Fatalf("notes = %q, want to contain %q", notes, tc.wantNotesHas)
			}
		})
	}
}

func TestParseNumberedLines(t *testing.T) {
	nl, ok := ParseNumberedLines("[indent: tab]\n     1\tpackage tool\n     2\t\n     3\timport (\n")
	if !ok {
		t.Fatal("expected numbered lines")
	}
	if nl.Start != 1 || len(nl.Lines) != 3 || nl.Lines[0] != "package tool" || nl.Lines[2] != "import (" {
		t.Fatalf("got %+v", nl)
	}
	nl, ok = ParseNumberedLines("    95\tfunc f() {\n    96\t\treturn\n    97\t}\n")
	if !ok || nl.Start != 95 || nl.Lines[1] != "    return" {
		t.Fatalf("offset read: %+v ok=%v", nl, ok)
	}
	if _, ok := ParseNumberedLines("plain text\nsecond line\n"); ok {
		t.Fatal("plain text must not parse as numbered")
	}
	if _, ok := ParseNumberedLines("     1\tone\nnot numbered\n"); ok {
		t.Fatal("mixed content must not parse as numbered")
	}
}

func TestParseJobResult(t *testing.T) {
	info, ok := ParseJobResult("Job ID: cmd-2\nStatus: completed\nDuration: 32s\nTimeout: 5m0s\nTotal lines: 134\nRecent output:\nok  \tgithub.com/x/pkg\t1.2s\n")
	if !ok || info.ID != "cmd-2" || info.Status != "completed" || info.Duration != "32s" || info.TotalLines != "134" {
		t.Fatalf("got %+v ok=%v", info, ok)
	}
	if info.Output != "ok  \tgithub.com/x/pkg\t1.2s" {
		t.Fatalf("output = %q", info.Output)
	}
	info, ok = ParseJobResult("Job ID: cmd-1\nCommand: cd /x && go build ./...\n    --tags foo\nStatus: running\nDuration: 1m2s\nTimeout: 20m0s\nTotal lines: 0\nRecent output:\n\n(echo started; go build ./...) > /tmp/o 2>&1 &\n")
	if !ok || info.Command != "cd /x && go build ./...\n--tags foo" || info.Status != "running" {
		t.Fatalf("multi-line command: %+v", info)
	}
	blocks, _ := ResultBlocks("wait_command", `{"job_id":"cmd-1"}`, "Job ID: cmd-1\nCommand: cd /x && go build ./...\nStatus: completed\nDuration: 32s\nRecent output:\nok\n", false)
	if len(blocks) != 3 || blocks[1].Kind != BlockCode || blocks[1].Lang != "sh" || blocks[1].Text != "cd /x && go build ./..." {
		t.Fatalf("job command block: %v", blockKinds(blocks))
	}
	if strings.HasPrefix(info.Output, "\n") {
		t.Fatalf("output should not start with a blank line: %q", info.Output)
	}
	info, ok = ParseJobResult("Job ID: cmd-2\nStatus: completed\nDuration: 29s\nTimeout: 30s\nTotal lines: 2\n\nOverseer: output line\n")
	if !ok || info.Output != "Overseer: output line" {
		t.Fatalf("blank-line output: %+v", info)
	}
	if _, ok := ParseJobResult("no job here"); ok {
		t.Fatal("non-job text must not parse")
	}
}

func blockKinds(blocks []PresBlock) string {
	var kinds []string
	for _, b := range blocks {
		switch b.Kind {
		case BlockRich:
			kinds = append(kinds, "rich:"+firstSpanText(b))
		case BlockCode:
			kinds = append(kinds, "code:"+b.Lang)
		case BlockOutput:
			kinds = append(kinds, "output:"+b.PlainText())
		default:
			kinds = append(kinds, b.PlainText())
		}
	}
	return strings.Join(kinds, " | ")
}

func lineText(line []Span) string {
	var sb strings.Builder
	for _, s := range line {
		sb.WriteString(s.Text)
	}
	return sb.String()
}

func firstSpanText(b PresBlock) string {
	if len(b.Lines) == 0 || len(b.Lines[0]) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, s := range b.Lines[0] {
		sb.WriteString(s.Text)
	}
	return sb.String()
}

func TestResultBlocksShellAndJobs(t *testing.T) {
	blocks, ok := ResultBlocks("run_command", `{"command":"git diff"}`, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n", false)
	if !ok || len(blocks) != 1 || blocks[0].Kind != BlockDiff {
		t.Fatalf("diff: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("run_command", `{}`, "line one\nline two\n\n[fallback] note text\n", true)
	// Multi-line output is a panel whose unmarked lines take the error tone; the
	// harness note stays plain muted text.
	if len(blocks) != 2 || blocks[0].Kind != BlockOutput || blocks[0].Lines[0][0].Role != RoleDanger || blocks[1].Kind != BlockText || blocks[1].Tone != RoleMuted || !strings.HasPrefix(blocks[1].Text, "[fallback]") {
		t.Fatalf("notes: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("wait_command", `{"job_id":"cmd-2"}`, "Job ID: cmd-2\nStatus: completed\nDuration: 32s\nTimeout: 5m0s\nTotal lines: 134\nRecent output:\nok  \tpkg\t1.2s\n", false)
	if len(blocks) != 2 || blocks[0].Kind != BlockRich || blocks[1].Kind != BlockText {
		t.Fatalf("job: %v", blockKinds(blocks))
	}
	if got := firstSpanText(blocks[0]); got != "Status  completed   Duration  32s   Lines  134" {
		t.Fatalf("job meta = %q", got)
	}
	if blocks[0].Lines[0][1].Role != RoleSuccess {
		t.Fatalf("completed status should be success role")
	}
}

func TestResultBlocksFileReads(t *testing.T) {
	blocks, ok := ResultBlocks("read_file", `{"path":"/x/internal/tool/labels.go","offset":95,"limit":3}`, "[indent: tab]\n    95\tfunc f() {\n    96\t\treturn\n    97\t}\n", false)
	if !ok || len(blocks) != 1 || blocks[0].Kind != BlockCode || blocks[0].Lang != "go" || blocks[0].Start != 95 {
		t.Fatalf("read_file: %v", blockKinds(blocks))
	}
	if blocks[0].Text != "func f() {\n    return\n}" {
		t.Fatalf("code = %q", blocks[0].Text)
	}
	blocks, _ = ResultBlocks("read_file", `{"path":"/x/notes.md"}`, "# Title\n\njust text\n", false)
	if len(blocks) != 1 || blocks[0].Kind != BlockCode || blocks[0].Lang != "md" {
		t.Fatalf("markdown read: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("read_file", `{"path":"/x/notes.unknownext"}`, "just text\nsecond line\n", false)
	if len(blocks) != 1 || blocks[0].Kind != BlockOutput || blocks[0].PlainText() != "just text\nsecond line" {
		t.Fatalf("plain read: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("read_file", `{"path":"/x/a.go"}`, "Error: file not found", true)
	if len(blocks) != 1 || blocks[0].Tone != RoleDanger {
		t.Fatalf("read error: %v", blockKinds(blocks))
	}
	multi := "[multi_file_read summary] requested=2 succeeded=2 failed=0 skipped=0\n=== FILE: /x/a.go ===\n     1\tpackage a\n=== FILE: /x/b.md ===\n     1\t# Title\n"
	blocks, _ = ResultBlocks("multi_file_read", `{}`, multi, false)
	if len(blocks) != 5 || blocks[0].Kind != BlockRich || blocks[1].Kind != BlockRich || blocks[2].Kind != BlockCode || blocks[2].Lang != "go" ||
		blocks[3].Kind != BlockRich || blocks[4].Kind != BlockCode || blocks[4].Lang != "md" {
		t.Fatalf("multi_file_read: %v", blockKinds(blocks))
	}
	if firstSpanText(blocks[0]) != "summary  2 requested   2 succeeded   0 failed   0 skipped" {
		t.Fatalf("summary = %q", firstSpanText(blocks[0]))
	}
	if firstSpanText(blocks[1]) != "/x/a.go   1 lines" {
		t.Fatalf("segment meta = %q", firstSpanText(blocks[1]))
	}
}

func TestResultBlocksTodoAndAgents(t *testing.T) {
	args := `{"todos":[{"id":"a","content":"Write spec","status":"done"},{"id":"b","content":"Implement","status":"in_progress"},{"id":"c","content":"Test","status":"pending"}]}`
	blocks, _ := ResultBlocks("todo_write", args, "Todos updated (3 total: 1 done, 1 in_progress, 1 pending)\n", false)
	if len(blocks) != 2 || blocks[1].Kind != BlockChecklist || len(blocks[1].Items) != 3 {
		t.Fatalf("todo: %v", blockKinds(blocks))
	}
	if blocks[1].Items[0].Status != CheckDone || blocks[1].Items[1].Status != CheckActive || blocks[1].Items[2].Status != CheckPending {
		t.Fatalf("statuses: %+v", blocks[1].Items)
	}
	blocks, _ = ResultBlocks("wait_agent", `{"agent_id":"sa-3"}`, "  Review tool rendering [completed] (1m2s)\n    ID: sa-3\n    Task: Review the tui2 tool-call rows and fix the remaining defects.\n    Tool calls: 5\n    Phase: done\n", false)
	if len(blocks) != 5 || blocks[0].Kind != BlockRich || blocks[1].Kind != BlockText || blocks[2].Kind != BlockRich || blocks[4].Kind != BlockRich {
		t.Fatalf("wait_agent: %v", blockKinds(blocks))
	}
	if firstSpanText(blocks[0]) != "Review tool rendering  [completed]  (1m2s)" {
		t.Fatalf("title = %q", firstSpanText(blocks[0]))
	}
	if firstSpanText(blocks[2]) != "ID  sa-3" || blocks[2].Lines[0][1].Role != RoleAccent || blocks[1].Text != "Review the tui2 tool-call rows and fix the remaining defects." {
		t.Fatalf("id line = %q", firstSpanText(blocks[1]))
	}
	list := "2 agent run(s):\n\n  Review tool rendering [completed] (1m2s)\n    ID: sa-1\n    Task: a\n    Tool calls: 5\n\n  Write spec [running] (3s)\n    ID: sa-2\n    Task: b\n    Tool calls: 1\n"
	blocks, _ = ResultBlocks("list_agents", `{}`, list, false)
	if len(blocks) != 2 || blocks[1].Kind != BlockTable || len(blocks[1].Table.Rows) != 2 {
		t.Fatalf("list_agents: %v", blockKinds(blocks))
	}
	if r := blocks[1].Table.Rows[0]; r[0] != "sa-1" || r[1] != "completed" || r[2] != "1m2s" || r[3] != "Review tool rendering" {
		t.Fatalf("row = %v", r)
	}
	if blocks[1].Table.CellRoles[0][1] != RoleSuccess || blocks[1].Table.CellRoles[1][1] != RoleWarning {
		t.Fatalf("state roles: %v", blocks[1].Table.CellRoles)
	}
	blocks, _ = ResultBlocks("spawn_agent", `{"task":"x"}`, "Sub-agent spawned with ID: sa-1\nReturn an agent_id to poll with wait_agent.\n", false)
	if len(blocks) != 2 || firstSpanText(blocks[0]) != "ID  sa-1" || blocks[1].Lines[0][0].Role != RoleMuted {
		t.Fatalf("spawn: %v", blockKinds(blocks))
	}
}

func TestResultBlocksLists(t *testing.T) {
	cron := "2 scheduled job(s):\n- cron-1 [recurring, queue-if-busy] */30 * * * * next=2026-12-20T10:00:00+08:00\n- cron-2 [paused] 0 9 * * * next=paused\n"
	blocks, _ := ResultBlocks("cron_list", `{}`, cron, false)
	if len(blocks) != 2 || blocks[0].Lines[0][0].Role != RoleMuted || blocks[1].Kind != BlockTable || len(blocks[1].Table.Rows) != 2 {
		t.Fatalf("cron_list: %v", blockKinds(blocks))
	}
	if r := blocks[1].Table.Rows[0]; r[0] != "cron-1" || r[1] != "recurring, queue-if-busy" || r[2] != "*/30 * * * *" || r[3] != "2026-12-20T10:00:00+08:00" {
		t.Fatalf("cron row = %v", r)
	}
	if blocks[1].Table.CellRoles[1][1] != RoleMuted {
		t.Fatalf("paused should be muted: %v", blocks[1].Table.CellRoles)
	}
	tm := "- tm-1 [idle] coder (last active 2026-12-20T09:00:00+08:00)\n- tm-2 [working] tester (last active 2026-12-20T09:01:00+08:00)\n"
	blocks, _ = ResultBlocks("teammate_list", `{"team_id":"team-1"}`, tm, false)
	if len(blocks) != 1 || len(blocks[0].Table.Rows) != 2 || blocks[0].Table.Rows[0][2] != "coder" || blocks[0].Table.Rows[0][3] != "2026-12-20T09:00:00+08:00" {
		t.Fatalf("teammates: %v", blockKinds(blocks))
	}
	st := "- t-1 [pending] Implement tool row rendering → tm-1\n- t-2 [completed] Write spec → tm-2\n"
	blocks, _ = ResultBlocks("swarm_task_list", `{"team_id":"team-1"}`, st, false)
	if len(blocks) != 1 || blocks[0].Table.Rows[0][2] != "Implement tool row rendering" || blocks[0].Table.Rows[0][3] != "tm-1" || blocks[0].Table.CellRoles[1][1] != RoleSuccess {
		t.Fatalf("swarm tasks: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("task_list", `{}`, "No tasks.\n", false)
	if len(blocks) != 1 || blocks[0].Tone != RoleMuted {
		t.Fatalf("no tasks: %v", blockKinds(blocks))
	}
}

func TestResultBlocksJSONDocuments(t *testing.T) {
	task := `{"ID":"1","Subject":"Implement rendering","Description":"Long description\nspanning lines","Status":"pending","Owner":"","Priority":0,"Blocks":null,"BlockedBy":null,"CreatedAt":"2026-12-20T09:00:00+08:00"}`
	blocks, ok := ResultBlocks("task_create", `{"subject":"x"}`, task, false)
	if !ok || len(blocks) < 4 {
		t.Fatalf("task_create: %v", blockKinds(blocks))
	}
	if firstSpanText(blocks[0]) != "ID  1" || firstSpanText(blocks[1]) != "Status  pending" || firstSpanText(blocks[2]) != "Subject  Implement rendering" {
		t.Fatalf("identity order: %v", blockKinds(blocks[:3]))
	}
	if blocks[1].Lines[0][1].Role != RoleMuted || blocks[2].Lines[0][1].Bold != true {
		t.Fatalf("roles: %+v %+v", blocks[1].Lines[0], blocks[2].Lines[0])
	}
	var hasDesc bool
	for _, b := range blocks {
		if b.Kind == BlockOutput && strings.HasPrefix(b.PlainText(), "Long description") {
			hasDesc = true
		}
	}
	if !hasDesc {
		t.Fatalf("description body missing: %v", blockKinds(blocks))
	}
	ask := `{"status":"submitted","title":"Scope","question_count":1,"answers":[{"id":"q1","title":"Which?","kind":"single","completion_status":"answered","answer_mode":"choice","answered":true,"freeform_text":"","selected":["Option B"]}]}`
	blocks, _ = ResultBlocks("ask_user", `{}`, ask, false)
	if firstSpanText(blocks[0]) != "Status  submitted" || blocks[0].Lines[0][1].Role != RoleSuccess {
		t.Fatalf("ask_user status: %q", firstSpanText(blocks[0]))
	}
	var found bool
	for _, b := range blocks {
		if b.Kind == BlockRich {
			for _, line := range b.Lines {
				if txt := (&PresBlock{Kind: BlockRich, Lines: [][]Span{line}}).PlainText(); strings.Contains(txt, "Which?") {
					found = line[len(line)-1].Text == "Option B" && line[len(line)-1].Role == RoleSuccess
				}
			}
		}
	}
	if !found {
		t.Fatalf("answer line missing: %v", blockKinds(blocks))
	}
	br := `{"summary":"batch_replace: 2 file(s) processed, 2 changed, 0 failed","results":[{"file":"/x/a.go","status":"applied","matches":3},{"file":"/x/b.go","status":"no-match","matches":0}]}`
	blocks, _ = ResultBlocks("batch_replace", `{}`, br, false)
	if blocks[0].Kind != BlockRich || !strings.HasPrefix(firstSpanText(blocks[0]), "Summary  batch_replace") {
		t.Fatalf("summary: %q", firstSpanText(blocks[0]))
	}
	if blocks[1].Kind != BlockTable || blocks[1].Table.Rows[0][0] != "/x/a.go" || blocks[1].Table.CellRoles[0][1] != RoleSuccess {
		t.Fatalf("results table: %v", blockKinds(blocks))
	}
	mw := "✓ /x/a.go (12 bytes)\n✓ /x/b.go (7 bytes)\n"
	blocks, _ = ResultBlocks("multi_file_write", `{}`, mw, false)
	if len(blocks) != 1 || blocks[0].Lines[0][0].Text != "✓ " || blocks[0].Lines[0][0].Role != RoleSuccess {
		t.Fatalf("multi_file_write: %v", blockKinds(blocks))
	}
	blocks, ok = ResultBlocks("file_ops", `{}`, "moved /x/a to /x/b\n", false)
	if ok {
		t.Fatal("non-JSON file_ops should fall back to the generic path")
	}
}

func TestResultBlocksGitSearchListing(t *testing.T) {
	blocks, _ := ResultBlocks("git_status", `{}`, "## main...origin/main [ahead 1]\n M internal/tool/a.go\n?? internal/tool/b.go\n D internal/tool/c.go\nA  internal/tool/d.go\n", false)
	if len(blocks) != 1 || blocks[0].Kind != BlockRich || len(blocks[0].Lines) != 5 {
		t.Fatalf("git_status: %v", blockKinds(blocks))
	}
	if blocks[0].Lines[0][0].Role != RoleMuted || blocks[0].Lines[1][0].Role != RoleWarning || blocks[0].Lines[2][0].Role != RoleAccent ||
		blocks[0].Lines[3][0].Role != RoleDanger || blocks[0].Lines[4][0].Role != RoleSuccess {
		t.Fatalf("porcelain roles: %+v", blocks[0].Lines)
	}
	if blocks[0].Lines[2][1].Text != "internal/tool/b.go" {
		t.Fatalf("path = %q", blocks[0].Lines[2][1].Text)
	}
	blocks, _ = ResultBlocks("git_commit", `{}`, "[main 1a2b3c4] feat: add rendering\n 3 files changed, 10 insertions(+), 1 deletion(-)\n create mode 100644 internal/tool/blocks.go\n[pre-commit] gofmt ok\n", false)
	if blocks[0].Lines[0][0].Role != RoleAccent || !blocks[0].Lines[0][0].Bold || blocks[0].Lines[1][0].Role != RoleMuted || blocks[0].Lines[3][0].Role != RoleMuted {
		t.Fatalf("git_commit roles: %+v", blocks[0].Lines)
	}
	blocks, _ = ResultBlocks("git_diff", `{}`, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n", false)
	if blocks[0].Kind != BlockDiff {
		t.Fatalf("git_diff: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("grep", `{"pattern":"DescribeTool"}`, "internal/tool/labels.go:12:func DescribeTool(name, rawArgs string) ToolLabel {\n", false)
	if len(blocks) != 1 || blocks[0].Lines[0][0].Text != "internal/tool/labels.go" || blocks[0].Lines[0][1].Text != ":12:" || blocks[0].Lines[0][1].Role != RoleAccent {
		t.Fatalf("grep: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("grep", `{}`, "No matches found.\n", false)
	if len(blocks) != 1 || blocks[0].Lines[0][0].Role != RoleMuted {
		t.Fatalf("grep none: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("list_directory", `{"path":"/x"}`, "AGENTS.md  [file] (11817 bytes)\nagent/  [dir]\ndesktop/  [dir]\n", false)
	if len(blocks) != 1 || len(blocks[0].Lines) != 3 || blocks[0].Lines[1][0].Text != "agent/" || blocks[0].Lines[1][0].Role != RoleAccent || !blocks[0].Lines[1][0].Bold {
		t.Fatalf("list_directory: %v", blockKinds(blocks))
	}
	if blocks[0].Lines[0][2].Text != " (11817 bytes)" {
		t.Fatalf("size = %q", blocks[0].Lines[0][2].Text)
	}
}

func TestResultBlocksWebMemoryMisc(t *testing.T) {
	ws := "1. Rich text rendering in terminals\n   URL: https://example.com/a\n   Snippet line one\n   continued here.\n2. Another result\n   URL: https://example.com/b\n   More text\n"
	blocks, _ := ResultBlocks("web_search", `{"query":"x"}`, ws, false)
	if len(blocks) != 1 || len(blocks[0].Lines) != 7 {
		t.Fatalf("web_search: %v (%d lines)", blockKinds(blocks), len(blocks[0].Lines))
	}
	l := blocks[0].Lines
	if l[0][1].Text != "Rich text rendering in terminals" || !l[0][1].Bold || l[1][1].Text != "https://example.com/a" || l[1][1].Role != RoleAccent || !l[1][1].Underline {
		t.Fatalf("web lines: %+v", l[:2])
	}
	if l[2][0].Text != "Snippet line one continued here." || l[3] != nil || l[4][1].Text != "Another result" || l[5][1].Text != "https://example.com/b" || l[6][0].Text != "More text" {
		t.Fatalf("web lines 2-5: %+v", l[2:])
	}
	blocks, _ = ResultBlocks("web_fetch", `{"url":"https://x"}`, "Prompt: summarise\n\n---\n\n# Page\nBody text\n", false)
	if len(blocks) != 1 || blocks[0].Kind != BlockOutput || blocks[0].PlainText() != "# Page\nBody text" {
		t.Fatalf("web_fetch: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("web_fetch", `{"url":"https://x"}`, "HTTP 404: Not Found\n", false)
	if blocks[0].Tone != RoleDanger {
		t.Fatalf("web_fetch error tone: %v", blockKinds(blocks))
	}
	mr := "memory_recall: 2 match(es) for \"build\" (scope: all, limit: 8)\n[project] build-tui2-render-verify-land (updated 2026-12-20T09:00:00Z)\nFixed verify→land process for tui2 render iterations...\n\n[global] release-process (updated 2026-12-18T09:00:00Z)\nRelease flow notes\n"
	blocks, _ = ResultBlocks("memory_recall", `{"query":"build"}`, mr, false)
	if len(blocks) != 5 || blocks[0].Lines[0][0].Role != RoleMuted || blocks[1].Lines[0][1].Text != "build-tui2-render-verify-land" || blocks[1].Lines[0][1].Role != RoleAccent {
		t.Fatalf("memory_recall: %v", blockKinds(blocks))
	}
	if blocks[2].Kind != BlockText || blocks[2].Text != "Fixed verify→land process for tui2 render iterations..." || blocks[3].Lines[0][1].Text != "release-process" {
		t.Fatalf("memory bodies: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("current_time", `{"timezone":"Asia/Shanghai"}`, "Current time: 2026-12-20 09:56:00\nISO 8601: 2026-12-20T09:56:00+08:00\nUnix epoch: 1766188560\nTimezone: Asia/Shanghai (UTC+08:00)\n", false)
	if len(blocks) != 1 || len(blocks[0].Lines) != 4 || firstSpanText(blocks[0]) != "Current time  2026-12-20 09:56:00" {
		t.Fatalf("current_time: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("enter_worktree", `{"name":"w"}`, "Created worktree at /x/.ggcode/worktrees/w (branch: w). Base: main @ 1a2b3c4d.\n", false)
	if len(blocks) != 3 || firstSpanText(blocks[0]) != "Path  /x/.ggcode/worktrees/w" || firstSpanText(blocks[2]) != "Base  main @ 1a2b3c4d" {
		t.Fatalf("worktree: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("cron_get", `{"job_id":"c"}`, "ID: cron-2\nCron: */5 * * * *\nPrompt:\nCheck the CI status\nand report back.\nNext fire: 2026-12-20T10:00:00+08:00\n", false)
	if len(blocks) != 4 || firstSpanText(blocks[0]) != "ID  cron-2" || lineText(blocks[0].Lines[1]) != "Cron  */5 * * * *" || firstSpanText(blocks[1]) != "Prompt" || blocks[2].Kind != BlockOutput || blocks[2].PlainText() != "Check the CI status\nand report back." || firstSpanText(blocks[3]) != "Next fire  2026-12-20T10:00:00+08:00" {
		t.Fatalf("cron_get: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("ci_status", `{"action":"status"}`, "CI PASSED for branch \"main\" (owner/repo)\nWorkflow: CI\nRun ID: 123\n", false)
	if firstSpanText(blocks[0]) != "CI PASSED  branch main  (owner/repo)" || blocks[0].Lines[0][1].Role != RoleSuccess || blocks[1].Lines[0][0].Role != RoleMuted {
		t.Fatalf("ci_status: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("send_message", `{"to":"agent-1"}`, "Mailbox message enqueued for agent-1 (not yet read).\n", false)
	if blocks[0].Tone != RoleMuted {
		t.Fatalf("guidance should be muted: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("teammate_results", `{"team_id":"team-1"}`, "─── coder (tm-1, last active 2026-12-20T09:00:00Z) ───\nImplemented the parser; tests pass.\n\n─── tester (tm-2, last active 2026-12-20T09:01:00Z) ───\nAll green.\n", false)
	if len(blocks) != 4 || blocks[0].Lines[0][0].Text != "coder (tm-1, last active 2026-12-20T09:00:00Z)" || blocks[0].Lines[0][0].Role != RoleMuted || blocks[1].Text != "Implemented the parser; tests pass." || blocks[3].Text != "All green." {
		t.Fatalf("teammate_results: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("lsp_symbols", `{"path":"/x/a.go"}`, "DescribeTool (2) 12:1-14:2\nhumanizeKey (1) 20:1-25:2\n", false)
	if blocks[0].Lines[0][0].Text != "DescribeTool" || blocks[0].Lines[0][0].Role != RoleAccent || blocks[0].Lines[0][1].Text != " (2) " || blocks[0].Lines[0][2].Text != "12:1-14:2" {
		t.Fatalf("lsp: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("sleep", `{"seconds":30}`, "Slept 30s.\n", false)
	if blocks[0].Lines[0][0].Role != RoleMuted {
		t.Fatalf("sleep: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("desktop_control", `{"action":"batch"}`, "1. focus_window: OK\n2. type: OK\n", false)
	if len(blocks) != 1 || blocks[0].Lines[1][2].Role != RoleSuccess {
		t.Fatalf("desktop batch: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("browser", `{"action":"snapshot"}`, "URL: https://example.com\nTitle: Example\nResult:\n@e1 button \"Go\" center (10, 20)\n", false)
	if len(blocks) != 2 || lineText(blocks[0].Lines[0]) != "URL  https://example.com" || lineText(blocks[0].Lines[1]) != "Title  Example" || !blocks[0].Lines[1][1].Bold || blocks[1].Text != "@e1 button \"Go\" center (10, 20)" {
		t.Fatalf("browser: %v", blockKinds(blocks))
	}
}

func TestResultBlocksMCPAndUnknown(t *testing.T) {
	blocks, ok := ResultBlocks("mcp__github__get_me", `{"login":"x"}`, `{"login":"octocat","id":1,"name":"The Octocat","type":"User","site_admin":false,"public_repos":8}`, false)
	if !ok || len(blocks) != 1 || blocks[0].Kind != BlockCode || blocks[0].Lang != "json" {
		t.Fatalf("mcp json: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("mcp__github__get_me", `{}`, "mcp[github]: API Error: 401 Bad credentials (https://docs.github.com/rest)\n", true)
	if blocks[0].Tone != RoleDanger || !strings.HasPrefix(blocks[0].Text, "mcp[github]: API Error") {
		t.Fatalf("mcp error: %v", blockKinds(blocks))
	}
	blocks, _ = ResultBlocks("mcp__x__y", `{}`, "plain text\n", false)
	if blocks[0].Kind != BlockText {
		t.Fatalf("mcp text: %v", blockKinds(blocks))
	}
	if _, ok := ResultBlocks("some_unknown_tool", `{}`, "x\n", false); ok {
		t.Fatal("unknown tools must fall back")
	}
	if _, ok := ResultBlocks("run_command", `{}`, "   \n", false); ok {
		t.Fatal("blank results must fall back")
	}
}

func TestArgBlocksLangAndDiff(t *testing.T) {
	fields := DescribeToolArgs("run_command", `{"command":"cd /x && go build ./... \\\n  --tags foo","description":"Build","timeout":600}`)
	blocks := ArgBlocks(fields)
	if len(blocks) != 3 || blocks[1].Kind != BlockCode || blocks[1].Lang != "sh" || firstSpanText(blocks[2]) != "Timeout  600" {
		t.Fatalf("command blocks: %v", blockKinds(blocks))
	}
	fields = DescribeToolArgs("write_file", `{"path":"/x/main.go","content":"package main\\n\\nfunc main() {}\\n// long enough to exceed the inline limit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"}`)
	blocks = ArgBlocks(fields)
	if blocks[2].Kind != BlockCode || blocks[2].Lang != "go" {
		t.Fatalf("content blocks: %v", blockKinds(blocks))
	}
	fields = DescribeToolArgs("edit_file", `{"file_path":"/x/a.go","old_text":"a","new_text":"b"}`)
	blocks = ArgBlocks(fields)
	for _, b := range blocks {
		if b.Kind == BlockCode {
			t.Fatalf("short fields must not produce code blocks: %v", blockKinds(blocks))
		}
	}
}

// TestArgBlocksProseBodyIsMarkdown: a long prose argument (lanchat
// send_message / report_to_leader `message`, spawn_agent `task`,
// swarm_task_create `description`, cron_create `prompt`, team_review `note`)
// keeps its "Label <dot> <size>" summary line and becomes a markdown block
// with the body verbatim; content keys keep their code block and short
// values stay inline. Mutations: drop Markdown from stringField -> RED (the
// message is a plain BlockText); mark content as prose -> RED.
func TestArgBlocksProseBodyIsMarkdown(t *testing.T) {
	message := "Please:\n\n- render `rows` as markdown\n- keep the **queued** header\n\n```go\nadd(node)\n```"
	for _, key := range []string{"message", "task", "prompt", "note", "question", "description"} {
		raw, _ := json.Marshal(map[string]string{key: message})
		// `description` is the row header for ordinary tools (and dropped there);
		// swarm_task_create has a special label and keeps the contract as a body
		// when a subject names the task (without one it becomes the header).
		tool := "lanchat"
		if key == "description" {
			tool = "swarm_task_create"
			raw, _ = json.Marshal(map[string]string{key: message, "subject": "Render rows as markdown"})
		}
		fields := DescribeToolArgs(tool, string(raw))
		var prose *ArgField
		for i := range fields {
			if fields[i].Markdown {
				prose = &fields[i]
			}
		}
		if prose == nil {
			t.Fatalf("%s: fields = %+v, want a markdown prose field", key, fields)
		}
		blocks := ArgBlocks(fields)
		found := false
		for i, b := range blocks {
			if b.Kind == BlockMarkdown {
				found = i > 0 && blocks[i-1].Kind == BlockRich && b.Text == message && firstSpanText(blocks[i-1]) != ""
			}
		}
		if !found {
			t.Fatalf("%s: blocks = %v, want summary line + markdown body", key, blockKinds(blocks))
		}
	}
	// Content keeps its code treatment; a short prose value stays inline.
	fields := DescribeToolArgs("write_file", `{"path":"/x/main.go","content":"package main\n\nfunc main() {}\n// long enough to exceed the inline limit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"}`)
	for _, f := range fields {
		if f.Markdown {
			t.Fatalf("content must not be prose: %+v", f)
		}
	}
	blocks := ArgBlocks(fields)
	if blocks[len(blocks)-1].Kind != BlockCode {
		t.Fatalf("content blocks: %v", blockKinds(blocks))
	}
	fields = DescribeToolArgs("send_message", `{"to":"tm-2","message":"short note"}`)
	for _, b := range ArgBlocks(fields) {
		if b.Kind == BlockMarkdown {
			t.Fatalf("a short message must stay inline: %v", blockKinds(blocks))
		}
	}
}
