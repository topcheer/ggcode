package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// writeSessionFixture creates a legacy session JSONL (messages without IDs,
// so the next Load rewrites the file) with the given permissions.
func writeSessionFixture(t *testing.T, dir string, ses *Session, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, ses.ID+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(jsonlRecord{Type: "meta", SessionID: ses.ID, Title: ses.Title, Workspace: ses.Workspace})
	_ = enc.Encode(jsonlRecord{Type: "message", Message: &provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}})
	_ = enc.Encode(jsonlRecord{Type: "message", Message: &provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "hi there"}}}})
	f.Close()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertSessionPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s has mode %o after rewrite, want %o (session files are 0600 and a rewrite must not loosen that)", path, got, want)
	}
}

// Session JSONL files are created 0600. The migration rewrite used os.Create
// for its temp file (umask-derived 0644) and renamed it over the transcript,
// silently making every migrated session world-readable. The temp file's mode
// is now pinned through the descriptor right after creation.
func TestMigrateMessageIDs_KeepsSession0600(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "ep", "model")
	ses.Title = "Perm Migration Test"
	ses.Workspace = "/test"
	path := writeSessionFixture(t, dir, ses, 0600)

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 || loaded.Messages[0].ID == "" {
		t.Fatalf("expected migration to assign message IDs, got %+v", loaded.Messages)
	}

	assertSessionPerm(t, path, 0600)
	if _, err := os.Stat(path + ".migrate.tmp"); !os.IsNotExist(err) {
		t.Fatal("migration temp file left behind")
	}
}

// A transcript that somehow ended up world-readable is tightened back to the
// 0600 every other session file gets, never loosened further.
func TestMigrateMessageIDs_TightensLooseModeTo0600(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "ep", "model")
	ses.Title = "Perm Tighten Test"
	ses.Workspace = "/test"
	path := writeSessionFixture(t, dir, ses, 0644)

	if _, err := store.Load(ses.ID); err != nil {
		t.Fatal(err)
	}
	assertSessionPerm(t, path, 0600)
}
