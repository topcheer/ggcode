package tui2

import (
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

func TestTodosAllSettled(t *testing.T) {
	cases := []struct {
		name  string
		todos []toolpkg.Todo
		want  bool
	}{
		{"empty", nil, true},
		{"all done", []toolpkg.Todo{{Status: "completed"}, {Status: "done"}, {Status: "x"}}, true},
		{"terminal mix", []toolpkg.Todo{{Status: "completed"}, {Status: "failed"}, {Status: "blocked"}, {Status: "cancelled"}}, true},
		{"one pending", []toolpkg.Todo{{Status: "completed"}, {Status: "pending"}}, false},
		{"one active", []toolpkg.Todo{{Status: "completed"}, {Status: "in_progress"}}, false},
		{"unknown status", []toolpkg.Todo{{Status: "completed"}, {Status: "weird"}}, false},
	}
	for _, tc := range cases {
		if got := todosAllSettled(tc.todos); got != tc.want {
			t.Errorf("%s: todosAllSettled = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A fully settled checklist (every item done / failed / blocked) carries no
// live state: like the legacy TUI, the sidebar section steps aside and comes
// back as soon as a new open item appears.
func TestSidebarTodoSectionHidesWhenEveryTodoSettled(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "todos-settled", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	apply := func(args string) {
		uiEval(t, app, func() bool {
			sh.syncTodosFromTool("todo_write", args)
			return true
		})
	}

	apply(todoArgs("completed|first", "pending|second"))
	waitText(t, app, sim, "TODO 1/2")
	if !uiEval(t, app, func() bool { return sh.sidebarTodo.Visible && sh.sidebarTodoHeight() > 0 }) {
		t.Fatal("section hidden while a todo is still open")
	}

	apply(todoArgs("completed|first", "completed|second"))
	waitNoText(t, app, sim, "TODO 2/2")
	if uiEval(t, app, func() bool { return sh.sidebarTodo.Visible || sh.sidebarTodoHeight() != 0 }) {
		t.Fatal("fully settled todo list still shown in the sidebar")
	}

	apply(`{"todos":[{"id":"a","content":"x","status":"failed"},{"id":"b","content":"y","status":"blocked"}]}`)
	if uiEval(t, app, func() bool { return sh.sidebarTodoHeight() != 0 }) {
		t.Fatal("failed/blocked items are settled too; the section should stay hidden")
	}

	apply(todoArgs("completed|first", "pending|third"))
	waitText(t, app, sim, "TODO 1/2")
}
