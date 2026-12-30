package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestTodoWriteDescriptionEncouragesMeaningfulMilestones(t *testing.T) {
	tool := NewTodoWrite("test-desc-session")
	desc := tool.Description()
	for _, want := range []string{"genuinely multi-step work", "genuinely multi-step", "every milestone"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("todo_write description should mention %q, got %q", want, desc)
		}
	}
	params := string(tool.Parameters())
	for _, want := range []string{"Existing todos not in this list are removed", "include the full desired current list"} {
		if !strings.Contains(params, want) {
			t.Fatalf("todo_write schema should mention %q, got %s", want, params)
		}
	}
}

func TestTodoWriteCloneIsolation(t *testing.T) {
	orig := NewTodoWrite("leader-session")
	clone, ok := orig.Clone().(*TodoWrite)
	if !ok {
		t.Fatal("Clone must return *TodoWrite")
	}
	clone.SetSessionID("tm-1")
	if orig.currentPath() != TodoFilePath("leader-session") {
		t.Fatalf("original must still point at the leader file, got %q", orig.currentPath())
	}
}

func execTodoWrite(t *testing.T, session, input string) (Result, *TodoWrite) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	tw := NewTodoWrite(session)
	res, err := tw.Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("Execute returned a Go error: %v", err)
	}
	return res, tw
}

// The two schema frictions models hit in practice are absorbed instead of
// costing a retry: an omitted id is derived from the content, and status
// aliases (task_update says "completed") are normalised to the canonical
// pending/in_progress/done. The persisted list is always canonical.
func TestTodoWriteDerivesMissingIDsAndNormalisesStatuses(t *testing.T) {
	res, tw := execTodoWrite(t, "sess-lenient", `{"todos":[
		{"content":"Setup worktree","status":"completed"},
		{"content":"Setup worktree","status":"In Progress"},
		{"id":"review","content":"Review deliveries","status":"finished"},
		{"content":"写文档","status":""}
	]}`)
	if res.IsError {
		t.Fatalf("Execute -> %s, want the lenient path (no error)", res.Content)
	}
	for _, want := range []string{
		"4 total: 1 pending, 1 in_progress, 2 done",
		"3 id(s) derived from content",
		"4 status value(s) normalised",
	} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("result %q should contain %q", res.Content, want)
		}
	}
	todos, err := tw.ListTodos()
	if err != nil {
		t.Fatalf("ListTodos: %v", err)
	}
	want := []Todo{
		{ID: "setup-worktree", Content: "Setup worktree", Status: "done"},
		{ID: "setup-worktree-2", Content: "Setup worktree", Status: "in_progress"},
		{ID: "review", Content: "Review deliveries", Status: "done"},
		{ID: "写文档", Content: "写文档", Status: "pending"},
	}
	if len(todos) != len(want) {
		t.Fatalf("persisted %d todos, want %d: %+v", len(todos), len(want), todos)
	}
	for i := range want {
		if todos[i] != want[i] {
			t.Fatalf("todo[%d] = %+v, want %+v", i, todos[i], want[i])
		}
	}
}

// Derived ids stay stable across full-list rewrites (same content, same id)
// and never collide with an explicit id sent in the same call.
func TestTodoWriteDerivedIDsAreStableAndCollisionFree(t *testing.T) {
	_, tw := execTodoWrite(t, "sess-stable", `{"todos":[{"id":"setup","content":"Setup","status":"pending"},{"content":"Setup","status":"pending"}]}`)
	first, _ := tw.ListTodos()
	_, tw2 := execTodoWrite(t, "sess-stable", `{"todos":[{"id":"setup","content":"Setup","status":"done"},{"content":"Setup","status":"pending"}]}`)
	second, _ := tw2.ListTodos()
	for i := range first {
		if first[i].ID != second[i].ID {
			t.Fatalf("derived id changed across rewrites: %q -> %q", first[i].ID, second[i].ID)
		}
	}
	if first[0].ID != "setup" || first[1].ID != "setup-2" {
		t.Fatalf("ids = %q/%q, want explicit setup kept and derived setup-2", first[0].ID, first[1].ID)
	}
}

// A genuinely unknown status is still rejected, now naming the accepted
// spellings so the model fixes it on the next call; duplicate ids stay an error.
func TestTodoWriteStillRejectsUnknownStatusAndDuplicateIDs(t *testing.T) {
	res, _ := execTodoWrite(t, "sess-unknown", `{"todos":[{"id":"x","content":"x","status":"blocked"}]}`)
	if !res.IsError || !strings.Contains(res.Content, `invalid status "blocked"`) || !strings.Contains(res.Content, "completed/finished are also accepted") {
		t.Fatalf("Execute -> %+v, want a rejection that names the accepted values", res)
	}
	res, _ = execTodoWrite(t, "sess-dup", `{"todos":[{"id":"a","content":"one","status":"pending"},{"id":"a","content":"two","status":"pending"}]}`)
	if !res.IsError || !strings.Contains(res.Content, "duplicate todo id") {
		t.Fatalf("Execute -> %+v, want the duplicate id rejected", res)
	}
}

func TestNormalizeTodoStatusTable(t *testing.T) {
	for in, want := range map[string]string{
		"": "pending", "pending": "pending", "TODO": "pending", "Not started": "pending",
		"in_progress": "in_progress", "in-progress": "in_progress", "IN PROGRESS": "in_progress", "active": "in_progress", "working": "in_progress",
		"done": "done", "Completed": "done", "completed.": "done", "FINISHED": "done", "closed": "done",
	} {
		if got, ok := normalizeTodoStatus(in); !ok || got != want {
			t.Fatalf("normalizeTodoStatus(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	if got, ok := normalizeTodoStatus("blocked"); ok || got != "" {
		t.Fatalf("normalizeTodoStatus(blocked) = %q,%v, want rejected", got, ok)
	}
}

func TestDeriveTodoIDSlug(t *testing.T) {
	used := map[string]struct{}{}
	for content, want := range map[string]string{
		"Setup worktree":              "setup-worktree",
		"  --Review: the deliveries!": "review-the-deliveries",
		"写文档":                         "写文档",
		"!!!":                         "todo",
	} {
		if got := deriveTodoID(content, used); got != want {
			t.Fatalf("deriveTodoID(%q) = %q, want %q", content, got, want)
		}
	}
	used["setup"] = struct{}{}
	used["setup-2"] = struct{}{}
	if got := deriveTodoID("setup", used); got != "setup-3" {
		t.Fatalf("deriveTodoID with used ids = %q, want setup-3", got)
	}
	// Rune-based truncation never cuts a multi-byte character in half.
	id := deriveTodoID(strings.Repeat("写", 60), map[string]struct{}{})
	if len([]rune(id)) != 48 {
		t.Fatalf("long CJK id = %q (%d runes), want 48 intact runes", id, len([]rune(id)))
	}
}

// The schema text states the canonical values and the leniency, so a model
// reading the tool list does not have to learn them from an error.
func TestTodoWriteSchemaDocumentsIDsAndStatuses(t *testing.T) {
	tw := NewTodoWrite("sess-schema")
	desc := tw.Description()
	for _, want := range []string{"the word is done, not completed", "an omitted id is derived from the content"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description %q should mention %q", desc, want)
		}
	}
	params := string(tw.Parameters())
	for _, want := range []string{`"enum": ["pending", "in_progress", "done"]`, "completed/finished are normalised to done", "an omitted id is derived from the content"} {
		if !strings.Contains(params, want) {
			t.Fatalf("schema should contain %q, got %s", want, params)
		}
	}
}
