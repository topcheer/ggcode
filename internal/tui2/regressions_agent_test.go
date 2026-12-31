// agent regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// ---- from zz_custom_commands_test.go ----

// commandShell is a running shell with a fake catalog and a recording backend.
type commandShell struct {
	sh      *Shell
	app     *opentui.App
	sim     tcell.SimulationScreen
	prompts *[]string
}

func contains(all []string, want string) bool {
	for _, s := range all {
		if s == want {
			return true
		}
	}
	return false
}

type fakeCommandCatalog struct {
	infos    []CustomCommandInfo
	expanded map[string]string
	uses     []string
}

func (c *fakeCommandCatalog) CustomCommands() []CustomCommandInfo { return c.infos }

func (c *fakeCommandCatalog) ExpandCustomCommand(name, args string) (string, error) {
	tpl, ok := c.expanded[name]
	if !ok {
		return "", ErrUnknownCustomCommand
	}
	c.uses = append(c.uses, name)
	if tpl == "" {
		return "", errors.New("/" + name + " is agent-only and cannot be run from the composer")
	}
	return strings.ReplaceAll(tpl, "$ARGS", args), nil
}

func newCustomCommandShell(t *testing.T, cat CustomCommandCatalog) *commandShell {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	prompts := &[]string{}
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		*prompts = append(*prompts, prompt)
		return nil
	}
	sh := New(Options{App: app, SessionName: "custom", Backend: backend, CustomCommands: cat})
	startRun(t, app)
	return &commandShell{sh: sh, app: app, sim: sim, prompts: prompts}
}

// /name runs the project command's expanded prompt and shows the slash
// command, not the template, in the transcript (audit F1, S2#76).
func TestCustomCommandDispatchExpandsTemplateAndRecordsUse(t *testing.T) {
	cat := &fakeCommandCatalog{
		infos:    []CustomCommandInfo{{Name: "deploy", Description: "Deploy the app", ArgumentHint: "<target>"}},
		expanded: map[string]string{"deploy": "Deploy the project to $ARGS using the shell."},
	}
	cs := newCustomCommandShell(t, cat)
	typeAndEnter(cs.sim, "/deploy staging")
	waitForUI(t, cs.app, "custom command ran", func() bool { return len(*cs.prompts) == 1 })
	prompts := *cs.prompts
	if prompts[0] != "Deploy the project to staging using the shell." {
		t.Fatalf("prompt = %q", prompts[0])
	}
	waitForUI(t, cs.app, "custom command finished", func() bool { return !cs.sh.Running() })
	// sh.entries and the usage record are UI-thread state (finishTurn appends
	// the assistant row from the run loop): read them on the UI thread.
	sh := cs.sh
	users, uses := 0, []string(nil)
	uiEval(t, cs.app, func() bool {
		users = 0
		for _, e := range sh.entries {
			if e.Kind == EntryUser {
				users++
				if e.Text != "/deploy staging" {
					t.Errorf("user row = %q, want the slash command", e.Text)
				}
			}
		}
		uses = append(uses, cat.uses...)
		return true
	})
	if len(uses) != 1 || uses[0] != "deploy" {
		t.Fatalf("usage recorded = %v, want [deploy]", uses)
	}
	if users != 1 {
		t.Fatalf("user rows = %d, want 1", users)
	}
	if got := uiEval(t, cs.app, func() []string { return sh.history }); len(got) == 0 || got[len(got)-1] != "/deploy staging" {
		t.Fatalf("history = %v, want /deploy staging last", got)
	}
}

func TestCustomCommandAgentOnlyAndUnknown(t *testing.T) {
	cat := &fakeCommandCatalog{expanded: map[string]string{"internal-only": ""}}
	cs := newCustomCommandShell(t, cat)
	sh, app, sim := cs.sh, cs.app, cs.sim
	typeAndEnter(sim, "/internal-only")
	waitForUI(t, app, "agent-only refused", func() bool {
		return len(sh.entries) > 0 && sh.entries[len(sh.entries)-1].Kind == EntrySystem &&
			strings.Contains(sh.entries[len(sh.entries)-1].Text, "agent-only")
	})
	typeAndEnter(sim, "/nope")
	waitText(t, app, sim, "Unknown command /nope")
	if len(*cs.prompts) != 0 {
		t.Fatalf("no turn must start, got %v", *cs.prompts)
	}
}

// Completion offers project commands next to the built-ins.
func TestCustomCommandCompletion(t *testing.T) {
	cat := &fakeCommandCatalog{infos: []CustomCommandInfo{
		{Name: "deploy", Description: "Deploy the app", ArgumentHint: "<target>"},
		{Name: "describe", Description: "Write a description"},
		{Name: "other", Description: "x"},
	}}
	cs := newCustomCommandShell(t, cat)
	sh, app := cs.sh, cs.app
	uiEval(t, app, func() bool { sh.onComposerChange("/dep"); return true })
	if len(sh.slashList) != 1 || sh.slashList[0].name != "/deploy" || !strings.Contains(sh.slashList[0].desc, "<target>") {
		t.Fatalf("slashList = %+v, want /deploy with its argument hint", sh.slashList)
	}
	uiEval(t, app, func() bool { sh.onComposerChange("/d"); return true })
	names := []string{}
	for _, c := range sh.slashList {
		names = append(names, c.name)
	}
	if strings.Join(names, " ") == "" || !contains(names, "/deploy") || !contains(names, "/describe") {
		t.Fatalf("completion for /d = %v, want /deploy and /describe among the matches", names)
	}
}

// ---- from zz_task_board_test.go ----

// The task board snapshot reaches the session and its meta record on disk, so
// a restart or session switch can restore it (audit S2#91 S3#38).
func TestAgentBackendSnapshotTaskBoardPersists(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	ag := agent.NewAgent(p, tool.NewRegistry(), "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	ses := &session.Session{
		ID: "tui2-task-board", Title: "Board", Workspace: "/tmp",
		Vendor: "zai", Endpoint: "default", Model: "glm", CreatedAt: time.Now(),
		Messages: []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}},
	}
	backend.AttachSession(st, ses)

	mgr := task.NewManager()
	mgr.Create("ship it", "", "", nil)
	data, err := mgr.SnapshotJSON()
	if err != nil {
		t.Fatal(err)
	}
	backend.SnapshotTaskBoard(data, []byte(`{"branch":"main"}`))
	if string(ses.TasksJSON) != string(data) || string(ses.TasksEnvJSON) != `{"branch":"main"}` {
		t.Fatalf("session board = %q / %q", ses.TasksJSON, ses.TasksEnvJSON)
	}
	loaded, err := st.Load(ses.ID)
	if err != nil || loaded == nil {
		t.Fatalf("Load: %v (%v)", loaded, err)
	}
	if string(loaded.TasksJSON) != string(data) {
		t.Fatalf("meta on disk has board %q, want %q", loaded.TasksJSON, data)
	}
	restored := task.NewManager()
	if err := restored.RestoreJSON(loaded.TasksJSON); err != nil {
		t.Fatal(err)
	}
	if len(restored.List()) != 1 || restored.List()[0].Subject != "ship it" {
		t.Fatalf("restored board = %+v", restored.List())
	}
}

// SnapshotTaskBoard persists the session it snapshotted, never the one the
// backend is attached to by the time the save runs (L3: a session switch in
// between used to write the board onto the wrong session). Pinned through the
// store: the snapshotted session's meta carries the board, the next attached
// session's does not.
func TestAgentBackendSnapshotTaskBoardSavesTheSnapshottedSession(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(&blockingProvider{started: make(chan struct{}), release: make(chan struct{})}, tool.NewRegistry(), "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	now := time.Now()
	msg := []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}}
	left := &session.Session{ID: "board-left", Title: "Left", Workspace: "/tmp", Vendor: "zai", Endpoint: "default", Model: "glm", CreatedAt: now, Messages: msg}
	entered := &session.Session{ID: "board-entered", Title: "Entered", Workspace: "/tmp", Vendor: "zai", Endpoint: "default", Model: "glm", CreatedAt: now, Messages: msg}
	backend.AttachSession(st, left)

	backend.SnapshotTaskBoard([]byte(`{"tasks":"left"}`), []byte(`{"branch":"main"}`))
	// The switch that follows a snapshot (the host snapshots the board of the
	// session being left, then activates the one being entered).
	backend.AttachSession(st, entered)

	if got, err := st.Load(left.ID); err != nil || got == nil || string(got.TasksJSON) != `{"tasks":"left"}` || string(got.TasksEnvJSON) != `{"branch":"main"}` {
		t.Fatalf("the snapshotted session's meta on disk must carry the board: %v, %v", got, err)
	}
	// The entered session was never written: either no record exists or one
	// without the board - never the left session's board.
	if got, err := st.Load(entered.ID); err == nil && got != nil && len(got.TasksJSON) != 0 {
		t.Fatalf("the newly attached session must not receive the board: %+v", got)
	}
	if string(entered.TasksJSON) != "" || string(left.TasksJSON) != `{"tasks":"left"}` {
		t.Fatalf("in-memory boards: left=%q entered=%q", left.TasksJSON, entered.TasksJSON)
	}
}

// AppendSystemNote shows a host notice as a system row.
func TestAppendSystemNote(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "note", Backend: &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.AppendSystemNote("**Resume reconciliation** — HEAD moved")
	waitText(t, app, sim, "Resume reconciliation")
	sh.AppendSystemNote("   ")
	count := 0
	for _, e := range sh.entries {
		if strings.Contains(e.Text, "Resume reconciliation") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("blank note added rows: %d reconciliation rows", count)
	}
}
