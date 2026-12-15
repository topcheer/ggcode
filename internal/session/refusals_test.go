package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

func newRefusalTestStore(t *testing.T) *JSONLStore {
	t.Helper()
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	return store
}

func refusalIDs(rules []RefusalRule) []int {
	out := make([]int, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.ID)
	}
	return out
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A rule lives as long as its session: records fold in order, a removal
// drops exactly the rule it names, and the order is the order they were
// given in.
func TestRefusalRecordsFoldInOrder(t *testing.T) {
	store := newRefusalTestStore(t)
	base := time.Now().UTC().Add(-time.Minute)
	events := []RefusalEvent{
		{ID: 1, Rule: "不要修改 package.json", Targets: []RefusalTarget{{Kind: RefusalTargetPath, Value: "package.json"}}, At: base},
		{ID: 2, Rule: "never git push --force", Targets: []RefusalTarget{{Kind: RefusalTargetCommand, Value: "git push --force"}}, At: base.Add(time.Second)},
		{ID: 3, Rule: "keep answers short", At: base.Add(2 * time.Second)},
		{ID: 1, Removed: true, At: base.Add(3 * time.Second)},
	}
	for _, ev := range events {
		if err := store.AppendRefusalEvent("sess-rules", ev); err != nil {
			t.Fatalf("AppendRefusalEvent: %v", err)
		}
	}

	ses, err := store.Load("sess-rules")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := refusalIDs(ses.Refusals); !sameInts(got, []int{2, 3}) {
		t.Fatalf("live rules after the fold are %v, want [2 3]", got)
	}
	if ses.Refusals[0].Rule != "never git push --force" || len(ses.Refusals[0].Targets) != 1 ||
		ses.Refusals[0].Targets[0].Value != "git push --force" {
		t.Fatalf("rule 2 did not round-trip with its target: %+v", ses.Refusals[0])
	}
	if len(ses.Refusals[1].Targets) != 0 {
		t.Fatalf("rule 3 is advisory and must stay without targets: %+v", ses.Refusals[1])
	}
}

// The session file is rewritten when messages are edited or the session is
// saved; refusal records must survive that like the instruction records do.
func TestRefusalRecordsSurviveSessionRewrites(t *testing.T) {
	store := newRefusalTestStore(t)
	ses := &Session{ID: "sess-rewrite", Workspace: "/w", Vendor: "v", Model: "m"}
	for _, m := range []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "don't touch a.go"}}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "ok"}}},
	} {
		ses.Messages = append(ses.Messages, m)
	}
	if err := store.Save(ses); err != nil {
		t.Fatalf("Save: %v", err)
	}
	ev := RefusalEvent{ID: 1, Rule: "don't touch a.go", Targets: []RefusalTarget{{Kind: RefusalTargetPath, Value: "a.go"}}}
	if err := store.AppendRefusalEvent(ses.ID, ev); err != nil {
		t.Fatalf("AppendRefusalEvent: %v", err)
	}

	ses.Messages = append(ses.Messages, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "more"}}})
	if err := store.Save(ses); err != nil {
		t.Fatalf("Save after the rule: %v", err)
	}

	reloaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if n := len(reloaded.Refusals); n != 1 || reloaded.Refusals[0].Rule != "don't touch a.go" {
		t.Fatalf("the rule did not survive the session save: %+v", reloaded.Refusals)
	}
}

func TestRefusalRecordsRejectWhatTheyCannotFold(t *testing.T) {
	store := newRefusalTestStore(t)
	if err := store.AppendRefusalEvent("", RefusalEvent{ID: 1, Rule: "x"}); err == nil {
		t.Fatal("an empty session id must be refused")
	}
	for i, ev := range []RefusalEvent{
		{Rule: "no id"},    // no id
		{ID: 4, Rule: " "}, // no rule text
	} {
		if err := store.AppendRefusalEvent("sess-bad", ev); err == nil {
			t.Fatalf("event %d must be refused: %+v", i, ev)
		}
	}
	// A removal of a rule that was never given is not an error; it folds to nothing.
	if err := store.AppendRefusalEvent("sess-bad", RefusalEvent{ID: 9, Removed: true}); err != nil {
		t.Fatalf("removal of an unknown rule: %v", err)
	}
	ses, err := store.Load("sess-bad")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(ses.Refusals) != 0 {
		t.Fatalf("want no live rules, got %+v", ses.Refusals)
	}
}

// The agent's gate protects the session file by its real path, so the store
// has to name it.
func TestSessionFilePathIsInsideTheStore(t *testing.T) {
	store := newRefusalTestStore(t)
	p := store.SessionFilePath("sess-path")
	if filepath.Dir(p) != store.Dir() || filepath.Base(p) != "sess-path.jsonl" {
		t.Fatalf("SessionFilePath = %q, want <dir>/sess-path.jsonl with dir %q", p, store.Dir())
	}
	if !fileExists(p) {
		_ = os.WriteFile(p, []byte(""), 0o600)
	}
	if got := store.SessionFilePath("../escape"); filepath.Dir(got) != store.Dir() {
		t.Fatalf("an invalid id must not escape the store dir: %q", got)
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

var _ = json.Marshal
