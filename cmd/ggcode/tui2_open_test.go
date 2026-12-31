package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

func TestMessagesFromSessionFiltersTextAndSkipsToolOnly(t *testing.T) {
	ses := &session.Session{
		Messages: []provider.Message{
			{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "ignored"}}},
			{Role: "user", Content: []provider.ContentBlock{
				{Type: "text", Text: "hello"},
				{Type: "tool_result", Text: "not shown"},
			}},
			{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "world"}}},
			{Role: "assistant", Content: []provider.ContentBlock{{Type: "tool_use", Text: "no text"}}},
		},
	}
	got := messagesFromSession(ses)
	if len(got) != 2 || got[0].Role != "user" || got[0].Text != "hello" || got[1].Role != "assistant" || got[1].Text != "world" {
		t.Fatalf("messagesFromSession = %+v", got)
	}
	// Falls back to ContextMessages when Messages is empty.
	ses2 := &session.Session{
		ContextMessages: []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "ctx"}}}},
	}
	got2 := messagesFromSession(ses2)
	if len(got2) != 1 || got2[0].Text != "ctx" {
		t.Fatalf("messagesFromSession context fallback = %+v", got2)
	}
	if len(messagesFromSession(nil)) != 0 {
		t.Fatal("nil session should yield no messages")
	}
}

type fakeSessionStore struct {
	session.Store
	sessions map[string]*session.Session
}

func (f *fakeSessionStore) Save(s *session.Session) error {
	if f.sessions == nil {
		f.sessions = map[string]*session.Session{}
	}
	f.sessions[s.ID] = s
	return nil
}

func (f *fakeSessionStore) List() ([]*session.Session, error) {
	out := make([]*session.Session, 0, len(f.sessions))
	for _, s := range f.sessions {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeSessionStore) ListForWorkspace(workspace string) ([]*session.Session, error) {
	var out []*session.Session
	for _, s := range f.sessions {
		if s.Workspace == workspace {
			out = append(out, s)
		}
	}
	return out, nil
}

func TestLoadSessionSummariesActiveFirstCapAndWorkspace(t *testing.T) {
	store := &fakeSessionStore{}
	workspace := "/tmp/opentui-workspace-a"
	base := time.Now().Add(-time.Hour)
	mk := func(id, title, model, ws string, updated time.Time) {
		s := session.NewSession("vendor", "endpoint", model)
		s.ID = id
		s.Title = title
		s.Workspace = ws
		s.UpdatedAt = updated
		s.CreatedAt = updated
		if err := store.Save(s); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}
	// The active session sits inside the newest 200 (an active session older
	// than the cap keeps its placeholder row, as before).
	mk("active", "", "model-active", workspace, base.Add(250*time.Minute))
	for i := 0; i < 260; i++ {
		mk(fmt.Sprintf("s%03d", i), fmt.Sprintf("Session %03d", i), "model-other", workspace, base.Add(time.Duration(i)*time.Minute))
	}
	mk("foreign", "Foreign workspace", "model-foreign", "/tmp/opentui-workspace-b", base.Add(2*time.Hour))

	// The cap is 200 (raised from 50 so /resume <arg> reaches older sessions):
	// the active entry plus the 199 most recent others.
	out := loadSessionSummaries(store, workspace, "active", "Active live")
	if len(out) != 200 {
		t.Fatalf("summary count = %d want 200: %+v", len(out), out)
	}
	if out[0].ID != "active" || out[0].Title != "Active live" {
		t.Fatalf("active summary = %+v", out[0])
	}
	if !strings.Contains(out[0].Detail, "model-active") {
		t.Fatalf("active detail = %q", out[0].Detail)
	}
	if out[1].ID != "s259" || out[199].ID != "s061" {
		t.Fatalf("the 200 rows must be the newest 199 others in recency order: first=%s last=%s", out[1].ID, out[199].ID)
	}
	for _, s := range out {
		if s.ID == "foreign" {
			t.Fatalf("foreign workspace session leaked into summaries: %+v", out)
		}
	}
	seen := map[string]bool{}
	for _, s := range out {
		if seen[s.ID] {
			t.Fatalf("duplicate summary %q", s.ID)
		}
		seen[s.ID] = true
	}

	// When the active title is empty, the summary from the store is used and
	// the active session still lands first.
	out2 := loadSessionSummaries(store, workspace, "active", "")
	if len(out2) == 0 || out2[0].ID != "active" || out2[0].Title != "New session" {
		// The fixture session has an empty title, so it falls back to New session.
		t.Fatalf("active fallback summary = %+v", out2)
	}
	// Active missing from the store still gets a placeholder entry.
	out3 := loadSessionSummaries(store, workspace, "missing", "Missing")
	if len(out3) != 200 || out3[0].ID != "missing" || out3[0].Title != "Missing" {
		t.Fatalf("missing active summary = %+v", out3)
	}
}

func TestWireOpenTUIAskUserInstallsHandler(t *testing.T) {
	registry := toolpkg.NewRegistry()
	ask := toolpkg.NewAskUserTool()
	if err := registry.Register(ask); err != nil {
		t.Fatal(err)
	}
	sh := tui2.New(tui2.Options{SessionName: "wire"})
	wireOpenTUIAskUser(registry, sh)
	if !ask.HasHandler() {
		t.Fatal("wireOpenTUIAskUser did not install the ask_user handler")
	}
	// A registry without ask_user is a no-op rather than a panic.
	wireOpenTUIAskUser(toolpkg.NewRegistry(), sh)
}

func TestLoadSessionSummariesPinnedFirst(t *testing.T) {
	store := &fakeSessionStore{}
	workspace := "/tmp/opentui-pinned"
	base := time.Now().Add(-time.Hour)
	mk := func(id string, pinned bool, offset time.Duration) {
		s := session.NewSession("vendor", "endpoint", "m")
		s.ID = id
		s.Title = id
		s.Workspace = workspace
		s.Pinned = pinned
		s.UpdatedAt = base.Add(offset)
		s.CreatedAt = base.Add(offset)
		if err := store.Save(s); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}
	mk("active", false, 10*time.Minute)
	mk("new-unpinned", false, 50*time.Minute)
	mk("old-pinned", true, 1*time.Minute)
	mk("mid-pinned", true, 20*time.Minute)
	mk("older-unpinned", false, 2*time.Minute)

	out := loadSessionSummaries(store, workspace, "active", "Active")
	if len(out) != 5 {
		t.Fatalf("summary count = %d want 5: %+v", len(out), out)
	}
	if out[0].ID != "active" {
		t.Fatalf("active should stay first: %+v", out)
	}
	if !out[1].Pinned || out[1].ID != "mid-pinned" || !out[2].Pinned || out[2].ID != "old-pinned" {
		t.Fatalf("pinned sessions should precede unpinned in recency order: %+v", out)
	}
	if out[3].Pinned || out[4].Pinned || out[3].ID != "new-unpinned" || out[4].ID != "older-unpinned" {
		t.Fatalf("unpinned order wrong: %+v", out)
	}
}

func TestMessagesFromSessionReconstructsToolCallsAndReasoning(t *testing.T) {
	ses := &session.Session{
		Messages: []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "check files"}}},
			{Role: "assistant", Content: []provider.ContentBlock{
				{Type: "text", Text: "Let me inspect.", ReasoningContent: "I should list the directory."},
				{Type: "tool_use", ToolID: "call_1", ToolName: "bash", Input: json.RawMessage(`{"command":"ls -la"}`)},
				{Type: "tool_use", ToolID: "call_2", ToolName: "read_file", Input: json.RawMessage(`{"path":"README.md"}`)},
			}},
			{Role: "user", Content: []provider.ContentBlock{
				{Type: "tool_result", ToolID: "call_1", ToolName: "bash", Output: "fileA\nfileB"},
				{Type: "tool_result", ToolID: "call_2", ToolName: "read_file", Output: "permission denied", IsError: true},
			}},
			{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "All done."}}},
			{Role: "user", Content: []provider.ContentBlock{
				{Type: "tool_result", ToolID: "call_orphan", ToolName: "grep", Output: "orphan output"},
			}},
		},
	}
	got := messagesFromSession(ses)
	wantRoles := []string{"user", "reasoning", "assistant", "tool", "tool", "assistant", "tool"}
	if len(got) != len(wantRoles) {
		t.Fatalf("messagesFromSession len = %d want %d: %+v", len(got), len(wantRoles), got)
	}
	for i, role := range wantRoles {
		if got[i].Role != role {
			t.Fatalf("message[%d].Role = %q want %q (%+v)", i, got[i].Role, role, got)
		}
	}
	if got[1].Text != "I should list the directory." {
		t.Fatalf("reasoning = %q", got[1].Text)
	}
	if got[2].Text != "Let me inspect." {
		t.Fatalf("assistant text = %q", got[2].Text)
	}
	if got[3].ToolID != "call_1" || got[3].ToolName != "bash" || !strings.Contains(got[3].ToolArgs, "ls -la") || got[3].ToolResult != "fileA\nfileB" || got[3].ToolError {
		t.Fatalf("tool call 1 = %+v", got[3])
	}
	if got[4].ToolID != "call_2" || got[4].ToolName != "read_file" || !got[4].ToolError || got[4].ToolResult != "permission denied" {
		t.Fatalf("tool call 2 = %+v", got[4])
	}
	if got[5].Text != "All done." {
		t.Fatalf("final assistant = %+v", got[5])
	}
	if got[6].ToolID != "call_orphan" || got[6].ToolName != "grep" || got[6].ToolResult != "orphan output" {
		t.Fatalf("orphan tool result = %+v", got[6])
	}
}

func TestMessagesFromSessionKeepsImageAttachments(t *testing.T) {
	ses := &session.Session{Messages: []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{
			{Type: "text", Text: "what is this?"},
			{Type: "image", ImageMIME: "image/png", ImageData: "abc"},
		}},
		{Role: "user", Content: []provider.ContentBlock{
			{Type: "image", ImageMIME: "image/jpeg", ImageData: "def"},
		}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "A screenshot."}}},
	}}
	got := messagesFromSession(ses)
	if len(got) != 3 {
		t.Fatalf("messagesFromSession = %+v", got)
	}
	if got[0].Role != "user" || !strings.Contains(got[0].Text, "what is this?") || !strings.Contains(got[0].Text, "[image attachment]") {
		t.Fatalf("user text+image = %+v", got[0])
	}
	if got[1].Role != "user" || got[1].Text != "[image attachment]" {
		t.Fatalf("user image-only = %+v", got[1])
	}
	if got[2].Role != "assistant" || got[2].Text != "A screenshot." {
		t.Fatalf("assistant = %+v", got[2])
	}
}

func TestOpenTUIGoalReportReadsGoalGraph(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"nodes":{
		"root":{"id":"root","level":"goal","title":"Ship TUI","status":"in_progress","created_at":"2026-12-01T00:00:00Z"},
		"m1":{"id":"m1","level":"milestone","title":"Panels","parent":"root","status":"done","created_at":"2026-12-02T00:00:00Z"},
		"m2":{"id":"m2","level":"milestone","title":"Polish","parent":"root","status":"pending","next_step":"add goal view","created_at":"2026-12-03T00:00:00Z"}
	}}`
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "goal-graph.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	got := openTUIGoalReport(dir)
	for _, want := range []string{"# Goal graph", "1/3 nodes complete", "Ship TUI", "[x] **Panels**", "[ ] **Polish**", "next: add goal view"} {
		if !strings.Contains(got, want) {
			t.Fatalf("goal report missing %q:\n%s", want, got)
		}
	}
	if got := openTUIGoalReport(t.TempDir()); got != "" {
		t.Fatalf("missing goal graph should render empty, got %q", got)
	}
}

func TestOpenTUIWorkspacesActiveFirstAndCounts(t *testing.T) {
	wsA := t.TempDir()
	wsB := t.TempDir()
	store := &fakeSessionStore{sessions: map[string]*session.Session{}}
	base := time.Now().Add(-time.Hour)
	mk := func(id, ws string, updated time.Time) {
		ses := session.NewSession("vendor", "endpoint", "model")
		ses.ID = id
		ses.Workspace = ws
		ses.UpdatedAt = updated
		store.sessions[id] = ses
	}
	mk("a1", wsA, base)
	mk("a2", wsA, base.Add(10*time.Minute))
	mk("b1", wsB, base.Add(20*time.Minute))

	out := openTUIWorkspaces(store, wsA)
	if len(out) != 2 {
		t.Fatalf("workspaces = %+v", out)
	}
	if out[0].Path != wsA || !out[0].Active || out[0].Sessions != 2 {
		t.Fatalf("active workspace = %+v", out[0])
	}
	if out[1].Path != wsB || out[1].Active || out[1].Sessions != 1 {
		t.Fatalf("second workspace = %+v", out[1])
	}
}

func TestOpenTUIProfilesListsDefaultAndNamed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	work, err := config.ProfilePath("work")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(work), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(work, []byte("vendor: test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := openTUIProfiles(work)
	if len(got) != 2 {
		t.Fatalf("profiles = %+v", got)
	}
	if got[0].Name != "default" || got[0].Active {
		t.Fatalf("default profile = %+v", got[0])
	}
	if got[1].Name != "work" || !got[1].Active || filepath.Clean(got[1].Path) != filepath.Clean(work) {
		t.Fatalf("work profile = %+v", got[1])
	}
	def := openTUIProfiles(config.ConfigPath())
	if len(def) != 2 || def[0].Name != "default" || !def[0].Active {
		t.Fatalf("default active = %+v", def)
	}
}
