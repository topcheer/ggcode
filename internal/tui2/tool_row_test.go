package tui2

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

func toolRowTestShell() *Shell {
	return &Shell{theme: DefaultTheme()}
}

func TestToolCategoryGlyphsAreDistinct(t *testing.T) {
	categories := []toolpkg.ToolCategory{
		toolpkg.ToolCategoryRead,
		toolpkg.ToolCategoryEdit,
		toolpkg.ToolCategorySearch,
		toolpkg.ToolCategoryCommand,
		toolpkg.ToolCategoryWeb,
		toolpkg.ToolCategoryAgent,
		toolpkg.ToolCategoryGeneric,
	}
	seen := make(map[string]toolpkg.ToolCategory, len(categories))
	for _, c := range categories {
		glyph := toolCategoryGlyph(c)
		if glyph == "" {
			t.Fatalf("category %v has no glyph", c)
		}
		if other, ok := seen[glyph]; ok {
			t.Fatalf("categories %v and %v share glyph %q", other, c, glyph)
		}
		seen[glyph] = c
	}
	want := map[toolpkg.ToolCategory]string{
		toolpkg.ToolCategoryRead:    "\u25a4",
		toolpkg.ToolCategoryEdit:    "\u270e",
		toolpkg.ToolCategorySearch:  "\u2315",
		toolpkg.ToolCategoryCommand: "$",
		toolpkg.ToolCategoryWeb:     "\u25c8",
		toolpkg.ToolCategoryAgent:   "\u25c6",
		toolpkg.ToolCategoryGeneric: "\u25cf",
	}
	for category, glyph := range want {
		if got := toolCategoryGlyph(category); got != glyph {
			t.Fatalf("toolCategoryGlyph(%v) = %q, want %q", category, got, glyph)
		}
	}
}

func TestToolMarkerGlyphPerCategory(t *testing.T) {
	sh := toolRowTestShell()
	cases := []struct {
		name string
		tool string
		want string
	}{
		{"read", "read_file", toolGlyphRead},
		{"edit", "edit_file", toolGlyphEdit},
		{"search", "grep", toolGlyphSearch},
		{"command", "run_command", toolGlyphCommand},
		{"web", "web_fetch", toolGlyphWeb},
		{"agent", "spawn_agent", toolGlyphAgent},
		{"generic", "mcp__unknown__tool", toolGlyphGeneric},
		// State never swaps the glyph: a failed edit keeps the edit glyph.
		{"failed edit", "edit_file", toolGlyphEdit},
	}
	for _, tc := range cases {
		e := &Entry{Kind: EntryTool, Tool: ToolState{Name: tc.tool}}
		if tc.name == "failed edit" {
			e.Tool.IsError = true
		}
		if got := sh.entryMarkerGlyph(e); got != tc.want {
			t.Fatalf("%s: marker glyph = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestToolHeaderSuffixComposition(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		lang string
		tool ToolState
		want string
	}{
		{
			name: "completed with duration",
			tool: ToolState{Name: "run_command", Args: `{"command":"ls -la"}`, Duration: 800 * time.Millisecond, StartedAt: now.Add(-time.Second)},
			want: "ls -la \u00b7 0.8s",
		},
		{
			name: "completed without duration (history)",
			tool: ToolState{Name: "read_file", Args: `{"path":"README.md"}`},
			want: "Read README.md",
		},
		{
			name: "failed wins over duration",
			tool: ToolState{Name: "read_file", Args: `{"path":"README.md"}`, IsError: true, Duration: 2 * time.Second},
			want: "Read README.md \u00b7 failed",
		},
		{
			name: "cancelled",
			tool: ToolState{Name: "run_command", Args: `{"command":"sleep 99"}`, Cancelled: true, Duration: 1500 * time.Millisecond},
			want: "sleep 99 \u00b7 cancelled",
		},
		{
			name: "zh failed localized",
			lang: "zh",
			tool: ToolState{Name: "read_file", Args: `{"path":"README.md"}`, IsError: true, Duration: 2 * time.Second},
			want: "Read README.md \u00b7 失败",
		},
		{
			name: "running with elapsed",
			tool: ToolState{Name: "run_command", Args: `{"command":"go test"}`, Running: true, StartedAt: now.Add(-3 * time.Second)},
			// Elapsed is computed at call time; assert the stable prefix.
			want: "go test \u00b7 running ",
		},
		{
			name: "expanded hides affordance",
			tool: ToolState{Name: "run_command", Args: `{"command":"ls"}`, Expanded: true, Duration: 1200 * time.Millisecond},
			want: "ls \u00b7 1.2s",
		},
		{
			name: "zh localized chrome",
			lang: "zh",
			tool: ToolState{Name: "run_command", Args: `{"command":"ls"}`, Running: true, StartedAt: now.Add(-2 * time.Second)},
			want: "ls \u00b7 运行中 ",
		},
	}
	for _, tc := range cases {
		sh := toolRowTestShell()
		if tc.lang != "" {
			sh.language = tc.lang
		}
		e := &Entry{Kind: EntryTool, Tool: tc.tool}
		got := sh.entryHeader(e)
		if tc.name == "running with elapsed" || tc.name == "zh localized chrome" {
			if !strings.HasPrefix(got, tc.want) {
				t.Fatalf("%s: header = %q, want prefix %q", tc.name, got, tc.want)
			}
			if !strings.Contains(got, "running") && !strings.Contains(got, "运行中") {
				t.Fatalf("%s: header = %q, want running status", tc.name, got)
			}
			continue
		}
		if got != tc.want {
			t.Fatalf("%s: header = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestToolHeaderSpawnKeepsClickAffordance(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:     "spawn_agent",
		Args:     `{"description":"review the diff"}`,
		Result:   "spawned worker with ID: agent-42",
		Duration: time.Second,
	}}
	got := sh.entryHeader(e)
	if !strings.HasSuffix(got, " \u00b7 click") {
		t.Fatalf("spawn header = %q, want trailing ' · click'", got)
	}
	if strings.Contains(got, "click to expand") {
		t.Fatalf("spawn header = %q, must not offer click to expand", got)
	}
}

func TestCollapsedToolRowStaysSingleLineAtNarrowWidth(t *testing.T) {
	sim := newSim(t, 40, 14)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	longPath := "internal/tui2/this/is/a/very/long/path/that/needs/truncation/entry.go"
	sh := New(Options{
		App: app, SessionName: "narrow", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "tool", ToolID: "t1", ToolName: "read_file", ToolArgs: `{"path":"` + longPath + `"}`, ToolResult: "package tui2"},
			{Role: "assistant", Text: "after-marker"},
		},
	})
	startRun(t, app)
	// app.Run re-inits the tcell sim at 80x25; apply the narrow geometry
	// so the truncation assertion really runs at 40 columns.
	resizeSim(t, sim, 40, 14)
	waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.W == 40 })
	text := waitText(t, app, sim, "after-marker")

	// The header stays one truncated line (never wraps); the preview body
	// follows directly and the next entry starts exactly where the row height
	// says it does, so nothing overlaps.
	lw := uiEval(t, app, func() int { return listInnerWidth(sh) })
	want := uiEval(t, app, func() int {
		return 1 + sh.entryBodyHeight(sh.entries[0], sh.contentWidth(lw)) + 1
	})
	if h := uiEval(t, app, func() int { return sh.entryHeight(0, lw) }); h != want {
		t.Fatalf("tool entry height at width 40 = %d, want %d", h, want)
	}
	toolRow := rowContaining(text, toolGlyphRead)
	if toolRow < 0 {
		t.Fatalf("tool row with read glyph missing:\n%s", text)
	}
	if header := strings.Split(text, "\n")[toolRow]; !strings.Contains(header, "\u2026") {
		t.Fatalf("long header should truncate with an ellipsis, got %q", header)
	}
	if nextRow := rowContaining(text, "after-marker"); nextRow != toolRow+want {
		t.Fatalf("next entry at row %d, want %d (header %d + height %d):\n%s", nextRow, toolRow+want, toolRow, want, text)
	}
}

// --- Expanded body tests (US2) ----------------------------------------------

func toolBodyItemTexts(items []toolBodyItem) []string {
	texts := make([]string, 0, len(items))
	for _, item := range items {
		texts = append(texts, item.text)
	}
	return texts
}

func TestEditToolBodyRendersDiffWithCounts(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:     "edit_file",
		Args:     `{"file_path":"a.go","old_text":"old line","new_text":"new line"}`,
		Result:   "updated a.go",
		Expanded: true,
	}}
	items := sh.toolBodyItems(e)
	if len(items) != 2 {
		t.Fatalf("edit body items = %d (%v), want meta+diff", len(items), toolBodyItemTexts(items))
	}
	if items[0].kind != toolBodyMeta || !strings.Contains(items[0].text, "a.go") || !strings.Contains(items[0].text, "+1") || !strings.Contains(items[0].text, "\u22121") {
		t.Fatalf("edit meta = %+v, want path with +1 \u22121 counts", items[0])
	}
	if items[1].kind != toolBodyDiff || !strings.Contains(items[1].text, "- old line") || !strings.Contains(items[1].text, "+ new line") {
		t.Fatalf("edit diff item = %+v", items[1])
	}
	if h := sh.toolBodyHeight(e, 100); h != 1+diffLineCount(items[1].text) {
		t.Fatalf("edit body height = %d, want meta + %d diff lines", h, diffLineCount(items[1].text))
	}
	// The plan is cached and invalidated when the args change.
	if again := sh.toolBodyItems(e); len(again) != 2 {
		t.Fatalf("cached plan changed shape: %v", toolBodyItemTexts(again))
	}
	e.Tool.Args = `{"file_path":"a.go","old_text":"one","new_text":"two"}`
	if len(sh.toolBodyItems(e)) != 2 {
		t.Fatalf("plan not rebuilt after args change")
	}
}

func TestMultiFileEditDiffIsSegmentedPerFile(t *testing.T) {
	sh := toolRowTestShell()
	args := `{"files":[{"path":"a.go","edits":[{"old_text":"alpha","new_text":"ALPHA"}]},{"path":"b.go","edits":[{"old_text":"beta","new_text":"BETA"}]}]}`
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "multi_file_edit", Args: args, Result: "ok"}}
	items := sh.toolBodyItems(e)
	if len(items) != 2 || items[1].kind != toolBodyDiff {
		t.Fatalf("multi-file edit body = %v", toolBodyItemTexts(items))
	}
	for _, want := range []string{"--- a.go", "--- b.go", "+ ALPHA", "+ BETA"} {
		if !strings.Contains(items[1].text, want) {
			t.Fatalf("multi-file diff missing %q:\n%s", want, items[1].text)
		}
	}
}

func TestEditToolBodyKeepsErrorResult(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:    "edit_file",
		Args:    `{"file_path":"a.go","old_text":"old","new_text":"new"}`,
		Result:  "old_text not found",
		IsError: true,
	}}
	items := sh.toolBodyItems(e)
	if items[0].kind != toolBodyMeta {
		t.Fatalf("failed edit first item = %+v, want meta", items[0])
	}
	if items[1].kind != toolBodyDiff {
		t.Fatalf("failed edit second item = %+v, want diff", items[1])
	}
	if items[len(items)-1].kind != toolBodyText || !strings.Contains(items[len(items)-1].text, "old_text not found") {
		t.Fatalf("failed edit lost the error result: %v", toolBodyItemTexts(items))
	}
	if items[len(items)-1].tone != toolBodyToneDanger {
		t.Fatalf("failed edit result tone = %v, want danger", items[len(items)-1].tone)
	}
}

func TestCommandToolBodyShowsOutputAndExitStatus(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:    "run_command",
		Args:    `{"command":"missing-cmd --flag"}`,
		Result:  "some output\nCommand failed: exit status 127\n[Exit Code] 127: command not found",
		IsError: true,
	}}
	items := sh.toolBodyItems(e)
	texts := toolBodyItemTexts(items)
	// A single-line command is already the row header; the body does not repeat it.
	if got := sh.entryHeader(e); !strings.Contains(got, "missing-cmd --flag") {
		t.Fatalf("header = %q, want the command line", got)
	}
	if !strings.Contains(texts[0], sh.trUI("exit status")) || !strings.Contains(texts[0], "127") {
		t.Fatalf("command exit meta = %q, want exit status 127", texts[0])
	}
	if items[0].tone != toolBodyToneDanger {
		t.Fatalf("nonzero exit tone = %v, want danger", items[0].tone)
	}
	hasOutputLabel := false
	hasOutputText := false
	for _, item := range items {
		if item.kind == toolBodyLabel && item.text == sh.trUI("output") {
			hasOutputLabel = true
		}
		// Multi-line output renders as a panel; single-line output as text.
		if (item.kind == toolBodyText || item.kind == toolBodyOutput) && strings.Contains(item.text, "some output") {
			hasOutputText = true
		}
	}
	if !hasOutputLabel || !hasOutputText {
		t.Fatalf("command body missing output section: %v", texts)
	}
}

func TestCommandToolBodyWithoutExitCodeDoesNotFabricateZero(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "run_command",
		Args:   `{"command":"echo hi"}`,
		Result: "hi\n",
	}}
	for _, item := range sh.toolBodyItems(e) {
		if strings.Contains(item.text, sh.trUI("exit status")) {
			t.Fatalf("body fabricated an exit status: %+v", item)
		}
	}
}

func TestCommandToolBodyEmptyOutputShowsPlaceholder(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "run_command", Args: `{"command":"true"}`, Result: ""}}
	items := sh.toolBodyItems(e)
	last := items[len(items)-1]
	if last.kind != toolBodyText || last.text != sh.trUI("no output") || last.tone != toolBodyToneMuted {
		t.Fatalf("empty command output item = %+v, want muted 'no output'", last)
	}
}

func TestSearchToolBodySummarizesHitsAndZeroHits(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "grep",
		Args:   `{"pattern":"needle"}`,
		Result: "a.go:12: needle here\nb.go:4: needle there\nb.go:9: needle again\n",
	}}
	items := sh.toolBodyItems(e)
	if !strings.Contains(items[0].text, "3") || !strings.Contains(items[0].text, "2") {
		t.Fatalf("search meta = %q, want 3 matches · 2 files", items[0].text)
	}
	if !strings.Contains(items[0].text, sh.trUI("matches")) || !strings.Contains(items[0].text, sh.trUI("files")) {
		t.Fatalf("search meta = %q, want localized labels", items[0].text)
	}
	// Hits are styled lines: muted path, accent line number, verbatim content.
	if items[1].kind != toolBodyRich || items[1].text != "a.go:12: needle here" || items[1].rich[1].Role != toolpkg.RoleAccent {
		t.Fatalf("search hits = %+v", items[1])
	}
	if len(items) != 4 || items[3].text != "b.go:9: needle again" {
		t.Fatalf("one styled line per hit: %v", toolBodyItemTexts(items))
	}

	zero := &Entry{Kind: EntryTool, Tool: ToolState{Name: "grep", Args: `{"pattern":"absent"}`, Result: "No matches found"}}
	zeroItems := sh.toolBodyItems(zero)
	if !strings.Contains(zeroItems[0].text, sh.trUI("no matches")) {
		t.Fatalf("zero-hit meta = %q, want explicit no-matches hint", zeroItems[0].text)
	}
	if strings.Contains(zeroItems[0].text, "1 "+sh.trUI("matches")) {
		t.Fatalf("zero-hit notice counted as a match: %q", zeroItems[0].text)
	}

	empty := &Entry{Kind: EntryTool, Tool: ToolState{Name: "grep", Args: `{"pattern":"absent"}`}}
	emptyItems := sh.toolBodyItems(empty)
	if !strings.Contains(emptyItems[0].text, sh.trUI("no matches")) {
		t.Fatalf("empty search meta = %q, want no-matches hint", emptyItems[0].text)
	}
}

func TestReadToolBodyMetaAndContent(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "read_file",
		Args:   `{"path":"README.md"}`,
		Result: "line one\nline two\nline three\n",
	}}
	items := sh.toolBodyItems(e)
	if len(items) != 2 {
		t.Fatalf("read body items = %v", toolBodyItemTexts(items))
	}
	if !strings.Contains(items[0].text, "README.md") || !strings.Contains(items[0].text, "3") || !strings.Contains(items[0].text, sh.trUI("lines")) {
		t.Fatalf("read meta = %q, want path · 3 lines", items[0].text)
	}
	// Unnumbered file content is a code block in the file's language.
	if items[1].kind != toolBodyCode || items[1].lang != "md" || !strings.Contains(items[1].text, "line two") {
		t.Fatalf("read content item = %+v", items[1])
	}

	running := &Entry{Kind: EntryTool, Tool: ToolState{Name: "read_file", Args: `{"path":"x.go"}`, Running: true}}
	runningItems := sh.toolBodyItems(running)
	last := runningItems[len(runningItems)-1]
	if last.text != sh.trUI("waiting for result…") || last.tone != toolBodyToneMuted {
		t.Fatalf("running read item = %+v, want waiting placeholder", last)
	}
}

func TestGenericToolBodyRendersArgFieldsAndResult(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "mcp__custom__thing",
		Args:   `{"alpha":1,"beta":"x"}`,
		Result: "custom payload",
	}}
	items := sh.toolBodyItems(e)
	texts := toolBodyItemTexts(items)
	if len(items) != 4 {
		t.Fatalf("generic body items = %v, want two arg fields + result label/text", texts)
	}
	if items[0].kind != toolBodyRich || items[0].text != "Alpha  1" || items[0].rich[1].Role != toolpkg.RoleText || items[0].rich[0].Role != toolpkg.RoleMuted {
		t.Fatalf("generic arg field = %+v", items[0])
	}
	if items[1].kind != toolBodyRich || items[1].text != "Beta  x" {
		t.Fatalf("generic arg field = %+v", items[1])
	}
	if items[2].kind != toolBodyLabel || items[2].text != sh.trUI("result") {
		t.Fatalf("generic result label = %+v", items[2])
	}
	if !strings.Contains(texts[3], "custom payload") {
		t.Fatalf("generic result text = %q", texts[3])
	}
	// No args yet (streaming): the affordance line, then the muted placeholder.
	pending := &Entry{Kind: EntryTool, Tool: ToolState{Name: "mcp__custom__thing", Running: true}}
	pendingItems := sh.toolBodyItems(pending)
	if len(pendingItems) != 2 || pendingItems[0].kind != toolBodyActions || pendingItems[1].text != sh.trUI("waiting for result…") {
		t.Fatalf("pending generic body = %v", toolBodyItemTexts(pendingItems))
	}
}

// TestGenericToolBodyLongAndNestedArgs pins the data-driven argument
// presentation for MCP/plugin tools: labelled fields in call order, long
// text as summary + body, short lists inline, nested values as indented JSON,
// empty/false values dropped, and the header naming tool and server.
func TestGenericToolBodyLongAndNestedArgs(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "mcp__github__create_issue",
		Args:   `{"title":"tool rows lose args","body":"line one\nline two","labels":["bug","tui"],"assignees":[],"dry_run":false,"filter":{"state":"open"}}`,
		Result: `{"number":6126,"url":"https://example.test/6126"}`,
	}}
	items := sh.toolBodyItems(e)
	joined := strings.Join(toolBodyItemTexts(items), "\n")
	for _, want := range []string{
		"Title  tool rows lose args",
		"Body  \u00b7  17 B \u00b7 2 lines",
		"line two",
		"Labels  bug, tui",
		"Filter  \u00b7  object \u00b7 1 key(s)",
		"{\n  \"state\": \"open\"\n}",
		"{\n  \"number\": 6126,\n  \"url\": \"https://example.test/6126\"\n}",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("generic body missing %q:\n%s", want, joined)
		}
	}
	for _, unwanted := range []string{"assignees", "dry_run", "\"title\""} {
		if strings.Contains(joined, unwanted) {
			t.Fatalf("generic body leaked %q:\n%s", unwanted, joined)
		}
	}
	// Long text bodies are regular text under a muted summary line; nested
	// values and JSON results are highlighted code blocks.
	if items[2].kind != toolBodyText || !spansAllMuted(items[1].rich) || items[5].kind != toolBodyCode || items[5].lang != "json" || items[6].kind != toolBodyCode || items[6].lang != "json" {
		t.Fatalf("body item shape = %+v", items)
	}
	if got := sh.entryHeader(e); !strings.Contains(got, "Create Issue \u00b7 github") {
		t.Fatalf("mcp header = %q, want tool \u00b7 server", got)
	}
}

// TestCategoryBodiesSurfaceSecondaryArgs pins that category rows add the
// arguments their header/meta line does not show yet (flags, limits, scopes)
// without repeating the primary target.
func TestCategoryBodiesSurfaceSecondaryArgs(t *testing.T) {
	sh := toolRowTestShell()
	cases := []struct {
		name, tool, args, result string
		want, hidden             []string
	}{
		{"grep flags", "grep", `{"pattern":"needle","type":"go","after":3,"ignore_case":true,"head_limit":50,"output_mode":"content"}`, "a.go:1: needle",
			[]string{"Type  go", "After  3", "Ignore case", "Limit  50", "Mode  content"}, []string{"Pattern  needle"}},
		{"read window", "read_file", `{"path":"a.go","offset":120,"limit":50}`, "one\ntwo",
			[]string{"Offset  120", "Limit  50"}, []string{"Path  a.go"}},
		{"edit flags", "edit_file", `{"file_path":"a.go","old_text":"x","new_text":"y","replace_all":true}`, "ok",
			[]string{"Replace all"}, []string{"Old text", "File  a.go"}},
		{"command options", "run_command", `{"command":"sleep 1","description":"Wait","timeout":30,"detach":true}`, "ok",
			[]string{"Timeout  30", "Detach"}, []string{"Command  sleep 1", "Wait"}},
		{"browser action", "browser", `{"action":"navigate","url":"https://example.com","wait_for":"#app"}`, "loaded",
			[]string{"Action  navigate", "URL  https://example.com", "Wait for  #app"}, nil},
	}
	for _, tc := range cases {
		e := &Entry{Kind: EntryTool, Tool: ToolState{Name: tc.tool, Args: tc.args, Result: tc.result}}
		joined := strings.Join(toolBodyItemTexts(sh.toolBodyItems(e)), "\n")
		for _, want := range tc.want {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s: body missing %q:\n%s", tc.name, want, joined)
			}
		}
		for _, hidden := range tc.hidden {
			if strings.Contains(joined, hidden) {
				t.Fatalf("%s: body repeated %q:\n%s", tc.name, hidden, joined)
			}
		}
	}
}

func TestUnknownJSONResultIsIndented(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "mcp__x__y", Args: `{"q":1}`, Result: `{"items":[1,2],"ok":true}`}}
	joined := strings.Join(toolBodyItemTexts(sh.toolBodyItems(e)), "\n")
	if !strings.Contains(joined, "{\n  \"items\": [\n    1,\n    2\n  ],\n  \"ok\": true\n}") {
		t.Fatalf("json result not indented:\n%s", joined)
	}
	plain := &Entry{Kind: EntryTool, Tool: ToolState{Name: "mcp__x__y", Args: `{"q":1}`, Result: "hello\nworld"}}
	if got := strings.Join(toolBodyItemTexts(sh.toolBodyItems(plain)), "\n"); !strings.Contains(got, "hello\nworld") {
		t.Fatalf("plain result changed:\n%s", got)
	}
}

func TestWebToolBodyFirstLineMeta(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name:   "web_fetch",
		Args:   `{"url":"https://example.com"}`,
		Result: "200 OK\nbody line 1\nbody line 2",
	}}
	items := sh.toolBodyItems(e)
	if len(items) != 2 || items[0].kind != toolBodyRich || items[0].text != "URL  https://example.com" {
		t.Fatalf("web body = %v, want url field", toolBodyItemTexts(items))
	}
	// Multi-line page text is an output panel (no label: the panel separates itself).
	if items[1].kind != toolBodyOutput || items[1].text != "200 OK\nbody line 1\nbody line 2" || len(items[1].lines) != 3 {
		t.Fatalf("web body = %+v", items[1])
	}
}

func TestToolBodyMetaExtractionHelpers(t *testing.T) {
	if got := toolPathFromArgs(`{"files":[{"path":"/tmp/a.go"},{"path":"/tmp/b.go"}]}`); got != "/tmp/a.go" {
		t.Fatalf("multi_file_read path = %q", got)
	}
	if got := toolPathFromArgs(`{"directory":"src"}`); got != "src" {
		t.Fatalf("list_directory path = %q", got)
	}
	if got := toolCommandFromArgs(`{"command":"line one\nline two"}`); got != "line one line two" {
		t.Fatalf("command compaction = %q", got)
	}
	if added, removed := toolDiffStat("--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n+extra"); added != 2 || removed != 1 {
		t.Fatalf("diff stat = +%d -%d, want +2 -1", added, removed)
	}
	if status, ok := toolExitStatus("boom\nCommand failed: exit status 2"); !ok || status != 2 {
		t.Fatalf("exit status = %d %v, want 2", status, ok)
	}
	if _, ok := toolExitStatus("all good"); ok {
		t.Fatal("exit status parsed from a clean result")
	}
	if got := diffLineCount("a\nb\n"); got != 2 {
		t.Fatalf("diffLineCount = %d, want 2", got)
	}
	if got := diffLineCount(""); got != 0 {
		t.Fatalf("diffLineCount(empty) = %d, want 0", got)
	}
}

func TestFormatToolDuration(t *testing.T) {
	cases := []struct {
		name string
		d    time.Duration
		want string
	}{
		{"zero", 0, ""},
		{"negative", -time.Second, ""},
		{"tiny below display precision", 3 * time.Millisecond, "<0.1s"},
		{"just under floor", 99 * time.Millisecond, "<0.1s"},
		{"floor boundary", 100 * time.Millisecond, "0.1s"},
		{"sub-second", 400 * time.Millisecond, "0.4s"},
		{"seconds", 1200 * time.Millisecond, "1.2s"},
		{"ten seconds", 10 * time.Second, "10s"},
		{"twelve seconds", 12 * time.Second, "12s"},
		{"minute", 72 * time.Second, "1m12s"},
		{"minute exact", time.Minute, "1m0s"},
	}
	for _, tc := range cases {
		if got := formatToolDuration(tc.d); got != tc.want {
			t.Fatalf("%s: formatToolDuration(%v) = %q, want %q", tc.name, tc.d, got, tc.want)
		}
	}
}

// --- Height/draw consistency and expand/collapse simulation (US2) -----------

// listInnerWidth returns the width VirtualList measures rows at.
func listInnerWidth(sh *Shell) int {
	if sh.list == nil || sh.list.Node == nil {
		return 0
	}
	inner := sh.list.Node.Bounds.Inset(sh.list.Node.Style.Padding)
	return inner.W
}

// expandedToolEntry builds a completed, expanded tool row for simulations.
func expandedToolEntry(tool ToolState) *Entry {
	tool.Expanded = true
	return &Entry{Kind: EntryTool, Tool: tool, Done: true}
}

func TestExpandedToolBodyHeightMatchesRenderedLines(t *testing.T) {
	longContent := strings.Repeat("wrapped content token ", 12) + "\nsecond paragraph " + strings.Repeat("more words ", 8)
	for _, width := range []int{150, 84} {
		// app.Run re-inits the tcell sim at 80x25, so the requested geometry
		// has to be applied after startRun (see resizeSim). 72 rows keep both
		// expanded rows and the tail on screen at the narrowest width once the
		// 36-cell right sidebar is subtracted from the transcript.
		sim := newSim(t, width, 72)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		sh := New(Options{App: app, SessionName: "body-height", Backend: &fakeBackend{}})
		startRun(t, app)
		waitText(t, app, sim, "Ask a question")
		resizeSim(t, sim, width, 72)
		waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.W == width })

		uiEval(t, app, func() bool {
			sh.appendEntry(expandedToolEntry(ToolState{
				Name: "edit_file", Args: `{"file_path":"a.go","old_text":"old line","new_text":"new line"}`, Result: "ok",
			}), false)
			sh.appendEntry(expandedToolEntry(ToolState{
				Name: "read_file", Args: `{"path":"big.txt"}`, Result: longContent,
			}), false)
			sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "tail-marker", Done: true}, true)
			return true
		})
		text := waitText(t, app, sim, "tail-marker")
		if !strings.Contains(text, "+ new line") {
			t.Fatalf("width %d: edit diff not rendered:\n%s", width, text)
		}

		editHeader := rowContaining(text, "Edit a.go")
		readHeader := rowContaining(text, "Read big.txt")
		tailRow := rowContaining(text, "tail-marker")
		if editHeader < 0 || readHeader < 0 || tailRow < 0 {
			diag := uiEval(t, app, func() string {
				w, h := sim.Size()
				heights := make([]string, 0, len(sh.entries))
				for i := range sh.entries {
					heights = append(heights, fmt.Sprintf("%d", sh.entryHeight(i, sh.contentWidth(listInnerWidth(sh)))))
				}
				return fmt.Sprintf("sim=%dx%d list.h=%d offset=%d maxOffset=%d heights=%v",
					w, h, sh.list.Node.Bounds.H, sh.list.Offset(), sh.list.MaxOffset(), heights)
			})
			t.Fatalf("width %d: rows missing (edit %d read %d tail %d; %s):\n%s", width, editHeader, readHeader, tailRow, diag, text)
		}

		lw := uiEval(t, app, func() int { return listInnerWidth(sh) })
		wantEdit := uiEval(t, app, func() int {
			return sh.entryBodyHeight(sh.entries[0], sh.contentWidth(lw))
		})
		wantRead := uiEval(t, app, func() int {
			return sh.entryBodyHeight(sh.entries[1], sh.contentWidth(lw))
		})
		// Header row + body + one blank spacer separate two entries.
		if got := readHeader - editHeader - 2; got != wantEdit {
			t.Fatalf("width %d: rendered edit body rows = %d, plan height = %d:\n%s", width, got, wantEdit, text)
		}
		if got := tailRow - readHeader - 2; got != wantRead {
			t.Fatalf("width %d: rendered read body rows = %d, plan height = %d:\n%s", width, got, wantRead, text)
		}
	}
}

// cellStyleAt returns the style of the first cell of substr on screen row y.
func cellStyleAt(sim tcell.SimulationScreen, y int, substr string) (tcell.Style, bool) {
	w, _ := sim.Size()
	var b strings.Builder
	for x := 0; x < w; x++ {
		r, _, _, _ := sim.GetContent(x, y)
		if r == 0 {
			r = ' '
		}
		b.WriteRune(r)
	}
	idx := strings.Index(b.String(), substr)
	if idx < 0 {
		return tcell.Style{}, false
	}
	_, _, style, _ := sim.GetContent(idx, y)
	return style, true
}

func TestExpandedEditDiffColorsAddAndDelDifferently(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "diff-colors", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool {
		sh.appendEntry(expandedToolEntry(ToolState{
			Name: "edit_file", Args: `{"file_path":"a.go","old_text":"old line","new_text":"new line"}`, Result: "ok",
		}), true)
		return true
	})
	text := waitText(t, app, sim, "+ new line")
	addRow := rowContaining(text, "+ new line")
	delRow := rowContaining(text, "- old line")
	if addRow < 0 || delRow < 0 {
		t.Fatalf("diff rows missing:\n%s", text)
	}
	addStyle, ok := cellStyleAt(sim, addRow, "+ new line")
	if !ok {
		t.Fatalf("could not read add row style:\n%s", text)
	}
	delStyle, ok := cellStyleAt(sim, delRow, "- old line")
	if !ok {
		t.Fatalf("could not read del row style:\n%s", text)
	}
	if addStyle == delStyle {
		t.Fatalf("add and del rows share style %v, want distinct colors", addStyle)
	}
}

func TestToolRowsExpandAndCollapseWithoutOverlap(t *testing.T) {
	sim := newSim(t, 120, 90)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "expand-sim", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeSim(t, sim, 120, 90)
	waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.H == 90 })

	// Every body is longer than the 12-line preview, so its last line only
	// shows once the row is expanded.
	var oldText, newText, output, hits strings.Builder
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&oldText, "old line %02d\n", i)
		fmt.Fprintf(&newText, "new line %02d\n", i)
		fmt.Fprintf(&output, "out-%02d\n", i)
		fmt.Fprintf(&hits, "a.go:%d: hit-%02d\n", i, i)
	}
	editArgs, _ := json.Marshal(map[string]string{"file_path": "a.go", "old_text": oldText.String(), "new_text": newText.String()})
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
			Name: "edit_file", Args: string(editArgs), Result: "ok",
		}}, false)
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
			Name: "run_command", Args: `{"command":"echo hi","description":"Run echo"}`, Result: output.String(),
		}}, false)
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
			Name: "grep", Args: `{"pattern":"needle"}`, Result: hits.String(),
		}}, false)
		sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "tail-marker", Done: true}, true)
		return true
	})
	text := waitText(t, app, sim, "tail-marker")
	headers := []string{"Edit a.go", "Run echo", "Search needle"}
	startY := make(map[string]int, len(headers))
	for _, h := range headers {
		y := rowContaining(text, h)
		if y < 0 {
			t.Fatalf("header %q missing:\n%s", h, text)
		}
		startY[h] = y
	}
	bodyMarkers := []string{"+ new line 15", "out-15", "hit-15"}
	for i, marker := range bodyMarkers {
		if rowContaining(text, marker) >= 0 {
			t.Fatalf("%s: tail %q visible before expanding:\n%s", headers[i], marker, text)
		}
		if !strings.Contains(strings.Split(text, "\n")[startY[headers[i]]], "+") {
			t.Fatalf("%s: collapsed header should advertise hidden lines:\n%s", headers[i], text)
		}
	}

	// Expand every row in order. Rows above must keep their position (the
	// list is not scrolled), and each header must appear exactly once.
	for i, header := range headers {
		y := rowContaining(text, header)
		if y < 0 {
			t.Fatalf("header %q went missing before click:\n%s", header, text)
		}
		clickCell(t, sim, 40, y)
		text = waitText(t, app, sim, bodyMarkers[i])
		if got := uiEval(t, app, func() int { return sh.list.Offset() }); got != 0 {
			t.Fatalf("%s: list scrolled to %d after expanding", header, got)
		}
		if y0 := rowContaining(text, headers[0]); y0 != startY[headers[0]] {
			t.Fatalf("%s: first header moved from %d to %d:\n%s", header, startY[headers[0]], y0, text)
		}
		for _, h := range headers {
			count := 0
			for _, line := range strings.Split(text, "\n") {
				if strings.Contains(line, h) {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("%s: header %q rendered %d times:\n%s", header, h, count, text)
			}
		}
	}

	// Collapse them again in reverse order; bodies disappear and the layout
	// returns to its starting shape.
	for i := len(headers) - 1; i >= 0; i-- {
		header := headers[i]
		y := rowContaining(text, header)
		if y < 0 {
			t.Fatalf("header %q missing while collapsing:\n%s", header, text)
		}
		clickCell(t, sim, 40, y)
		text = waitNoText(t, app, sim, bodyMarkers[i])
	}
	if y := rowContaining(text, headers[0]); y != startY[headers[0]] {
		t.Fatalf("first header ended at %d, want %d after collapse:\n%s", y, startY[headers[0]], text)
	}
}

// --- Status/duration/affordance (US3) ---------------------------------------

func TestToolResultFreezesMeasuredDuration(t *testing.T) {
	sim := newSim(t, 110, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"build"}`)},
		})
		time.Sleep(150 * time.Millisecond)
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "run_command"},
			Result: "ok",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "duration", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "build it")

	waitForUI(t, app, "tool row finished with duration", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				return !e.Tool.Running && e.Tool.Duration >= 100*time.Millisecond && !e.Tool.StartedAt.IsZero() && !e.Tool.Cancelled
			}
		}
		return false
	})
	var entry *Entry
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				entry = e
			}
		}
		return true
	})
	if entry == nil {
		t.Fatal("tool entry missing")
	}
	want := formatToolDuration(entry.Tool.Duration)
	if want == "" {
		t.Fatalf("duration %v formatted empty", entry.Tool.Duration)
	}
	text := waitText(t, app, sim, want)
	header := uiEval(t, app, func() string { return sh.entryHeader(entry) })
	if !strings.Contains(header, want) {
		t.Fatalf("header %q missing duration %q", header, want)
	}
	if strings.Contains(header, "running") {
		t.Fatalf("finished row still renders as running: %q", header)
	}
	if !strings.Contains(text, "build") {
		t.Fatalf("tool row missing from screen:\n%s", text)
	}
}

func TestElapsedTickerUpdatesRunningRow(t *testing.T) {
	sim := newSim(t, 110, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"slow build"}`)},
		})
		select {
		case <-time.After(700 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "run_command"},
			Result: "done",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "elapsed", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// 40ms ticks keep the test fast while still exercising the real ticker
	// path (production keeps the 1s default).
	uiEval(t, app, func() bool { sh.elapsedTickInterval = 40 * time.Millisecond; return true })
	typeAndEnter(sim, "slow run")

	// The ticker must refresh the visible row, so the screen (not just the
	// computed header) gains the elapsed suffix.
	waitText(t, app, sim, "running 0.")
	waitForUI(t, app, "tool finished", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				return !e.Tool.Running && e.Tool.Duration > 0
			}
		}
		return false
	})
}

func TestTurnCancelMarksRunningToolCancelled(t *testing.T) {
	sim := newSim(t, 110, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"long job"}`)},
		})
		<-ctx.Done()
		return ctx.Err()
	}
	sh := New(Options{App: app, SessionName: "cancel-tool", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "start the job")
	waitForUI(t, app, "tool running", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				return e.Tool.Running && !e.Tool.StartedAt.IsZero()
			}
		}
		return false
	})
	time.Sleep(120 * time.Millisecond)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Press Esc or Ctrl+C again to stop")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitText(t, app, sim, "Cancelled")
	waitForUI(t, app, "turn finished", func() bool { return !sh.running })

	var entry *Entry
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				entry = e
			}
		}
		return true
	})
	if entry == nil {
		t.Fatal("tool entry missing after cancel")
	}
	if entry.Tool.Running {
		t.Fatal("cancelled tool still marked running")
	}
	if !entry.Tool.Cancelled {
		t.Fatal("still-running tool was not marked cancelled")
	}
	if entry.Tool.Duration < 100*time.Millisecond {
		t.Fatalf("cancelled tool duration = %v, want the frozen elapsed time", entry.Tool.Duration)
	}
	header := uiEval(t, app, func() string { return sh.entryHeader(entry) })
	if !strings.Contains(header, "cancelled") {
		t.Fatalf("cancelled header = %q", header)
	}
	if strings.Contains(header, "running") {
		t.Fatalf("cancelled header still says running: %q", header)
	}
	if got := uiEval(t, app, func() core.Color { return sh.entryRoleColor(entry) }); got != sh.theme.Muted {
		t.Fatalf("cancelled row color = %v, want muted", got)
	}
	if got := uiEval(t, app, func() string { return sh.entryMarkerGlyph(entry) }); got != toolGlyphCommand {
		t.Fatalf("cancelled command glyph = %q, want %q", got, toolGlyphCommand)
	}
}

func TestCollapsedRowsExposeExpandAffordance(t *testing.T) {
	// Tall enough that the expanded 20-line row keeps its header on screen
	// (app.Run re-inits the tcell sim at 80x25, so reapply the geometry).
	sim := newSim(t, 110, 50)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "affordance", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	resizeSim(t, sim, 110, 50)
	waitForUI(t, app, "terminal resized", func() bool { return app.Root().Bounds.H == 50 })

	var body strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&body, "line-%02d\n", i)
	}
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
			Name: "read_file", Args: `{"path":"README.md"}`, Result: body.String(),
		}}, false)
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{
			Name:   "spawn_agent",
			Args:   `{"description":"worker"}`,
			Result: "spawned worker with ID: agent-7",
		}}, true)
		return true
	})
	// A body longer than the preview advertises the hidden lines with the
	// compact "+N lines · click" suffix (never "click to expand"); a spawn row
	// keeps only its own "click" affordance because it opens the agent panel.
	text := waitText(t, app, sim, "Read README.md")
	if strings.Contains(text, "click to expand") {
		t.Fatalf("collapsed tool row must not repeat the expand hint:\n%s", text)
	}
	y := rowContaining(text, "Read README.md")
	if y < 0 {
		t.Fatalf("read header missing:\n%s", text)
	}
	// The sidebar border shares the screen row, so match within the line.
	readLine := strings.Split(text, "\n")[y]
	if !strings.Contains(readLine, " \u00b7 +") || !strings.Contains(readLine, " lines \u00b7 click") {
		t.Fatalf("collapsed read header should end with '+N lines · click':\n%s", text)
	}
	if rowContaining(text, "line-20") >= 0 {
		t.Fatalf("tail of a long body must stay behind the preview:\n%s", text)
	}
	spawnY := rowContaining(text, "worker")
	if spawnY < 0 {
		t.Fatalf("spawn header missing:\n%s", text)
	}
	spawnLine := strings.Split(text, "\n")[spawnY]
	if !strings.Contains(spawnLine, "\u00b7 click") || strings.Contains(spawnLine, " \u00b7 +") {
		t.Fatalf("expected the spawn row to keep only its own affordance:\n%s", text)
	}

	// Click expands to the full body (suffix gone); click again returns to the
	// preview, whose first lines stay visible.
	clickCell(t, sim, 40, y)
	text = waitText(t, app, sim, "line-20")
	readY := rowContaining(text, "Read README.md")
	if readY < 0 {
		t.Fatalf("expanded read header went missing:\n%s", text)
	}
	if strings.Contains(strings.Split(text, "\n")[readY], " \u00b7 +") {
		t.Fatalf("expanded header must drop the preview suffix:\n%s", text)
	}
	clickCell(t, sim, 40, readY)
	waitNoText(t, app, sim, "line-20")
	waitText(t, app, sim, "line-01")
}

func TestElapsedTickerStopsWithTurn(t *testing.T) {
	sim := newSim(t, 100, 26)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "ticker", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool { sh.startSpinner(); return true })
	if uiEval(t, app, func() bool { return sh.spinnerStop == nil || sh.elapsedStop == nil }) {
		t.Fatal("startSpinner did not arm both tickers")
	}
	// Idempotent: a second start must not stack another elapsed ticker.
	uiEval(t, app, func() bool { sh.startSpinner(); return true })
	uiEval(t, app, func() bool { sh.stopSpinner(); return true })
	if uiEval(t, app, func() bool { return sh.spinnerStop != nil || sh.elapsedStop != nil }) {
		t.Fatal("stopSpinner left a ticker handle behind")
	}

	// A real turn (start -> finishTurn) must also release the tickers. The
	// default fakeBackend completes a turn immediately.
	typeAndEnter(sim, "quick")
	waitForUI(t, app, "turn finished and tickers released", func() bool {
		return !sh.running && sh.spinnerStop == nil && sh.elapsedStop == nil
	})
}

func TestToolBodyChromeLocalizesToChinese(t *testing.T) {
	sh := toolRowTestShell()
	sh.language = "zh"

	cmd := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "run_command", Args: `{"command":"go test"}`, Result: "boom\nCommand failed: exit status 2", IsError: true,
	}}
	cmdText := strings.Join(toolBodyItemTexts(sh.toolBodyItems(cmd)), "\n")
	for _, want := range []string{"\u9000\u51fa\u7801 2", "\u8f93\u51fa"} {
		if !strings.Contains(cmdText, want) {
			t.Fatalf("zh command body missing %q:\n%s", want, cmdText)
		}
	}

	read := &Entry{Kind: EntryTool, Tool: ToolState{Name: "read_file", Args: `{"path":"a.go"}`, Result: "one\ntwo"}}
	if got := sh.toolBodyItems(read)[0].text; !strings.Contains(got, "2 \u884c") {
		t.Fatalf("zh read meta = %q, want '2 \u884c'", got)
	}

	search := &Entry{Kind: EntryTool, Tool: ToolState{Name: "grep", Args: `{"pattern":"x"}`, Result: "a.go:1: x"}}
	searchText := sh.toolBodyItems(search)[0].text
	if !strings.Contains(searchText, sh.toolCountLabel(1, "match", "matches")) || !strings.Contains(searchText, sh.toolCountLabel(1, "file", "files")) {
		t.Fatalf("zh search meta = %q", searchText)
	}
	if strings.Contains(searchText, "matches") {
		t.Fatalf("zh search meta leaked English: %q", searchText)
	}

	generic := &Entry{Kind: EntryTool, Tool: ToolState{Name: "mcp__x__y", Args: `{"a":1}`, Result: "ok"}}
	genericText := strings.Join(toolBodyItemTexts(sh.toolBodyItems(generic)), "\n")
	if strings.Contains(genericText, "args") || strings.Contains(genericText, "result") {
		t.Fatalf("zh generic body leaked English labels:\n%s", genericText)
	}
	if !strings.Contains(genericText, "\u7ed3\u679c") {
		t.Fatalf("zh generic body missing result label:\n%s", genericText)
	}
}

// TestToolBodyCacheRebuildsOnLanguageSwitch pins FR-010: the body plan embeds
// translated chrome, so a /language switch must invalidate the per-entry
// cache for rows that were already built.
func TestToolBodyCacheRebuildsOnLanguageSwitch(t *testing.T) {
	sh := toolRowTestShell()
	e := &Entry{Kind: EntryTool, Tool: ToolState{
		Name: "run_command", Args: `{"command":"ls"}`, Result: "boom\nCommand failed: exit status 2", IsError: true,
	}}
	if text := strings.Join(toolBodyItemTexts(sh.toolBodyItems(e)), "\n"); !strings.Contains(text, "exit status 2") {
		t.Fatalf("en body missing exit status:\n%s", text)
	}
	sh.language = "zh"
	text := strings.Join(toolBodyItemTexts(sh.toolBodyItems(e)), "\n")
	// Only the chrome translates; the command's own output line stays verbatim.
	staleChrome := ""
	for _, line := range strings.Split(text, "\n") {
		if line == "output" || line == "result" {
			staleChrome = line
		}
	}
	if !strings.Contains(text, "退出码 2") || staleChrome != "" {
		t.Fatalf("body kept the previous language after a switch (stale label %q):\n%s", staleChrome, text)
	}
	sh.language = "en"
	if text := strings.Join(toolBodyItemTexts(sh.toolBodyItems(e)), "\n"); !strings.Contains(text, "exit status 2") {
		t.Fatalf("body did not switch back to en:\n%s", text)
	}
}

// TestResultOnlyToolRowKeepsTimingUnknown: a provider that emits only a result
// (no chunk/done event) produces a row with no start time, so no duration may
// be shown or fabricated for it.
func TestResultOnlyToolRowKeepsTimingUnknown(t *testing.T) {
	sim := newSim(t, 110, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "run_command", Arguments: []byte(`{"command":"ls"}`)},
			Result: "ok",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "result-only", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "just ls")
	waitForUI(t, app, "result-only row finished", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				return !e.Tool.Running
			}
		}
		return false
	})
	header := uiEval(t, app, func() string {
		for _, e := range sh.entries {
			if e.Kind != EntryTool {
				continue
			}
			if !e.Tool.StartedAt.IsZero() || e.Tool.Duration != 0 {
				t.Errorf("result-only row recorded timing: started=%v duration=%v", e.Tool.StartedAt, e.Tool.Duration)
			}
			return sh.entryHeader(e)
		}
		return ""
	})
	if want := "ls"; header != want {
		t.Fatalf("result-only header = %q, want %q", header, want)
	}
}

func TestToolSearchStatsLineShapes(t *testing.T) {
	grep := "a.go:12: needle here\nb.go:4: needle there\nb.go:9: needle again\n"
	if m, f := toolSearchStats(grep); m != 3 || f != 2 {
		t.Fatalf("grep stats = %d matches %d files, want 3/2", m, f)
	}
	// ripgrep context lines and group separators never inflate the counts,
	// even when the context text itself contains host:port or clock colons.
	ctx := "a.go-2-context before\n--\na.go:3: hit one\na.go-4-    url := \"http://h:8080/x\"\nb.go-1-    at 12:30\nb.go:2: hit two\n"
	if m, f := toolSearchStats(ctx); m != 2 || f != 2 {
		t.Fatalf("grep with context = %d matches %d files, want 2/2", m, f)
	}
	// Windows drive-letter colons belong to the path.
	win := "C:\\src\\a.go:12: x\nC:\\src\\b.go:7: y\n"
	if m, f := toolSearchStats(win); m != 2 || f != 2 {
		t.Fatalf("windows stats = %d matches %d files, want 2/2", m, f)
	}
	// Count mode ("path:count") and plain glob lists.
	if m, f := toolSearchStats("a.go:7\nb.go:3\n"); m != 2 || f != 2 {
		t.Fatalf("count-mode stats = %d matches %d files, want 2/2", m, f)
	}
	if m, f := toolSearchStats("src/a.go\nsrc/b.go\n"); m != 2 || f != 2 {
		t.Fatalf("glob stats = %d matches %d files, want 2/2", m, f)
	}
	// Notices with a colon are not hits.
	if m, f := toolSearchStats("Note: 5 files\nRanked 2 file(s) by relevance (of 100 searched):\n"); m != 2 || f != 2 {
		t.Fatalf("notice stats = %d matches %d files, want 2/2", m, f)
	}
}

func TestSearchMetaPerToolShape(t *testing.T) {
	sh := toolRowTestShell()
	// Semantic search reports ranked files, not line hits.
	code := &Entry{Kind: EntryTool, Tool: ToolState{Name: "code_search", Result: "Semantic search: \"q\"\nRanked 3 file(s) by relevance (of 100 searched):\n\n1. a.go (relevance: 80%)\n2. b.go (relevance: 70%)\n3. c.go (relevance: 60%)\n\nUse read_file or grep to inspect these files in detail.\n"}}
	if got := sh.searchToolMeta(&code.Tool); got != "3 files" {
		t.Fatalf("code_search meta = %q, want %q", got, "3 files")
	}
	// A running search without a result shows no summary; the waiting
	// placeholder covers it instead of a premature "0 matches".
	running := &Entry{Kind: EntryTool, Tool: ToolState{Name: "grep", Args: `{"pattern":"x"}`, Running: true}}
	if got := sh.searchToolMeta(&running.Tool); got != "" {
		t.Fatalf("running search meta = %q, want none", got)
	}
	if items := sh.toolBodyItems(running); len(items) != 2 || items[0].kind != toolBodyActions || items[1].text != sh.trUI("waiting for result…") {
		t.Fatalf("running search body = %v, want the affordance line and the waiting placeholder", toolBodyItemTexts(items))
	}
	// Windows paths keep the drive letter.
	win := &Entry{Kind: EntryTool, Tool: ToolState{Name: "grep", Result: "C:\\src\\a.go:12: x\nC:\\src\\b.go:7: y\n"}}
	if got := sh.searchToolMeta(&win.Tool); got != "2 matches \u00b7 2 files" {
		t.Fatalf("windows search meta = %q", got)
	}
}
