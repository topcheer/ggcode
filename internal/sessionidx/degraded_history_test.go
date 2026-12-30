package sessionidx

import (
	"os"
	"path/filepath"
	"testing"
)

// Session slimming (internal/session/slim.go) moves a session's
// pre-checkpoint messages to history/<id>.jsonl. The degraded source scan is
// the recall path for sessions without a usable index, so it must read both
// files under the same session id.
func TestScanSourceCoversArchivedHistory(t *testing.T) {
	dir := t.TempDir()
	live := `{"type":"message","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":"recent turn"}]}}` + "\n"
	archived := `{"type":"message","timestamp":"2025-12-31T00:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"archived needle-word turn"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sess-1.jsonl"), []byte(live), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "history"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "history", "sess-1.jsonl"), []byte(archived), 0o600); err != nil {
		t.Fatal(err)
	}

	res := scanSourceForTerms(dir, "sess-1", []string{"needle-word"}, 5)
	if len(res) != 1 || res[0].SessionID != "sess-1" || res[0].Role != roleToByte("assistant") {
		t.Fatalf("archived-only term: got %+v, want one assistant hit for sess-1", res)
	}
	res = scanSourceForTerms(dir, "sess-1", []string{"turn"}, 5)
	if len(res) != 2 {
		t.Fatalf("term in both files: got %d hits, want 2 (live first, then history)", len(res))
	}
	if res = scanSourceForTerms(dir, "sess-2", []string{"turn"}, 5); len(res) != 0 {
		t.Fatalf("unknown session: got %+v, want none", res)
	}
	// limit applies across both files.
	if res = scanSourceForTerms(dir, "sess-1", []string{"turn"}, 1); len(res) != 1 || res[0].Line != live[:len(live)-1] {
		t.Fatalf("limit 1: got %+v, want the live-file hit only", res)
	}
}
