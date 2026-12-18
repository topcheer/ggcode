package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// Session JSONL files are created 0600. The migration rewrite used os.Create
// for its temp file (0644) and renamed it over the transcript, silently
// making every migrated session world-readable.
func TestMigrateMessageIDs_Preserves0600Permissions(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "ep", "model")
	ses.Title = "Perm Migration Test"
	ses.Workspace = "/test"

	path := filepath.Join(dir, ses.ID+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(jsonlRecord{Type: "meta", SessionID: ses.ID, Title: ses.Title, Workspace: ses.Workspace})
	_ = enc.Encode(jsonlRecord{Type: "message", Message: &provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}})
	_ = enc.Encode(jsonlRecord{Type: "message", Message: &provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "hi there"}}}})
	f.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 || loaded.Messages[0].ID == "" {
		t.Fatalf("expected migration to assign message IDs, got %+v", loaded.Messages)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("migration loosened session file permissions: mode=%o, want 600", got)
	}
	if _, err := os.Stat(path + ".migrate.tmp"); !os.IsNotExist(err) {
		t.Fatal("migration temp file left behind")
	}
}

func TestCreateSessionRewriteTemp_CarriesOriginalMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	tmp := path + ".migrate.tmp"

	cases := []struct {
		name     string
		original os.FileMode // 0 = file absent
		stale    bool        // leftover 0644 temp from an interrupted run
		want     os.FileMode
	}{
		{"0600 original", 0600, false, 0600},
		{"0644 original is not tightened", 0644, false, 0644},
		{"missing original defaults to 0600", 0, false, 0600},
		{"stale 0644 temp is replaced, not reused", 0600, true, 0600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range []string{path, tmp} {
				_ = os.Remove(p)
			}
			if tc.original != 0 {
				if err := os.WriteFile(path, []byte("x"), tc.original); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, tc.original); err != nil {
					t.Fatal(err)
				}
			}
			if tc.stale {
				if err := os.WriteFile(tmp, []byte("stale"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			f, err := createSessionRewriteTemp(tmp, path)
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			info, err := os.Stat(tmp)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != tc.want {
				t.Fatalf("temp mode = %o, want %o", got, tc.want)
			}
		})
	}
}

// Session paths come from validSessionID-checked ids, so a ".." element can
// never be legitimate; the helper refuses one instead of passing it to the
// path-based syscalls.
func TestCreateSessionRewriteTemp_RejectsDotDotInEitherPath(t *testing.T) {
	// Built by concatenation: filepath.Join would clean the ".." away.
	dir := t.TempDir()
	cases := []struct{ name, tmp, path string }{
		{"dotdot in original", dir + "/s.jsonl.tmp", dir + "/../s.jsonl"},
		{"dotdot in temp", dir + "/../s.jsonl.tmp", dir + "/s.jsonl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if f, err := createSessionRewriteTemp(tc.tmp, tc.path); err == nil {
				f.Close()
				t.Fatalf("expected the '..' path to be rejected")
			}
		})
	}
	if _, err := os.Stat(dir + "/../s.jsonl.tmp"); !os.IsNotExist(err) {
		t.Fatal("rejected call must not create a temp file")
	}
}
