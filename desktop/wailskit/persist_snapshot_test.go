package wailskit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

func TestAppendPersistMessage_TargetsCapturedSession(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	b := &ChatBridge{}
	ses := &session.Session{ID: "cap-1"}

	b.appendPersistMessage(store, ses, provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{{Type: "text", Text: "captured"}},
	})

	raw, err := os.ReadFile(filepath.Join(dir, "cap-1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("JSONL line not valid JSON: %v\n%s", err, raw)
	}
	if got["session_id"] != "cap-1" {
		t.Fatalf("persisted to wrong session: %v", got["session_id"])
	}
}
