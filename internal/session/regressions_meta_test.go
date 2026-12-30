// meta regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue4538_test.go ----

func TestIssue4538_EnsureMetaSerializedWithAppenders(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := NewSession("zai", "ep", "model")
	ses.Title = "4538"

	ses.Messages = []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}}
	path := filepath.Join(dir, ses.ID+".jsonl")

	if err := store.EnsureMeta(ses); err != nil {
		t.Fatalf("EnsureMeta: %v", err)
	}
	const appenders = 8
	var wg sync.WaitGroup
	for i := 0; i < appenders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := jsonlRecord{Type: "message", Message: &provider.Message{
				ID:   fmt.Sprintf("m-%d", i),
				Role: "user",
				Content: []provider.ContentBlock{
					{Type: "text", Text: fmt.Sprintf("msg %d", i)},
				},
			}}
			if err := appendRecordLine(path, rec); err != nil {
				t.Errorf("appender %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, `"type":"meta"`) {
		t.Fatalf("meta record missing after concurrent appends:\n%s", content)
	}
	for i := 0; i < appenders; i++ {
		if !strings.Contains(content, fmt.Sprintf(`"id":"m-%d"`, i)) {
			t.Fatalf("appender %d record lost:\n%s", i, content)
		}
	}
}

// ---- from zz_issue4669_test.go ----

func TestEnsureMeta_PersistsTasksEnvAndPreview(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}

	ses := NewSession("test", "ep", "model")
	ses.Title = "t"
	ses.Preview = "first preview"
	ses.TasksEnvJSON = []byte(`{"branch":"main","head":"abc123","dirty":2}`)

	ses.Messages = []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}}}
	if err := store.EnsureMeta(ses); err != nil {
		t.Fatalf("EnsureMeta: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, ses.ID+".jsonl"))
	if err != nil {
		t.Fatalf("read session file: %v", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	var meta jsonlRecord
	found := false
	for dec.More() {
		var rec jsonlRecord
		if err := dec.Decode(&rec); err != nil {
			t.Fatalf("decode record: %v", err)
		}
		if rec.Type == "meta" {
			meta = rec
			found = true
		}
	}
	if !found {
		t.Fatal("no meta record written by EnsureMeta")
	}
	if string(meta.TasksEnvJSON) != string(ses.TasksEnvJSON) {
		t.Errorf("meta.TasksEnvJSON = %q, want %q (appendMetaLocked persists it; EnsureMeta must match)",
			string(meta.TasksEnvJSON), string(ses.TasksEnvJSON))
	}
	if meta.Preview != ses.Preview {
		t.Errorf("meta.Preview = %q, want %q", meta.Preview, ses.Preview)
	}
}

// ---- from zz_issue4717_test.go ----

func TestIssue4717UsageWritesExcludeMetaSerialization(t *testing.T) {
	store := &JSONLStore{dir: t.TempDir(), fullLoad: true}
	ses := &Session{
		ID:        "issue-4717-race",
		UpdatedAt: time.Now(),

		Messages: []provider.Message{{
			ID:      "m1",
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: "hi"}},
		}},
	}

	const rounds = 100
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			store.WithSessionLocked(ses, func() {
				ses.TokenUsage = ses.TokenUsage.Add(provider.TokenUsage{InputTokens: 1})
				ses.UpdatedAt = time.Now()
			})
		}
	}()

	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if err := store.SetTags(ses, []string{"race"}); err != nil {
				t.Errorf("SetTags: %v", err)
				return
			}
		}
	}()
	wg.Wait()

	if got := ses.TokenUsage.InputTokens; got != rounds {
		t.Fatalf("usage writes lost under contention: got %d, want %d", got, rounds)
	}
}
