package tui2

import (
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

func TestPersistNewSessionMessagesAppendsOnlyTail(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &session.Session{ID: "persist-test", Title: "Persist", Workspace: "/tmp", CreatedAt: time.Now()}
	msgs := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "one"}}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "two"}}},
	}
	persisted := map[string]int{}
	persistNewSessionMessages(st, ses, msgs, persisted)
	if persisted[ses.ID] != 2 {
		t.Fatalf("persisted count = %d", persisted[ses.ID])
	}
	loaded, err := st.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 || loaded.Messages[0].Content[0].Text != "one" {
		t.Fatalf("loaded messages = %+v", loaded.Messages)
	}
	msgs = append(msgs, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "three"}}})
	persistNewSessionMessages(st, ses, msgs, persisted)
	loaded, err = st.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 3 {
		t.Fatalf("after append loaded %d messages", len(loaded.Messages))
	}
	// Compaction shrink must not duplicate old records.
	persistNewSessionMessages(st, ses, msgs[:1], persisted)
	if persisted[ses.ID] != 1 {
		t.Fatalf("compaction count = %d", persisted[ses.ID])
	}
	loaded, _ = st.Load(ses.ID)
	if len(loaded.Messages) != 3 {
		t.Fatalf("compaction duplicated records: %d", len(loaded.Messages))
	}
}
