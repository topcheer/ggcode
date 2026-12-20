package tui2

import (
	"strings"
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
)

func spansAllMuted(line []toolpkg.Span) bool {
	for _, sp := range line {
		if sp.Role != toolpkg.RoleMuted {
			return false
		}
	}
	return len(line) > 0
}

// TestWebToolBodySearchResults pins the styled search-result rendering: a
// numbered bold title, an underlined accent URL and the snippet as text, with
// a blank line between results.
func TestWebToolBodySearchResults(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "web_search",
		Args:   `{"query":"x"}`,
		Result: "1. First title\n   URL: https://a.test/1\n   snippet a\n2. Second title\n   URL: https://a.test/2\n   snippet b\n",
	}}
	items := sh.toolBodyItems(e)
	var lines []string
	for _, it := range items {
		if it.kind == toolBodyRich {
			lines = append(lines, it.text)
		}
	}
	want := []string{"Query  x", "1. First title", "   https://a.test/1", "snippet a", "", "2. Second title", "   https://a.test/2", "snippet b"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("search lines = %q", lines)
	}
	urlItem := items[2]
	if urlItem.rich[1].Role != toolpkg.RoleAccent || !urlItem.rich[1].Underline {
		t.Fatalf("url span = %+v", urlItem.rich)
	}
	if !items[1].rich[1].Bold {
		t.Fatalf("title span = %+v", items[1].rich)
	}
}

// TestStructuredResultBodies pins the per-family structured renders: read_file
// code with an offset gutter, todo checklists, job status lines, list tables,
// command diffs and the muted harness-note tail.
func TestStructuredResultBodies(t *testing.T) {
	sh := toolRowTestShell()
	read := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "read_file", Args: `{"path":"/x/a.go","offset":95,"limit":3}`,
		Result: "[indent: tab]\n    95\tfunc f() {\n    96\t\treturn\n    97\t}\n",
	}}
	items := sh.toolBodyItems(read)
	if last := items[len(items)-1]; last.kind != toolBodyCode || last.lang != "go" || last.start != 95 || last.text != "func f() {\n    return\n}" {
		t.Fatalf("read code item = %+v", last)
	}

	todo := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "todo_write",
		Args:   `{"todos":[{"id":"a","content":"done thing","status":"done"},{"id":"b","content":"live thing","status":"in_progress"},{"id":"c","content":"later","status":"pending"}]}`,
		Result: "Todos updated (3 total: 1 done, 1 in_progress, 1 pending)\n",
	}}
	items = sh.toolBodyItems(todo)
	var checks []toolBodyItem
	for _, it := range items {
		if it.kind == toolBodyCheck {
			checks = append(checks, it)
		}
	}
	if len(checks) != 3 || checks[0].check != toolpkg.CheckDone || checks[1].check != toolpkg.CheckActive || checks[2].check != toolpkg.CheckPending {
		t.Fatalf("checklist = %+v", checks)
	}

	job := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "wait_command", Args: `{"job_id":"cmd-2"}`,
		Result: "Job ID: cmd-2\nStatus: completed\nDuration: 32s\nTimeout: 5m0s\nTotal lines: 134\nRecent output:\nok  \tpkg\t1.2s\n\n[Overseer: note]\n",
	}}
	items = sh.toolBodyItems(job)
	// [job_id arg field, "output" label, status line, output text, harness note]
	if items[0].text != "Job ID  cmd-2" || items[1].kind != toolBodyLabel || items[1].text != sh.trUI("output") {
		t.Fatalf("job arg/label = %+v", items[:2])
	}
	if items[2].kind != toolBodyRich || items[2].text != "Status  completed   Duration  32s   Lines  134" || items[2].rich[1].Role != toolpkg.RoleSuccess {
		t.Fatalf("job status line = %+v", items[2])
	}
	if items[3].kind != toolBodyText || items[3].text != "ok  \tpkg\t1.2s" {
		t.Fatalf("job output = %+v", items[3])
	}
	if last := items[len(items)-1]; last.tone != toolBodyToneMuted || !strings.HasPrefix(last.text, "[Overseer:") {
		t.Fatalf("harness note = %+v", last)
	}

	list := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "cron_list", Args: `{}`,
		Result: "2 scheduled job(s):\n- cron-1 [recurring] */30 * * * * next=2026-12-20T10:00:00+08:00\n- cron-2 [paused] 0 9 * * * next=paused\n",
	}}
	items = sh.toolBodyItems(list)
	if len(items) != 2 || items[1].kind != toolBodyTable || items[1].table.Headers[0] != "ID" || items[1].table.CellRoles[1][1] != toolpkg.RoleMuted {
		t.Fatalf("cron table = %+v", items)
	}

	cmd := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "run_command", Args: `{"command":"git diff"}`,
		Result: "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n\n[fallback] harness note\n",
	}}
	items = sh.toolBodyItems(cmd)
	// ["output" label, diff, harness note]
	if items[0].kind != toolBodyLabel || items[1].kind != toolBodyDiff || items[2].tone != toolBodyToneMuted {
		t.Fatalf("command diff + note = %+v", items)
	}

	agent := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "wait_agent", Args: `{"agent_id":"sa-1"}`,
		Result: "  Review rendering [completed] (1m2s)\n    ID: sa-1\n    Task: Review the rows.\n    Tool calls: 5\n    Phase: done\n",
	}}
	items = sh.toolBodyItems(agent)
	// [agent_id arg field, title, task body, ID, tool calls, phase]
	if items[1].kind != toolBodyRich || items[1].text != "Review rendering  [completed]  (1m2s)" || items[1].rich[2].Role != toolpkg.RoleSuccess || items[2].text != "Review the rows." {
		t.Fatalf("agent block = %+v", items)
	}
}

// TestCommandCodeBlock pins the command rendering: a multi-line command is an
// `sh` code block without the leading comment the header carries, and a
// description-headed call keeps the comment because the header lacks it.
func TestCommandCodeBlock(t *testing.T) {
	sh := toolRowTestShell()
	multi := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "run_command", Args: `{"command":"# Build everything\ncd /x && go build ./... \\\n  --tags foo","timeout":600}`,
		Result: "ok\n",
	}}
	items := sh.toolBodyItems(multi)
	if items[0].kind != toolBodyCode || items[0].lang != "sh" || items[0].text != "cd /x && go build ./... \\\n  --tags foo" {
		t.Fatalf("command code block = %+v", items[0])
	}
	if items[1].text != "Timeout  600" {
		t.Fatalf("timeout field = %+v", items[1])
	}
	desc := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "run_command", Args: `{"command":"# Build\ngo build ./...","description":"Build the project"}`, Result: "ok\n",
	}}
	items = sh.toolBodyItems(desc)
	if items[0].kind != toolBodyCode || items[0].text != "# Build\ngo build ./..." {
		t.Fatalf("comment kept when the header is the description: %+v", items[0])
	}
}

// TestStructuredBodiesMeasureAndDraw keeps VirtualList measurement and drawing
// in lockstep: every structured item produces a widget, and the plan height
// equals the sum of the widgets' own measurements at the same width.
func TestStructuredBodiesMeasureAndDraw(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "list_agents", Args: `{}`,
		Result: "2 agent run(s):\n\n  Alpha [completed] (1m2s)\n    ID: sa-1\n    Task: a\n\n  Beta Beta Beta Beta Beta Beta Beta Beta Beta [running] (3s)\n    ID: sa-2\n    Task: b\n",
	}}
	items := sh.toolBodyItems(e)
	for _, cw := range []int{40, 80, 120} {
		total := 0
		drawn := 0
		for i, item := range items {
			h := sh.itemHeight(item, cw)
			if h <= 0 {
				h = item.height(cw)
			}
			total += h
			if sh.addStructuredNode("t.body."+string(rune('0'+i)), item, func(*core.Node) { drawn++ }) {
				continue
			}
			drawn++
		}
		if drawn != len(items) {
			t.Fatalf("cw=%d: drew %d nodes for %d items", cw, drawn, len(items))
		}
		if got := sh.toolBodyHeight(e, cw); got != total {
			t.Fatalf("cw=%d: toolBodyHeight=%d, sum of items=%d", cw, got, total)
		}
	}
	// A narrow width wraps the long title and the table grows taller.
	if sh.toolBodyHeight(e, 40) <= sh.toolBodyHeight(e, 120) {
		t.Fatalf("narrow width should need more lines: %d vs %d", sh.toolBodyHeight(e, 40), sh.toolBodyHeight(e, 120))
	}
}

func TestChecklistGlyphs(t *testing.T) {
	sh := toolRowTestShell()
	if g, role := checkGlyph(toolpkg.CheckDone); g != "[x] " || role != toolpkg.RoleSuccess {
		t.Fatalf("done glyph = %q %v", g, role)
	}
	if g, role := checkGlyph(toolpkg.CheckActive); g != "[>] " || role != toolpkg.RoleWarning {
		t.Fatalf("active glyph = %q %v", g, role)
	}
	w := sh.checkWidget("t.check", toolBodyItem{kind: toolBodyCheck, text: "x", check: toolpkg.CheckPending})
	if w.HeightFor(40) != 1 {
		t.Fatalf("short checklist row height = %d", w.HeightFor(40))
	}
}
