package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// S3#40: a todo_write row says what the call changed against the previous list
// (the legacy TUI's todo change summary, internal/tui/activity_groups.go) in
// place of the static "Todo n/m done" count. The headline is computed once,
// when the call's arguments first parse as a todo document; the done and result
// events of the same call keep it. The sidebar list follows as before.
func TestTodoWriteRowShowsTheChangeSummary(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "todo-summary", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	todoRow := func() *Entry {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.Name == "todo_write" {
				return e
			}
		}
		return nil
	}
	headline := func() string {
		return uiEval(t, app, func() string {
			if e := todoRow(); e != nil {
				return e.Tool.Summary
			}
			return "<no row>"
		})
	}

	// A partial chunk is not a todo document yet: the row keeps the static label.
	partial := `{"todos":[{"id":"a","content":"Read the store","status":"in_progress"},{"id":"b","content":"Write the test","status":"pending"`
	uiEval(t, app, func() bool {
		sh.applyToolChunk(provider.ToolCallDelta{ID: "c-1", Name: "todo_write", Arguments: []byte(partial)})
		return true
	})
	waitForUI(t, app, "row up", func() bool { return todoRow() != nil })
	if got := headline(); got != "" {
		t.Fatalf("a partial chunk must not produce a summary, got %q", got)
	}

	// The complete arguments: one started, two added (the second and third
	// are "Added"; the third collapses into "; 1 more").
	first := `{"todos":[{"id":"a","content":"Read the store","status":"in_progress"},{"id":"b","content":"Write the test","status":"pending"},{"id":"c","content":"Ship it","status":"pending"}]}`
	uiEval(t, app, func() bool {
		sh.applyToolChunk(provider.ToolCallDelta{ID: "c-1", Name: "todo_write", Arguments: []byte(first)})
		return true
	})
	if got := headline(); got != "Started Read the store; Added Write the test; 1 more" {
		t.Fatalf("headline = %q", got)
	}
	waitText(t, app, sim, "Started Read the store")

	// The call's done event carries the same arguments: no change, headline kept.
	uiEval(t, app, func() bool {
		sh.applyToolCallDone(provider.ToolCallDelta{ID: "c-1", Name: "todo_write", Arguments: []byte(first)})
		return true
	})
	if got := headline(); got != "Started Read the store; Added Write the test; 1 more" {
		t.Fatalf("done event changed the headline: %q", got)
	}
	uiEval(t, app, func() bool {
		sh.applyToolResult(provider.ToolCallDelta{ID: "c-1", Name: "todo_write"}, "todos updated", false)
		return true
	})
	if got := headline(); got != "Started Read the store; Added Write the test; 1 more" {
		t.Fatalf("result event changed the headline: %q", got)
	}

	// The next call: a completed, b started, c removed, d added - two shown,
	// two collapsed. Its own row carries the new headline; the first row keeps
	// its own.
	second := `{"todos":[{"id":"a","content":"Read the store","status":"done"},{"id":"b","content":"Write the test","status":"in_progress"},{"id":"d","content":"New item","status":"pending"}]}`
	uiEval(t, app, func() bool {
		sh.applyToolCallDone(provider.ToolCallDelta{ID: "c-2", Name: "todo_write", Arguments: []byte(second)})
		return true
	})
	rows := uiEval(t, app, func() []string {
		var out []string
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.Name == "todo_write" {
				out = append(out, e.Tool.Summary)
			}
		}
		return out
	})
	want := []string{"Started Read the store; Added Write the test; 1 more", "Completed Read the store; Started Write the test; 2 more"}
	if strings.Join(rows, "|") != strings.Join(want, "|") {
		t.Fatalf("row headlines = %q, want %q", rows, want)
	}
	waitText(t, app, sim, "Completed Read the store")
	// The sidebar list follows the latest call.
	waitForUI(t, app, "sidebar shows the new list", func() bool {
		return len(sh.todos) == 3 && sh.todos[0].Status == "done"
	})
}

// The diff itself: dedup by id, the five change kinds, the two-item cap, and
// the zh sentences (the legacy TUI's wording).
func TestTodoChangesKindsCapAndZh(t *testing.T) {
	sh := &Shell{}
	prev := []toolpkg.Todo{{ID: "a", Content: "a", Status: "pending"}, {ID: "b", Content: "b", Status: "in_progress"}, {ID: "gone", Content: "gone", Status: "pending"}}
	next := []toolpkg.Todo{
		{ID: "a", Content: "a", Status: "in_progress"},
		{ID: "b", Content: "b", Status: "done"},
		{ID: "c", Content: "c", Status: "done"},
		{ID: "d", Content: "d", Status: "pending"},
		{ID: "a", Content: "a dup", Status: "pending"}, // duplicate id: ignored
	}
	changes := sh.todoChanges(prev, next)
	if strings.Join(changes, "|") != "Started a|Completed b|Completed c|Added d|Removed gone" {
		t.Fatalf("changes = %q", changes)
	}
	if got := sh.summarizeTodoChanges(changes); got != "Started a; Completed b; 3 more" {
		t.Fatalf("summary = %q", got)
	}
	if got := sh.summarizeTodoChanges(changes[:2]); got != "Started a; Completed b" {
		t.Fatalf("two changes read in full: %q", got)
	}
	if got := sh.summarizeTodoChanges(nil); got != "" {
		t.Fatalf("no changes, no summary: %q", got)
	}
	zh := &Shell{language: "zh"}
	if got := zh.summarizeTodoChanges(zh.todoChanges(prev, next)); got != "开始任务 a; 完成任务 b；另有 3 项" {
		t.Fatalf("zh summary = %q", got)
	}
	// A status move that is neither start nor completion reads as an update.
	updated := sh.todoChanges([]toolpkg.Todo{{ID: "x", Content: "x", Status: "done"}}, []toolpkg.Todo{{ID: "x", Content: "x", Status: "pending"}})
	if strings.Join(updated, "|") != "Updated x" {
		t.Fatalf("updated = %q", updated)
	}
	// An empty content falls back to the id.
	if got := sh.todoChanges(nil, []toolpkg.Todo{{ID: "id-only", Status: "pending"}}); strings.Join(got, "|") != "Added id-only" {
		t.Fatalf("id fallback = %q", got)
	}
}

// A restored transcript has no change history: its todo_write rows show the
// static count, and the sidebar list is rebuilt from the last call.
func TestRestoredTodoRowsKeepTheStaticLabel(t *testing.T) {
	sh := &Shell{}
	args := `{"todos":[{"id":"a","content":"a","status":"done"},{"id":"b","content":"b","status":"in_progress"}]}`
	// Restore goes through AppendMessage, which syncs the list but has no row
	// to headline (replayTodosFromMessages is what SetMessages uses).
	sh.replayTodosFromMessages([]Message{{ToolName: "todo_write", ToolArgs: args}})
	if len(sh.todos) != 2 {
		t.Fatalf("restored todos = %+v", sh.todos)
	}
	e := &Entry{Kind: EntryTool, Tool: ToolState{Name: "todo_write", Args: args}}
	if got := sh.toolHeadLabel(e); got != "Todo 1/2 done" {
		t.Fatalf("restored row headline = %q", got)
	}
}
