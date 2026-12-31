// load regression pins, consolidated from the per-issue test files named in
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

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/util"
)

// ---- from zz_531_regression_test.go ----

func TestLoadWithOptions_ReleasesStoreLock(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	store, _ := NewJSONLStore(dir)
	id := "lock-release-session"
	path := filepath.Join(dir, id+".jsonl")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	if err := enc.Encode(jsonlRecord{Type: "meta", SessionID: id, Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:      "m1",
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: "hi"}},
		},
		Timestamp: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if _, err := store.LoadWithOptions(id, true); err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}

	done := make(chan struct{})
	go func() {
		store.SetFullLoad(false)
		store.SetFullLoad(true)
		close(done)
	}()
	select {
	case <-done:

	case <-time.After(2 * time.Second):
		t.Fatal("LoadWithOptions left the store mutex locked (#531 Bug A)")
	}

	if _, err := store.Load(id); err != nil {
		t.Fatalf("Load after LoadWithOptions: %v", err)
	}
}

func TestEnsureMeta_DoesNotTruncateExistingFile(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	storeA, _ := NewJSONLStore(dir)
	id := "toctou-session"
	path := filepath.Join(dir, id+".jsonl")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(jsonlRecord{Type: "meta", SessionID: id, Title: "B"}); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:      "b-msg-1",
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: "from process B"}},
		},
		Timestamp: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	f.Close()

	ses := NewSession("test", "test", "test")
	ses.ID = id
	ses.Messages = []provider.Message{{
		ID:      "a-msg",
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: "user text"}},
	}}

	if err := storeA.EnsureMeta(ses); err != nil {
		t.Fatalf("EnsureMeta on existing file: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines int
	for _, b := range data {
		if b == '\n' {
			lines++
		}
	}
	if lines != 2 {
		t.Fatalf("EnsureMeta truncated the session file: expected 2 lines (meta + message), got %d", lines)
	}
	loaded, err := storeA.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].ID != "b-msg-1" {
		t.Fatalf("process B's message was lost: got %v", loaded.Messages)
	}
}

func TestEnsureMeta_ConcurrentStoresNoTruncation(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	storeA, _ := NewJSONLStore(dir)
	storeB, _ := NewJSONLStore(dir)
	id := "concurrent-toctou"

	ses := NewSession("test", "test", "test")
	ses.ID = id
	ses.Messages = []provider.Message{{
		ID:      "a-msg",
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: "user text"}},
	}}

	if err := storeA.EnsureMeta(ses); err != nil {
		t.Fatal(err)
	}

	const iterations = 200
	appended := make([]*provider.Message, 0, iterations)
	for i := 0; i < iterations; i++ {
		msg := &provider.Message{
			ID:      fmt.Sprintf("b-msg-%d", i),
			Role:    "assistant",
			Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("append %d", i)}},
		}
		appended = append(appended, msg)

		bSes := &Session{ID: id, Title: ses.Title, Workspace: ses.Workspace}
		bSes.Messages = []provider.Message{{
			ID:      "b-user",
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: "user text"}},
		}}
		if err := storeB.AppendMessageToDisk(bSes, *msg); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}

		if err := storeA.EnsureMeta(ses); err != nil {
			t.Fatalf("EnsureMeta %d: %v", i, err)
		}
	}

	loaded, err := storeA.LoadWithOptions(id, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != iterations {
		t.Fatalf("truncation detected: expected %d messages, got %d", iterations, len(loaded.Messages))
	}
	if loaded.Messages[0].ID != "b-msg-0" || loaded.Messages[iterations-1].ID != fmt.Sprintf("b-msg-%d", iterations-1) {
		t.Fatalf("unexpected message range: first=%s last=%s", loaded.Messages[0].ID, loaded.Messages[iterations-1].ID)
	}
}

func writeWindowBoundaryJSONL(t *testing.T, dir, id string) (exactBoundaryID string) {
	t.Helper()
	path := filepath.Join(dir, id+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)

	now := time.Now()
	last := now.Add(-1 * time.Hour)
	cutoff := last.Add(-RecentMessageWindow)

	for i := 0; i < recentMessageThreshold-2; i++ {
		rec := jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      fmt.Sprintf("old-%d", i),
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("old %d", i)}},
			},
			Timestamp: now.Add(-48 * time.Hour).Add(time.Duration(i) * time.Second),
		}
		if err := enc.Encode(rec); err != nil {
			t.Fatal(err)
		}
	}

	victim := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:      "victim-boundary",
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: "just outside window"}},
		},
		Timestamp: cutoff.Add(-time.Second),
	}
	if err := enc.Encode(victim); err != nil {
		t.Fatal(err)
	}

	exact := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:      "exact-24h",
			Role:    "assistant",
			Content: []provider.ContentBlock{{Type: "text", Text: "exactly 24h before last"}},
		},
		Timestamp: cutoff,
	}
	if err := enc.Encode(exact); err != nil {
		t.Fatal(err)
	}

	final := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:      "final-msg",
			Role:    "assistant",
			Content: []provider.ContentBlock{{Type: "text", Text: "newest"}},
		},
		Timestamp: last,
	}
	if err := enc.Encode(final); err != nil {
		t.Fatal(err)
	}
	return "exact-24h"
}

func TestWindowedLoad_BoundaryOffsets(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	store, _ := NewJSONLStore(dir)
	id := "window-boundary"
	exactID := writeWindowBoundaryJSONL(t, dir, id)

	loaded, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}

	if len(loaded.Messages) != 2 {
		ids := make([]string, 0, len(loaded.Messages))
		for _, m := range loaded.Messages {
			ids = append(ids, m.ID)
		}
		t.Fatalf("expected 2 in-window messages, got %d: %v", len(loaded.Messages), ids)
	}
	if loaded.Messages[0].ID != exactID {
		t.Errorf("first in-window message should be the exactly-24h message %q, got %q", exactID, loaded.Messages[0].ID)
	}
	for _, m := range loaded.Messages {
		if m.ID == "victim-boundary" {
			t.Error("message outside the window whose line-end offset equals msgCutoff was retained (#531 Bug D)")
		}
	}

	full, err := store.LoadWithOptions(id, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Messages) != recentMessageThreshold+1 {
		t.Fatalf("full load expected %d messages, got %d", recentMessageThreshold+1, len(full.Messages))
	}
}

// ---- from zz_dedup_retry_test.go ----

func mkUser2324(text string) provider.Message {
	return provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func mkAssistant2324(text string) provider.Message {
	return provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func append2324(t *testing.T, store *JSONLStore, ses *Session, msg provider.Message) {
	t.Helper()
	if err := store.AppendMessageToDisk(ses, msg); err != nil {
		t.Fatal(err)
	}
}

func userTurnTexts(msgs []provider.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

func TestLoadDedupesNonConsecutiveIdenticalUserTurns(t *testing.T) {
	store, ses := newStoreSession2324(t, "autopilot-victim")
	for round := 0; round < 4; round++ {
		append2324(t, store, ses, mkUser2324("自动推进 GGTerm 终端模拟器开发。不限方向。"))
		append2324(t, store, ses, mkAssistant2324("working on it..."))
		append2324(t, store, ses, mkUser2324("Strategist guidance budget is exhausted. Review the original goal."))
		append2324(t, store, ses, mkAssistant2324("retrying with fresh plan"))
	}
	loaded, err := store.LoadWithOptions("autopilot-victim", true)
	if err != nil {
		t.Fatal(err)
	}
	got := userTurnTexts(loaded.Messages)
	if len(got) != 2 {
		t.Fatalf("4+4 interleaved identical turns must collapse to 2 distinct, got %d: %v", len(got), got)
	}
	if got[0] != "自动推进 GGTerm 终端模拟器开发。不限方向。" {
		t.Fatalf("first kept turn wrong: %q", got[0])
	}
	if ctxGot := userTurnTexts(loaded.ContextMessages); len(ctxGot) != 2 {
		t.Fatalf("LLM context must dedupe identically, got %d user turns", len(ctxGot))
	}
}

func TestLoadKeepsDistinctUsers(t *testing.T) {
	store, ses := newStoreSession2324(t, "distinct")
	append2324(t, store, ses, mkUser2324("question A"))
	append2324(t, store, ses, mkUser2324("question A?"))
	append2324(t, store, ses, mkAssistant2324("answers"))
	append2324(t, store, ses, mkUser2324("question A"))
	loaded, err := store.LoadWithOptions("distinct", true)
	if err != nil {
		t.Fatal(err)
	}
	got := userTurnTexts(loaded.Messages)
	if len(got) != 2 {
		t.Fatalf("A and A? survive, the A copy drops: got %v", got)
	}
}

func newStoreSession2324(t *testing.T, id string) (*JSONLStore, *Session) {
	t.Helper()
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &Session{ID: id}
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	return store, ses
}

// ---- from zz_issue657_test.go ----

func TestAppendRecordLines_TerminatesTornTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")

	good := `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"ok"}]}}`
	torn := `{"type":"mess`
	if err := os.WriteFile(path, []byte(good+"\n"+torn), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			Role:    "assistant",
			Content: []provider.ContentBlock{{Type: "text", Text: "next record"}},
		},
	}
	if err := appendRecordLines(path, []jsonlRecord{rec}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines (good, torn residue, new record), got %d: %q", len(lines), data)
	}
	if lines[1] != torn {
		t.Fatalf("torn residue must stay on its own line, got %q", lines[1])
	}
	var check jsonlRecord
	if err := json.Unmarshal([]byte(lines[2]), &check); err != nil {
		t.Fatalf("appended record must be its own valid JSON line, got %q: %v", lines[2], err)
	}
	if check.Message == nil || check.Message.Role != "assistant" {
		t.Fatalf("appended record content mismatch: %+v", check)
	}
}

func TestAppendThenLoad_TornTailDoesNotEatNextRecord(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
	ses.Title = "Crash Session"
	ses.Workspace = "/tmp/ws-657"
	ses.Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "before crash"}}},
	}
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMetaToDisk(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessagesBatchToDisk(ses, ses.Messages); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, ses.ID+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"usage","usage_entry":{"to`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	ses.Messages = []provider.Message{
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "after crash"}}},
	}
	if err := store.AppendMessagesBatchToDisk(ses, ses.Messages); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	var sawBefore, sawAfter bool
	for _, m := range loaded.Messages {
		for _, b := range m.Content {
			if strings.Contains(b.Text, "before crash") {
				sawBefore = true
			}
			if strings.Contains(b.Text, "after crash") {
				sawAfter = true
			}
		}
	}
	if !sawBefore || !sawAfter {
		t.Fatalf("torn tail must not eat the next record: before=%v after=%v", sawBefore, sawAfter)
	}
}

func TestTerminateTornTail(t *testing.T) {
	dir := t.TempDir()

	p1 := filepath.Join(dir, "clean.jsonl")
	if err := os.WriteFile(p1, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f1, err := os.OpenFile(p1, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := terminateTornTail(f1); err != nil {
		t.Fatal(err)
	}
	f1.Close()
	d1, _ := os.ReadFile(p1)
	if string(d1) != "a\n" {
		t.Fatalf("clean tail must be untouched, got %q", d1)
	}

	p2 := filepath.Join(dir, "torn.jsonl")
	if err := os.WriteFile(p2, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	f2, err := os.OpenFile(p2, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := terminateTornTail(f2); err != nil {
		t.Fatal(err)
	}
	f2.Close()
	d2, _ := os.ReadFile(p2)
	if string(d2) != "a\n" {
		t.Fatalf("torn tail must gain one newline, got %q", d2)
	}

	p3 := filepath.Join(dir, "empty.jsonl")
	f3, err := os.OpenFile(p3, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := terminateTornTail(f3); err != nil {
		t.Fatal(err)
	}
	f3.Close()
	st, err := os.Stat(p3)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 0 {
		t.Fatalf("empty file must stay empty, got %d bytes", st.Size())
	}
}

// ---- from zz_load_passes_test.go ----

// Load-pass budget pins (PR B of the memory-optimization series). The
// 2026-12-26 seat survey found an almost idle TUI seat allocating ~2.2 GB per
// 30 minutes inside loadSession: five full passes over every long session
// file per Load. These tests pin the two-pass load: the pass names come from
// the loadPassHook seam, the golden cutoff values from the pre-fusion code.

// goldenBase anchors every fused-cutoff fixture timestamp. The window is
// relative to the last dialogue record, not to now, so fixed timestamps make
// the golden table time-independent.
var goldenBase = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)

func goldenMessageLine(t *testing.T, rec jsonlRecord) string {
	t.Helper()
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// goldenDialogue emits n alternating user/assistant message records with
// globally unique IDs/texts (first..first+n-1), starting at ts and spaced step.
func goldenDialogue(t *testing.T, n, first int, ts time.Time, step time.Duration) []string {
	t.Helper()
	lines := make([]string, 0, n)
	for i := 0; i < n; i++ {
		role := "user"
		if (first+i)%2 == 1 {
			role = "assistant"
		}
		lines = append(lines, goldenMessageLine(t, jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      fmt.Sprintf("m%d", first+i),
				Role:    role,
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("turn %d", first+i)}},
			},
			Timestamp: ts.Add(time.Duration(i) * step),
		}))
	}
	return lines
}

// goldenSystemNotes emits n system-note records (no dialogue role) at ts.
func goldenSystemNotes(t *testing.T, n, first int, ts time.Time) []string {
	t.Helper()
	lines := make([]string, 0, n)
	for i := 0; i < n; i++ {
		lines = append(lines, goldenMessageLine(t, jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      fmt.Sprintf("m%d", first+i),
				Role:    "system",
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("[note %d]", first+i)}},
			},
			Timestamp: ts,
		}))
	}
	return lines
}

// goldenWant is what a load of the fixture must produce. The cutoff/total
// pair is findMessageCutoff's contract; messages/context/noteHead/notes are
// loadSession's.
type goldenWant struct {
	cutoff   int64
	total    int
	messages int
	context  int
	noteHead bool
	notes    int
}

// goldenFixture is one on-disk session for the fused-cutoff golden table.
type goldenFixture struct {
	name string
	id   string
	// lines yields the raw JSONL lines (no terminator); crlf switches the
	// terminator to \r\n.
	lines func(t *testing.T) []string
	crlf  bool
	want  goldenWant
}

func goldenFixtures() []goldenFixture {
	old := func(t *testing.T) []string {
		return goldenDialogue(t, 400, 0, goldenBase.Add(-100*time.Hour), time.Minute)
	}
	recent := func(t *testing.T) []string {
		return goldenDialogue(t, 200, 400, goldenBase.Add(-10*time.Hour), time.Minute)
	}
	// want values below were recorded from the pre-fusion code path
	// (findMessageCutoff pre-scan + main loop) on main@621c43bd2 BEFORE
	// loadSession was changed; the fused pass must reproduce them exactly.
	return []goldenFixture{
		{name: "long-windowed", id: "golden-long", lines: func(t *testing.T) []string {
			return append(old(t), recent(t)...)
		}, want: goldenWant{cutoff: 123180, total: 600, messages: 200, context: 201, noteHead: true, notes: 1}},
		{name: "under-threshold", id: "golden-short", lines: func(t *testing.T) []string {
			return goldenDialogue(t, 50, 0, goldenBase.Add(-time.Hour), time.Minute)
		}, want: goldenWant{cutoff: 0, total: 50, messages: 50, context: 50}},
		{name: "malformed-line", id: "golden-malformed", lines: func(t *testing.T) []string {
			// A truncated message record: counted by the raw scan (quickRecordType
			// sees "message"), skipped by the JSON decode.
			broken := `{"type":"message","timestamp":"` + goldenBase.Add(-95*time.Hour).Format(time.RFC3339) + `","message":{"role":"user","content":[{"type":"text","text":"broken"`
			return append(append(append([]string{}, goldenDialogue(t, 100, 0, goldenBase.Add(-100*time.Hour), time.Minute)...), broken), append(goldenDialogue(t, 300, 100, goldenBase.Add(-93*time.Hour), time.Minute), recent(t)...)...)
		}, want: goldenWant{cutoff: 123300, total: 601, messages: 200, context: 201, noteHead: true, notes: 1}},
		{name: "overlong-line", id: "golden-overlong", lines: func(t *testing.T) []string {
			// > 10 MB: skipped by readLineLimitedCounted in every pass.
			huge := `{"type":"message","timestamp":"` + goldenBase.Add(-95*time.Hour).Format(time.RFC3339) + `","message":{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("a", 10*1024*1024+512) + `"}]}}`
			return append(append(append([]string{}, goldenDialogue(t, 100, 0, goldenBase.Add(-100*time.Hour), time.Minute)...), huge), append(goldenDialogue(t, 300, 100, goldenBase.Add(-93*time.Hour), time.Minute), recent(t)...)...)
		}, want: goldenWant{cutoff: 10609570, total: 600, messages: 200, context: 201, noteHead: true, notes: 1}},
		{name: "note-only-tail", id: "golden-notetail", lines: func(t *testing.T) []string {
			dialogue := goldenDialogue(t, 500, 0, goldenBase.Add(-100*time.Hour), 5*time.Minute)
			return append(dialogue, goldenSystemNotes(t, 10, 500, goldenBase.Add(-time.Hour))...)
		}, want: goldenWant{cutoff: 64871, total: 510, messages: 299, context: 201, noteHead: true, notes: 1}},
		{name: "crlf", id: "golden-crlf", crlf: true, lines: func(t *testing.T) []string {
			return append(old(t), recent(t)...)
		}, want: goldenWant{cutoff: 123580, total: 600, messages: 200, context: 201, noteHead: true, notes: 1}},
		{name: "zero-timestamp-record", id: "golden-zerots", lines: func(t *testing.T) []string {
			// Record 300 carries no timestamp: #709 keeps it inside the window.
			lines := goldenDialogue(t, 400, 0, goldenBase.Add(-100*time.Hour), time.Minute)
			lines[300] = goldenMessageLine(t, jsonlRecord{Type: "message", Message: &provider.Message{
				ID: "m300", Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "turn 300"}},
			}})
			return append(lines, recent(t)...)
		}, want: goldenWant{cutoff: 92330, total: 600, messages: 300, context: 201, noteHead: true, notes: 1}},
	}
}

func (f goldenFixture) write(t *testing.T, dir string) string {
	t.Helper()
	lines := f.lines(t)
	term := "\n"
	if f.crlf {
		term = "\r\n"
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteString(term)
	}
	path := filepath.Join(dir, f.id+".jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func goldenFixtureByName(name string) goldenFixture {
	for _, f := range goldenFixtures() {
		if f.name == name {
			return f
		}
	}
	panic("unknown golden fixture " + name)
}

// isNoteHead is an independent check for the synthetic truncation note: the
// prefix capContextTail writes, without going through the helper under test.
func isNoteHead(m provider.Message) bool {
	return len(m.Content) > 0 && m.Content[0].Type == "text" && strings.HasPrefix(m.Content[0].Text, "[Note: ")
}

// recordLoadPasses runs fn and returns every file pass it made, in order,
// through the loadPassHook seam. Safe for concurrent loads inside fn.
func recordLoadPasses(t *testing.T, fn func()) []string {
	t.Helper()
	var mu sync.Mutex
	var passes []string
	prev := loadPassHook
	loadPassHook = func(pass string) {
		mu.Lock()
		passes = append(passes, pass)
		mu.Unlock()
	}
	t.Cleanup(func() { loadPassHook = prev })
	fn()
	loadPassHook = prev
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), passes...)
}

func passesEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestLoadFusedCutoffMatchesFindMessageCutoff(t *testing.T) {
	for _, f := range goldenFixtures() {
		dir := t.TempDir()
		path := f.write(t, dir)
		store, err := NewJSONLStore(dir)
		if err != nil {
			t.Fatal(err)
		}

		// The kept pre-fusion function still agrees with the golden values.
		cutoff, total, _ := findMessageCutoff(path)
		if cutoff != f.want.cutoff || total != f.want.total {
			t.Errorf("%s: findMessageCutoff = (%d, %d), want golden (%d, %d)", f.name, cutoff, total, f.want.cutoff, f.want.total)
		}

		// The fused main pass derives the same window while it decodes.
		var fusedCutoff int64
		var fusedTotal int
		prevWindow := loadWindowHook
		loadWindowHook = func(c int64, n int, _ time.Time) { fusedCutoff, fusedTotal = c, n }
		ses, err := store.Load(f.id)
		loadWindowHook = prevWindow
		if err != nil {
			t.Fatalf("%s: Load: %v", f.name, err)
		}
		if fusedCutoff != f.want.cutoff || fusedTotal != f.want.total {
			t.Errorf("%s: fused cutoff/total = (%d, %d), want golden (%d, %d)", f.name, fusedCutoff, fusedTotal, f.want.cutoff, f.want.total)
		}
		if len(ses.Messages) != f.want.messages {
			t.Errorf("%s: len(Messages) = %d, want %d", f.name, len(ses.Messages), f.want.messages)
		}
		if len(ses.ContextMessages) != f.want.context {
			t.Errorf("%s: len(ContextMessages) = %d, want %d", f.name, len(ses.ContextMessages), f.want.context)
		}
		if len(ses.ContextMessages) == 0 {
			t.Fatalf("%s: no context messages", f.name)
		}
		if got := isNoteHead(ses.ContextMessages[0]); got != f.want.noteHead {
			t.Errorf("%s: ContextMessages[0] is truncation note = %v, want %v", f.name, got, f.want.noteHead)
		}
		notes := 0
		for _, m := range ses.ContextMessages {
			if isNoteHead(m) {
				notes++
			}
		}
		if notes != f.want.notes {
			t.Errorf("%s: truncation notes in ContextMessages = %d, want %d", f.name, notes, f.want.notes)
		}
	}
}

func TestLoadWindowedSession_TwoPasses(t *testing.T) {
	f := goldenFixtureByName("long-windowed")
	dir := t.TempDir()
	f.write(t, dir)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		load  func() (*Session, error)
		want  []string
		msgs  int
		noted bool
	}{
		{"first load in this process still runs the one-time migration scans",
			func() (*Session, error) { return store.Load(f.id) },
			[]string{"checkpoint-scan", "migrate-scan", "main"}, 200, true},
		{"steady-state windowed load reads the file exactly once",
			func() (*Session, error) { return store.Load(f.id) },
			[]string{"main"}, 200, true},
		{"fullLoad (LoadWithOptions true) is window-free but still one pass",
			func() (*Session, error) { return store.LoadWithOptions(f.id, true) },
			[]string{"main"}, 600, true},
		{"back to windowed after fullLoad",
			func() (*Session, error) { return store.Load(f.id) },
			[]string{"main"}, 200, true},
	}
	for _, tc := range cases {
		var ses *Session
		var err error
		passes := recordLoadPasses(t, func() { ses, err = tc.load() })
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !passesEqual(passes, tc.want) {
			t.Errorf("%s: passes = %v, want %v", tc.name, passes, tc.want)
		}
		if len(ses.Messages) != tc.msgs {
			t.Errorf("%s: len(Messages) = %d, want %d", tc.name, len(ses.Messages), tc.msgs)
		}
		if got := isNoteHead(ses.ContextMessages[0]); got != tc.noted {
			t.Errorf("%s: ContextMessages[0] is truncation note = %v, want %v", tc.name, got, tc.noted)
		}
	}
}

// loadPassesOfLoads runs n loads of id through the store and returns the
// passes of each, in order.
func loadPassesOfLoads(t *testing.T, store *JSONLStore, id string, n int) [][]string {
	t.Helper()
	out := make([][]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, recordLoadPasses(t, func() {
			if _, err := store.Load(id); err != nil {
				t.Errorf("load %d: %v", i+1, err)
			}
		}))
	}
	return out
}

// writeLegacyCheckpointSession writes a session with an OLD-format checkpoint
// (CheckpointMessages, no checkpoint_summary_msg_id) that migrateMessageIDs
// rewrites on first load, like the #558 fixture.
func writeLegacyCheckpointSession(t *testing.T, dir, id string) string {
	t.Helper()
	path := filepath.Join(dir, id+".jsonl")
	writeJSONLLine(t, path, jsonlRecord{Type: "meta", SessionID: id, Title: "legacy", Workspace: dir})
	stale := goldenBase.Add(-48 * time.Hour)
	for i := 0; i < 550; i++ {
		writeJSONLLine(t, path, jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("stale %d", i)}},
			},
			Timestamp: stale.Add(time.Duration(i) * time.Millisecond),
		})
	}
	writeJSONLLine(t, path, jsonlRecord{
		Type:      "checkpoint",
		SessionID: id,
		CheckpointMessages: []provider.Message{
			summaryMessageForMigration(),
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "stale 549"}}},
		},
	})
	for i := 0; i < 30; i++ {
		writeJSONLLine(t, path, jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      fmt.Sprintf("recent-%d", i),
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("recent %d", i)}},
			},
			Timestamp: goldenBase.Add(time.Duration(i) * time.Second),
		})
	}
	return path
}

func TestLoadMigrationCheckedOncePerFile(t *testing.T) {
	cases := []struct {
		name string
		// steps writes the fixture and returns the per-load passes.
		steps func(t *testing.T, dir string) [][]string
		want  [][]string
	}{
		{"never-compacted session: scans once, then never again",
			func(t *testing.T, dir string) [][]string {
				f := goldenFixtureByName("long-windowed")
				f.write(t, dir)
				store, _ := NewJSONLStore(dir)
				return loadPassesOfLoads(t, store, f.id, 3)
			},
			[][]string{{"checkpoint-scan", "migrate-scan", "main"}, {"main"}, {"main"}}},
		{"this process appends: the new file version is re-checked once",
			func(t *testing.T, dir string) [][]string {
				f := goldenFixtureByName("long-windowed")
				f.write(t, dir)
				store, _ := NewJSONLStore(dir)
				out := loadPassesOfLoads(t, store, f.id, 1)
				ses, err := store.Load(f.id)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.AppendMessageToDisk(ses, provider.Message{ID: "m600", Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "turn 600"}}}); err != nil {
					t.Fatal(err)
				}
				return append(out, loadPassesOfLoads(t, store, f.id, 2)...)
			},
			[][]string{{"checkpoint-scan", "migrate-scan", "main"}, {"checkpoint-scan", "migrate-scan", "main"}, {"main"}}},
		{"rewritten by the migration: the next load verifies the new version",
			func(t *testing.T, dir string) [][]string {
				const id = "mig-once"
				path := writeLegacyCheckpointSession(t, dir, id)
				store, _ := NewJSONLStore(dir)
				out := loadPassesOfLoads(t, store, id, 1)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(data), `"checkpoint_summary_msg_id"`) {
					t.Fatal("test setup: migrateMessageIDs did not rewrite the file - scenario invalid")
				}
				return append(out, loadPassesOfLoads(t, store, id, 2)...)
			},
			[][]string{{"checkpoint-scan", "migrate-scan", "main"}, {"checkpoint-scan", "main"}, {"main"}}},
		{"flock held by another process: the skipped scan is not a check",
			func(t *testing.T, dir string) [][]string {
				f := goldenFixtureByName("long-windowed")
				path := f.write(t, dir)
				store, _ := NewJSONLStore(dir)
				if err := os.Mkdir(path+".flock", 0o755); err != nil {
					t.Fatal(err)
				}
				out := loadPassesOfLoads(t, store, f.id, 1)
				if err := os.Remove(path + ".flock"); err != nil {
					t.Fatal(err)
				}
				return append(out, loadPassesOfLoads(t, store, f.id, 2)...)
			},
			[][]string{{"main"}, {"checkpoint-scan", "migrate-scan", "main"}, {"main"}}},
	}
	for _, tc := range cases {
		got := tc.steps(t, t.TempDir())
		if len(got) != len(tc.want) {
			t.Fatalf("%s: %d loads recorded, want %d", tc.name, len(got), len(tc.want))
		}
		for i := range got {
			if !passesEqual(got[i], tc.want[i]) {
				t.Errorf("%s: load %d passes = %v, want %v", tc.name, i+1, got[i], tc.want[i])
			}
		}
	}

	// Concurrent loads of one id: the flock serialises the scan, the first
	// goroutine marks the version and the rest skip it - under -race.
	dir := t.TempDir()
	f := goldenFixtureByName("long-windowed")
	f.write(t, dir)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := make(map[string]int)
	results := make([]int, 8)
	prev := loadPassHook
	loadPassHook = func(pass string) {
		mu.Lock()
		counts[pass]++
		mu.Unlock()
	}
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				ses, err := store.Load(f.id)
				if err != nil {
					t.Errorf("goroutine %d load %d: %v", g, i, err)
					return
				}
				results[g] = len(ses.Messages)
			}
		}(g)
	}
	wg.Wait()
	loadPassHook = prev
	if counts["migrate-scan"] != 1 || counts["checkpoint-scan"] != 1 {
		t.Errorf("concurrent loads: checkpoint-scan=%d migrate-scan=%d, want 1 each (the scan must run exactly once per file version)", counts["checkpoint-scan"], counts["migrate-scan"])
	}
	for g, n := range results {
		if n != 200 {
			t.Errorf("goroutine %d loaded %d messages, want 200", g, n)
		}
	}
}

func TestLoadTruncationNoteSkipsBackfill(t *testing.T) {
	// 300 ID-bearing messages, no checkpoint: ContextMessages is the capped
	// tail (note + 200). idlessAt names the one on-disk user message without
	// an ID (-1 for none).
	cases := []struct {
		name           string
		idlessAt       int
		wantFirst      []string
		wantSecond     []string
		wantBackfilled bool
	}{
		{"truncation note alone never triggers the backfill pass", -1,
			[]string{"checkpoint-scan", "migrate-scan", "main"}, []string{"main"}, false},
		{"a genuinely ID-less on-disk user message is still backfilled", 250,
			[]string{"checkpoint-scan", "migrate-scan", "main", "backfill"}, []string{"checkpoint-scan", "migrate-scan", "main"}, true},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		const id = "note-backfill"
		path := filepath.Join(dir, id+".jsonl")
		lines := goldenDialogue(t, 300, 0, goldenBase.Add(-time.Hour), time.Second)
		if tc.idlessAt >= 0 {
			lines[tc.idlessAt] = goldenMessageLine(t, jsonlRecord{
				Type: "message",
				Message: &provider.Message{
					Role:    "user",
					Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("turn %d", tc.idlessAt)}},
				},
				Timestamp: goldenBase.Add(-time.Hour).Add(time.Duration(tc.idlessAt) * time.Second),
			})
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		store, err := NewJSONLStore(dir)
		if err != nil {
			t.Fatal(err)
		}

		var ses *Session
		first := recordLoadPasses(t, func() { ses, err = store.Load(id) })
		if err != nil {
			t.Fatalf("%s: first load: %v", tc.name, err)
		}
		if !passesEqual(first, tc.wantFirst) {
			t.Errorf("%s: first load passes = %v, want %v", tc.name, first, tc.wantFirst)
		}
		if len(ses.ContextMessages) == 0 || !isNoteHead(ses.ContextMessages[0]) {
			t.Errorf("%s: ContextMessages[0] must still be the truncation note, got %+v", tc.name, ses.ContextMessages[0])
		}
		if got := isTruncationNoteMessage(&ses.ContextMessages[0]); !got {
			t.Errorf("%s: isTruncationNoteMessage(ContextMessages[0]) = false, want true", tc.name)
		}
		if got := ses.ContextMessages[0].ID != ""; got {
			t.Errorf("%s: truncation note must stay ID-less (it never exists on disk)", tc.name)
		}

		var ses2 *Session
		second := recordLoadPasses(t, func() { ses2, err = store.Load(id) })
		if err != nil {
			t.Fatalf("%s: second load: %v", tc.name, err)
		}
		if !passesEqual(second, tc.wantSecond) {
			t.Errorf("%s: second load passes = %v, want %v", tc.name, second, tc.wantSecond)
		}
		// The ID-less message, when present, must now carry an ID on disk.
		var idless *provider.Message
		for i := range ses2.ContextMessages {
			if ses2.ContextMessages[i].Role == "user" && len(ses2.ContextMessages[i].Content) > 0 && ses2.ContextMessages[i].Content[0].Text == fmt.Sprintf("turn %d", tc.idlessAt) {
				m := &ses2.ContextMessages[i]
				idless = m
			}
		}
		if tc.wantBackfilled {
			if idless == nil || idless.ID == "" {
				t.Errorf("%s: ID-less user message was not backfilled: %+v", tc.name, idless)
			}
		} else if idless != nil && idless.ID == "" {
			t.Errorf("%s: ID-bearing message lost its ID: %+v", tc.name, idless)
		}
	}
}

func TestIsTruncationNoteMessage(t *testing.T) {
	msgs := make([]provider.Message, 250)
	for i := range msgs {
		msgs[i] = provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("t%d", i)}}}
	}
	capped := capContextTail(msgs)
	if len(capped) != 201 {
		t.Fatalf("capContextTail produced %d messages, want 201", len(capped))
	}
	quoted := truncationNoteText(5)
	cases := []struct {
		name string
		msg  *provider.Message
		want bool
	}{
		{"nil", nil, false},
		{"capContextTail head", &capped[0], true},
		{"capContextTail body", &capped[1], false},
		{"system note with other text", &provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "[Previous conversation summary] x"}}}, false},
		{"marker quoted inside a longer text", &provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "saw this: " + quoted}}}, false},
		{"marker without the count", &provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: truncationNotePrefix + truncationNoteSuffix}}}, false},
		{"exact marker is recognised regardless of role", &provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: quoted}}}, true},
		{"marker in a non-text block", &provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "tool_result", Output: quoted}}}, false},
	}
	for _, tc := range cases {
		if got := isTruncationNoteMessage(tc.msg); got != tc.want {
			t.Errorf("%s: isTruncationNoteMessage = %v, want %v", tc.name, got, tc.want)
		}
	}
	if truncationNoteText(5) != "[Note: 5 earlier messages were truncated to fit the context window. The conversation starts mid-way. Re-read relevant files if you need earlier context.]" {
		t.Fatalf("truncation note text drifted from the marker capContextTail has always written: %q", truncationNoteText(5))
	}
}

func TestLoadCallerLogNamesExternalCaller(t *testing.T) {
	// The caller line is only useful if GGCODE_DEBUG=session actually emits
	// it: the tag must map to a registered category (an unregistered tag is
	// dropped whenever a filter is active - #6332 review).
	if got := debug.CategoryForTag("session"); got != "session" {
		t.Fatalf(`debug.CategoryForTag("session") = %q, want "session" (registered category)`, got)
	}
	if debug.Enabled("session") {
		t.Fatal("debug.Enabled(session) must be false while logging is off")
	}
	// Frames inside internal/session are skipped; the first outside frame
	// of a load issued from a subtest closure is testing.tRunner.
	var chain string
	t.Run("load", func(t *testing.T) {
		chain = loadCallerChain(3)
	})
	if !strings.HasPrefix(chain, "testing.tRunner testing.go:") {
		t.Fatalf("loadCallerChain = %q, want it to name the first non-session frame testing.tRunner", chain)
	}
	parts := strings.Split(chain, " <- ")
	if len(parts) != 2 || !strings.HasPrefix(parts[1], "runtime.goexit ") {
		t.Fatalf("loadCallerChain = %q, want [testing.tRunner, runtime.goexit]", chain)
	}
	if strings.Contains(chain, "internal/session.") {
		t.Fatalf("loadCallerChain leaked a session-package frame: %q", chain)
	}
}

// ---- from zz_perf_real_test.go ----

func TestRealStoreStartupLoad(t *testing.T) {
	home := util.HomeDir()
	if home == "" {
		t.Fatal("home directory unavailable")
	}
	dir := filepath.Join(home, ".ggcode", "sessions")
	if os.Getenv("GGCODE_REAL_STORE") != "1" {
		t.Skip("set GGCODE_REAL_STORE=1 to run against the real session store")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("no real store at %s: %v", dir, err)
	}
	const resumeID = "20260719-183709-4839c282ad869c5f"
	if _, err := os.Stat(filepath.Join(dir, resumeID+".jsonl")); err != nil {
		t.Skipf("target session file missing: %v", err)
	}

	s, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		start := time.Now()
		if _, err := s.List(); err != nil {
			t.Logf("List err: %v", err)
		}
		t.Logf("List (triggers maintenance) took %v", time.Since(start))
	}()

	time.Sleep(10 * time.Millisecond)

	start := time.Now()
	ses, err := s.Load(resumeID)
	loadDur := time.Since(start)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Logf("Load(%s) took %v msgs=%d", resumeID, loadDur, len(ses.Messages))
	if loadDur > 10*time.Second {
		t.Errorf("REGRESSION: Load blocked %v behind maintenance (>10s)", loadDur)
	}

	select {
	case <-listDone:
	case <-time.After(120 * time.Second):
		t.Fatal("List/maintenance did not finish in 120s")
	}
}
