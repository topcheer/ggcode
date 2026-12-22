package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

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
