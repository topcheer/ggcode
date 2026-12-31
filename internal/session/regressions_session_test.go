// session regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/util"
)

// ---- from zz_context_regress_test.go ----

func TestLoadSession_NoCheckpointContextUnwindowed(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_ctxwin_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := "ctx-unwindowed"
	path := filepath.Join(dir, id+".jsonl")

	writeJSONLLine(t, path, jsonlRecord{Type: "meta", SessionID: id, Title: "t", Workspace: dir})

	stale := time.Now().Add(-48 * time.Hour)
	for i := 0; i < 600; i++ {
		writeJSONLLine(t, path, jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      fmt.Sprintf("m-%d", i),
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("body %d", i)}},
			},
			Timestamp: stale.Add(time.Duration(i) * time.Millisecond),
		})
	}

	ses, err := store.Load(id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := MaxContextMessages + 1
	if len(ses.ContextMessages) != want {
		t.Fatalf("ContextMessages = %d, want %d (cap %d + truncation note); render window held %d messages",
			len(ses.ContextMessages), want, MaxContextMessages, len(ses.Messages))
	}
	last := ses.ContextMessages[len(ses.ContextMessages)-1]
	if !strings.Contains(last.Content[0].Text, "body 599") {
		t.Fatalf("context tail = %q, want the true last disk message (body 599)", last.Content[0].Text)
	}

	foundOld := false
	for _, m := range ses.ContextMessages {
		if len(m.Content) > 0 && strings.HasPrefix(m.Content[0].Text, "body 4") {
			foundOld = true
			break
		}
	}
	if !foundOld {
		t.Fatal("context contains no messages from the 4xx range -- unwindowed tail not restored")
	}

	if !strings.Contains(ses.ContextMessages[0].Content[0].Text, "truncated") {
		t.Fatalf("context head = %q, want truncation note", ses.ContextMessages[0].Content[0].Text)
	}
}

func TestLoadSession_SummaryAfterLastMsgID(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_sumord_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := "summary-after-last"
	path := filepath.Join(dir, id+".jsonl")

	writeJSONLLine(t, path, jsonlRecord{Type: "meta", SessionID: id, Title: "t", Workspace: dir})
	now := time.Now()
	msg := func(id_, text string, ts time.Time) jsonlRecord {
		return jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      id_,
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: text}},
			},
			Timestamp: ts,
		}
	}

	writeJSONLLine(t, path, msg("a1", "pre-compaction one", now))
	writeJSONLLine(t, path, msg("e1", "pre-compaction two", now.Add(time.Second)))
	writeJSONLLine(t, path, msg("lm", "last message at compaction time", now.Add(2*time.Second)))
	writeJSONLLine(t, path, msg("e2", "TOCTOU extra during async precompact", now.Add(3*time.Second)))
	writeJSONLLine(t, path, jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:   "sum",
			Role: "system",
			Content: []provider.ContentBlock{{
				Type: "text",
				Text: "[Previous conversation summary] everything before the checkpoint was summarized here.",
			}},
		},
		Timestamp: now.Add(4 * time.Second),
	})
	writeJSONLLine(t, path, msg("post", "post-compaction message", now.Add(5*time.Second)))
	writeJSONLLine(t, path, jsonlRecord{
		Type:                   "checkpoint",
		SessionID:              id,
		CheckpointSummaryMsgID: "sum",
		CheckpointLastMsgID:    "lm",
		CheckpointTokens:       1234,
	})

	ses, err := store.Load(id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	got := make(map[string]bool)
	for _, m := range ses.ContextMessages {
		got[m.ID] = true
	}
	if !got["sum"] {
		t.Fatal("summary message missing from context")
	}
	if !got["e2"] {
		t.Fatal("TOCTOU extra (between last_msg_id and summary) was dropped -- summary-anchored search regression")
	}
	if !got["post"] {
		t.Fatal("post-compaction message missing from context")
	}
	if got["a1"] || got["e1"] {
		t.Fatal("pre-compaction messages leaked into context (they are folded into the summary)")
	}
}

// ---- from zz_issue4200_test.go ----

func issue4200Msg(role, text string) provider.Message {
	return provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func TestIssue4200_TombstoneRemovesOriginalFromLoad(t *testing.T) {
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &Session{ID: "s4200-a", Title: "issue4200"}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("user", "describe this [image-original]")); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("assistant", "vision attempt")); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendUserMessageRemovalToDisk(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("user", "describe this [image omitted: no vision support]")); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("assistant", "text-only answer")); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages {
		if m.Role == "user" && len(m.Content) > 0 && m.Content[0].Text == "describe this [image-original]" {
			t.Fatalf("resume replayed the removed original user turn: %+v", loaded.Messages)
		}
	}
	if len(loaded.Messages) != 3 {
		t.Fatalf("expected 3 surviving messages (assistant + projection user + assistant), got %d: %+v", len(loaded.Messages), loaded.Messages)
	}
	for _, m := range loaded.ContextMessages {
		if m.Role == "user" && len(m.Content) > 0 && m.Content[0].Text == "describe this [image-original]" {
			t.Fatalf("agent context still contains the removed original user turn: %+v", loaded.ContextMessages)
		}
	}
}

func TestIssue4200_TombstonePopsNewestUserOnly(t *testing.T) {
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &Session{ID: "s4200-b", Title: "issue4200"}
	for _, m := range []provider.Message{
		issue4200Msg("user", "earlier question"),
		issue4200Msg("assistant", "earlier answer"),
		issue4200Msg("user", "doomed image turn"),
		issue4200Msg("assistant", "vision error surface"),
	} {
		if err := store.AppendMessageToDisk(ses, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AppendUserMessageRemovalToDisk(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("user", "text-only retry")); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	var userTexts []string
	for _, m := range loaded.Messages {
		if m.Role == "user" {
			userTexts = append(userTexts, m.Content[0].Text)
		}
	}
	if len(userTexts) != 2 || userTexts[0] != "earlier question" || userTexts[1] != "text-only retry" {
		t.Fatalf("tombstone must remove only the newest user turn (doomed image turn), got %v", userTexts)
	}
}

func TestIssue4200_TombstoneNoUserAndDuplicateNoOp(t *testing.T) {
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := &Session{ID: "s4200-c", Title: "issue4200"}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("assistant", "solo answer")); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendUserMessageRemovalToDisk(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, issue4200Msg("user", "only user")); err != nil {
		t.Fatal(err)
	}

	if err := store.AppendUserMessageRemovalToDisk(ses); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Role != "assistant" {
		t.Fatalf("expected only the solo assistant message after no-op tombstones, got %+v", loaded.Messages)
	}
}

func TestIssue4200_AppendRemovalNilSession(t *testing.T) {
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendUserMessageRemovalToDisk(nil); err != nil {
		t.Fatalf("nil session should be a no-op, got %v", err)
	}
}

// ---- from zz_issue4356_test.go ----

func TestIssue4356UsagePersistsWhenMemoryWindowDroppedUserMessages(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := &Session{ID: "s4356", Title: "t", CreatedAt: time.Now().Add(-48 * time.Hour), UpdatedAt: time.Now().Add(-48 * time.Hour)}
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "old"}}}); err != nil {
		t.Fatal(err)
	}

	if err := store.AppendMessageToDisk(ses, provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "recent"}}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s4356.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	for i, ln := range lines {
		if strings.Contains(ln, `"role":"user"`) {
			lines[i] = strings.ReplaceAll(ln,
				`"timestamp":"`+time.Now().Format("2006"), `"timestamp":"2000`)
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	light := &Session{ID: "s4356", Title: "t"}
	if light.HasUserInteraction() {
		t.Fatalf("precondition broken: empty session claims interaction")
	}

	light.UpdatedAt = time.Now()
	if err := store.AppendUsageEntry(light, UsageEntry{Timestamp: time.Now(), Model: "m", Usage: provider.TokenUsage{InputTokens: 1, OutputTokens: 1}}); err != nil {
		t.Fatal(err)
	}
	raw2, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw2), `"usage"`) {
		t.Fatal("#4356 regression: usage entry silently dropped for window-loaded interacted session")
	}
}

func TestIssue4356EnsureMetaDoesNotCreateFileForNeverInteractedSession(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := &Session{ID: "ghost4356", Title: "g"}
	if err := store.EnsureMeta(ses); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ghost4356.jsonl")); !os.IsNotExist(err) {
		t.Fatal("EnsureMeta created a meta/file for a never-interacted session")
	}
}

// ---- from zz_issue4668_test.go ----

func newIssue4668Store(t *testing.T) *JSONLStore {
	t.Helper()
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	return store
}

func newIssue4668EmptySession(t *testing.T, store *JSONLStore, id string) *Session {
	t.Helper()
	ses := NewSession("zai", "default", "glm-5")
	ses.ID = id
	if err := store.Save(ses); err != nil {
		t.Fatalf("save %s: %v", id, err)
	}
	toolResultOnly := `{"type":"message","message":{"id":"m1","role":"user","content":[{"type":"tool_result","tool_use_id":"t1"}]}}` + "\n"
	if err := os.WriteFile(store.sessionPath(id), []byte(toolResultOnly), 0o644); err != nil {
		t.Fatalf("rewrite %s: %v", id, err)
	}
	interacted, err := store.HasUserInteractionOnDisk(id)
	if err != nil || interacted {
		t.Fatalf("fixture %s: interacted=%v err=%v, want empty non-interacted session", id, interacted, err)
	}
	return ses
}

func TestIssue4668PruneKeepsFlockHeldSession(t *testing.T) {
	store := newIssue4668Store(t)
	ses := newIssue4668EmptySession(t, store, "held-4668")

	orig := sessionLockProbe
	sessionLockProbe = func(storeDir, sessionID string) bool {
		return sessionID == "held-4668"
	}
	t.Cleanup(func() { sessionLockProbe = orig })

	idx := []indexEntry{sessionToIndexEntry(ses)}
	valid, cleaned := store.pruneInvalidIndexEntries(idx)

	if _, statErr := os.Stat(store.sessionPath("held-4668")); statErr != nil {
		t.Fatalf("flock-held session unlinked during prune: %v", statErr)
	}
	found := false
	for _, e := range valid {
		if e.ID == "held-4668" {
			found = true
		}
	}
	if !found {
		t.Fatal("flock-held session evicted from index during prune")
	}
	if cleaned {
		t.Fatal("cleaned=true; a kept (locked) session must not count as pruned")
	}
}

func TestIssue4668RepairKeepsFlockHeldOrphan(t *testing.T) {
	store := newIssue4668Store(t)
	newIssue4668EmptySession(t, store, "orphan-held-4668")

	idx, _ := store.loadIndexNoRepair()
	filtered := make([]indexEntry, 0, len(idx))
	for _, e := range idx {
		if e.ID != "orphan-held-4668" {
			filtered = append(filtered, e)
		}
	}
	if err := store.saveIndex(filtered); err != nil {
		t.Fatalf("rewrite index: %v", err)
	}

	orig := sessionLockProbe
	sessionLockProbe = func(storeDir, sessionID string) bool {
		return sessionID == "orphan-held-4668"
	}
	t.Cleanup(func() { sessionLockProbe = orig })

	if _, err := store.RepairIndex(); err != nil {
		t.Fatalf("repairIndex: %v", err)
	}
	if _, statErr := os.Stat(store.sessionPath("orphan-held-4668")); statErr != nil {
		t.Fatalf("flock-held orphan unlinked during repair: %v", statErr)
	}
}

func TestIssue4668MergeDoesNotResurrectDeletedEntry(t *testing.T) {
	store := newIssue4668Store(t)
	ses := newIssue4668EmptySession(t, store, "ghost-4668")

	idx := []indexEntry{sessionToIndexEntry(ses)}
	validIdx := idx

	if err := store.Delete("ghost-4668"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	currentIdx := []indexEntry{}

	merged := store.mergeMaintainedIndex(idx, validIdx, currentIdx)
	for _, e := range merged {
		if e.ID == "ghost-4668" {
			t.Fatal("deleted entry resurrected into merged index (ghost List row)")
		}
	}
}

func TestIssue4668MergeKeepsValidEntryMissingFromReload(t *testing.T) {

	store := newIssue4668Store(t)
	ses := newIssue4668EmptySession(t, store, "alive-4668")

	idx := []indexEntry{sessionToIndexEntry(ses)}
	validIdx := idx
	currentIdx := []indexEntry{}

	merged := store.mergeMaintainedIndex(idx, validIdx, currentIdx)
	found := false
	for _, e := range merged {
		if e.ID == "alive-4668" {
			found = true
		}
	}
	if !found {
		t.Fatal("valid on-disk entry dropped from merged index (over-correction)")
	}
}

// ---- from zz_issue4822_test.go ----

func TestIssue4822_MetaOnlySessionSurvivesPrune(t *testing.T) {
	dir := t.TempDir()
	s, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := &Session{
		ID:        "20260401-000000",
		Title:     "Session 0",
		Workspace: "/ws",
		Vendor:    "test",
		Model:     "m1",
		Messages: []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "msg"}}},
		},
	}
	ses.CreatedAt = time.Now().Add(-time.Hour)
	ses.UpdatedAt = time.Now().Add(-time.Hour)
	if err := s.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendMetaToDisk(ses); err != nil {
		t.Fatal(err)
	}

	idx := []indexEntry{sessionToIndexEntry(ses)}
	s.mu.Lock()
	out, cleaned := s.pruneInvalidIndexEntries(idx)
	s.mu.Unlock()
	if cleaned {
		t.Fatal("prune cleaned a meta-only session (creation window)")
	}
	if len(out) != 1 || out[0].ID != ses.ID {
		t.Fatalf("prune dropped the meta-only entry: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ses.ID+".jsonl")); err != nil {
		t.Fatalf("meta-only session file was deleted by prune: %v", err)
	}

	s.mu.Lock()
	repaired, rerr := s.repairIndex(nil, s.fullLoad)
	s.mu.Unlock()
	if rerr != nil {
		t.Fatal(rerr)
	}
	_ = repaired
	if _, err := os.Stat(filepath.Join(dir, ses.ID+".jsonl")); err != nil {
		t.Fatalf("meta-only session file was deleted by repairIndex: %v", err)
	}
}

func TestIssue4822_BareTouchFileStillPruned(t *testing.T) {
	dir := t.TempDir()
	s, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := &Session{ID: "20260401-000001", Title: "x", Workspace: "/ws"}
	ses.CreatedAt = time.Now()
	ses.UpdatedAt = time.Now()
	if err := s.Save(ses); err != nil {
		t.Fatal(err)
	}
	idx := []indexEntry{sessionToIndexEntry(ses)}
	s.mu.Lock()
	_, cleaned := s.pruneInvalidIndexEntries(idx)
	s.mu.Unlock()
	if cleaned {
		t.Fatal("bare touch-only session inside the creation window must be kept")
	}

	s.mu.Lock()
	s.createdPending[ses.ID] = time.Now().Add(-2 * sessionCreationWindow)
	_, cleaned = s.pruneInvalidIndexEntries(idx)
	s.mu.Unlock()
	if !cleaned {
		t.Fatal("expired bare touch-only session should be pruned")
	}
	if _, err := os.Stat(filepath.Join(dir, ses.ID+".jsonl")); !os.IsNotExist(err) {
		t.Fatal("expired bare touch-only session file should have been removed")
	}
}

// ---- from zz_issue558_test.go ----

func TestQuickExtractTimestamp_IgnoresPseudoTimestampInContent(t *testing.T) {
	real := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	rec := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			ID:   "m1",
			Role: "assistant",
			Content: []provider.ContentBlock{{
				Type:     "tool_use",
				ToolID:   "tu1",
				ToolName: "run_command",
				Input:    json.RawMessage(`{"command":"echo {\"timestamp\":\"2099-01-01T00:00:00Z\"}"}`),
			}},
		},
		Timestamp: real,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(line), "2099-01-01") {
		t.Fatalf("test setup: pseudo-timestamp not serialized into line: %s", line)
	}

	got := quickExtractTimestamp(line)
	if got.IsZero() {
		t.Fatal("quickExtractTimestamp returned zero time (top-level timestamp missed)")
	}
	if !got.Equal(real) {
		t.Fatalf("quickExtractTimestamp = %v, want top-level %v (got hijacked by content pseudo-timestamp?)", got, real)
	}
}

func TestQuickExtractTimestamp_TopLevelFallback(t *testing.T) {
	rec := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: "hello"}},
		},
		Timestamp: time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	got := quickExtractTimestamp(line)
	if got.IsZero() || got.Year() != 2025 {
		t.Fatalf("quickExtractTimestamp = %v, want 2025-03-04 timestamp", got)
	}
}

func TestQuickExtractTimestamp_TextContentPseudo(t *testing.T) {
	real := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	rec := jsonlRecord{
		Type: "message",
		Message: &provider.Message{
			Role: "user",
			Content: []provider.ContentBlock{{
				Type: "text",
				Text: `log line {"timestamp":"2099-12-31T23:59:59Z"} end`,
			}},
		},
		Timestamp: real,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	got := quickExtractTimestamp(line)
	if got.IsZero() || !got.Equal(real) {
		t.Fatalf("quickExtractTimestamp = %v, want %v", got, real)
	}
}

func TestTopLevelStringField_Depth(t *testing.T) {
	line := []byte(`{"type":"message","message":{"content":[{"text":"\"timestamp\":\"2099\""}]},"timestamp":"2026-07-01T12:00:00Z"}`)
	start, end := topLevelStringField(line, "timestamp")
	if start < 0 {
		t.Fatal("no top-level match found")
	}
	if got := string(line[start:end]); got != "2026-07-01T12:00:00Z" {
		t.Fatalf("matched wrong occurrence: %q", got)
	}
	if s, e := topLevelStringField([]byte(`{"a":[{"timestamp":"x"}]}`), "timestamp"); s != -1 || e != -1 {
		t.Fatalf("nested match should be skipped, got (%d,%d)", s, e)
	}

	if s, _ := topLevelStringField([]byte(`{"msg":{"text":"timestamp"},"other":"v"}`), "timestamp"); s != -1 {
		t.Fatal("string-value occurrence must not match")
	}

	if s, _ := topLevelStringField([]byte(`{"a":"b"}`), "timestamp"); s != -1 {
		t.Fatal("absent field must return -1")
	}
}

func TestExtractSessionID_WindowsDottedDir(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{

		{`C:\Users\zhan.ju\.ggcode\sessions\20260801-abcdef.jsonl`, `20260801-abcdef`},

		{`20260801-abcdef.jsonl`, `20260801-abcdef`},

		{`C:\sessions\my.session.v2.jsonl`, `my.session.v2`},

		{"/home/u/.ggcode/sessions/20260801-abcdef.jsonl", "20260801-abcdef"},
		{"/home/zhan.ju/sessions/20260801-abcdef.jsonl", "20260801-abcdef"},

		{"/sessions/plainid", "plainid"},
	}
	for _, c := range cases {
		if got := extractSessionID(c.path); got != c.want {
			t.Errorf("extractSessionID(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func writeJSONLLine(t *testing.T, path string, rec jsonlRecord) {
	t.Helper()
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		t.Fatal(err)
	}
}

func summaryMessageForMigration() provider.Message {
	return provider.Message{
		Role: "system",
		Content: []provider.ContentBlock{{
			Type: "text",
			Text: "[Previous conversation summary]\nEarlier messages were compacted.",
		}},
	}
}

func TestLoadSession_RecomputesCutoffAfterMigration(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_558a_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := "mig-cutoff-558"
	path := filepath.Join(dir, id+".jsonl")

	writeJSONLLine(t, path, jsonlRecord{Type: "meta", SessionID: id, Title: "legacy", Workspace: dir})

	stale := time.Now().Add(-48 * time.Hour)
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

	snapshot := make([]provider.Message, 0, 2)
	snapshot = append(snapshot, summaryMessageForMigration())
	snapshot = append(snapshot, provider.Message{
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: "stale 549"}},
	})
	writeJSONLLine(t, path, jsonlRecord{
		Type:               "checkpoint",
		SessionID:          id,
		CheckpointMessages: snapshot,
	})

	now := time.Now()
	for i := 0; i < 30; i++ {
		writeJSONLLine(t, path, jsonlRecord{
			Type: "message",
			Message: &provider.Message{
				ID:      fmt.Sprintf("recent-%d", i),
				Role:    "user",
				Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("recent %d", i)}},
			},
			Timestamp: now.Add(time.Duration(i) * time.Second),
		})
	}

	ses, err := store.Load(id)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}

	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"checkpoint_summary_msg_id"`) {
		t.Fatal("test setup: migrateMessageIDs did not rewrite the file — scenario invalid")
	}

	staleCount := 0
	for _, m := range ses.Messages {
		for _, b := range m.Content {
			if strings.HasPrefix(b.Text, "stale ") {
				staleCount++
			}
		}
	}
	if staleCount > 0 {
		t.Fatalf("#558 A: %d stale (48h-old) messages leaked into the rendering window after migration; expected 0", staleCount)
	}

	ses2, err := store.Load(id)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if len(ses2.Messages) != len(ses.Messages) {
		t.Fatalf("first (migrating) load returned %d messages, fresh load returns %d — stale offset leak (#558 A)", len(ses.Messages), len(ses2.Messages))
	}
}

func TestRewriteVsAppend_NoLostUpdateAcrossProcesses(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_558d_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	path := filepath.Join(dir, "race.jsonl")
	seed := []string{`{"type":"meta","session_id":"race"}`, `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"seed"}]}}`}
	f, _ := os.Create(path)
	for _, l := range seed {
		f.WriteString(l + "\n")
	}
	f.Close()

	const appends = 40
	var wg sync.WaitGroup
	start := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < appends; i++ {
			rec := jsonlRecord{
				Type: "message",
				Message: &provider.Message{
					ID:      fmt.Sprintf("app-%d", i),
					Role:    "assistant",
					Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("append %d", i)}},
				},
				Timestamp: time.Now(),
			}
			if err := appendRecordLines(path, []jsonlRecord{rec}); err != nil {
				t.Errorf("append %d: %v", i, err)
				return
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		unlock, lockErr := lockSessionFile(path)
		if lockErr != nil {
			t.Errorf("rewriter lock: %v", lockErr)
			return
		}
		var lines []string
		sf, err := os.Open(path)
		if err == nil {
			sc := bufio.NewScanner(sf)
			for sc.Scan() {
				if strings.TrimSpace(sc.Text()) != "" {
					lines = append(lines, sc.Text())
				}
			}
			sf.Close()
		}
		tmp := path + ".rw.tmp"
		df, err := os.Create(tmp)
		if err != nil {
			unlock()
			t.Errorf("rewriter create tmp: %v", err)
			return
		}
		for _, l := range lines {
			df.WriteString(l + "\n")
		}
		df.Sync()
		df.Close()
		os.Rename(tmp, path)
		unlock()
	}()

	close(start)
	wg.Wait()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < appends; i++ {
		want := fmt.Sprintf(`"app-%d"`, i)
		if !strings.Contains(string(data), want) {
			t.Fatalf("#558 D: appended message %q lost during concurrent rename rewrite", want)
		}
	}

	if !strings.Contains(string(data), `"seed"`) {
		t.Fatal("#558 D: seed record lost during rewrite")
	}
}

func TestLockSessionFile_SerializesExclusive(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_558lock_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.jsonl")

	unlock1, err := lockSessionFile(path)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}

	acquired := make(chan struct{})
	go func() {
		unlock2, err2 := lockSessionFile(path)
		if err2 != nil {
			t.Errorf("second lock: %v", err2)
			return
		}
		unlock2()
		close(acquired)
	}()

	select {
	case <-acquired:

		t.Error("second exclusive lock acquired while first still held")
	case <-time.After(150 * time.Millisecond):

	}
	unlock1()

	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Error("second lock never acquired after release — deadlock")
	}
}

func TestUpdateIndex_MsgCountDoesNotRegress(t *testing.T) {
	dir, err := os.MkdirTemp("", "ggcode_558f_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := "msgcount-558"

	full := &Session{ID: id, Title: "t", Workspace: dir, UpdatedAt: time.Now()}
	for i := 0; i < 580; i++ {
		full.Messages = append(full.Messages, provider.Message{
			ID:      fmt.Sprintf("m%d", i),
			Role:    "user",
			Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("m%d", i)}},
		})
	}
	store.mu.Lock()
	if err := store.updateIndex(full); err != nil {
		store.mu.Unlock()
		t.Fatalf("updateIndex (full): %v", err)
	}
	store.mu.Unlock()

	windowed := &Session{ID: id, Title: "t", Workspace: dir, UpdatedAt: time.Now()}
	windowed.Messages = full.Messages[len(full.Messages)-1:]
	store.mu.Lock()
	err = store.updateIndex(windowed)
	store.mu.Unlock()
	if err != nil {
		t.Fatalf("updateIndex (windowed): %v", err)
	}

	idx, err := store.loadIndex()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range idx {
		if e.ID != id {
			continue
		}
		if e.MsgCount < 580 {
			t.Fatalf("#558 F: index MsgCount regressed to %d after windowed update; want >= 580 (disk truth)", e.MsgCount)
		}
		return
	}
	t.Fatalf("session %s missing from index", id)
}

// ---- from zz_issue5698_test.go ----

// #5698: durable keyed session instructions — storage-layer pins.

func newTestStore5698(t *testing.T) *JSONLStore {
	t.Helper()
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	return store
}

func textMessage5698(role, text string) provider.Message {
	return provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func TestIssue5698InstructionRecordRoundTrip(t *testing.T) {
	store := newTestStore5698(t)
	user := InstructionActor{Kind: InstructionActorUser, Source: "test"}
	base := time.Now().UTC().Add(-time.Minute)

	events := []InstructionEvent{
		{Key: "style", Value: "run tests first", Actor: user, At: base},
		{Key: "style", Value: "run tests and lint first", Actor: user, At: base.Add(time.Second)}, // replace
		{Key: "docs", Value: "update CHANGELOG", Actor: user, At: base.Add(2 * time.Second)},
		{Key: "docs", Removed: true, Actor: user, At: base.Add(3 * time.Second)}, // removal
	}
	for _, ev := range events {
		if err := store.AppendInstructionEvent("sess-5698", ev); err != nil {
			t.Fatalf("AppendInstructionEvent: %v", err)
		}
	}

	ses, err := store.Load("sess-5698")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(ses.KeyedInstructions) != 1 {
		t.Fatalf("want 1 live entry (replace + removal folded), got %d: %v", len(ses.KeyedInstructions), ses.KeyedInstructions)
	}
	got := ses.KeyedInstructions["style"]
	if got.Value != "run tests and lint first" {
		t.Errorf("replace semantics: last record must win, got %q", got.Value)
	}
	if got.Actor.Kind != InstructionActorUser || got.Actor.Source != "test" {
		t.Errorf("actor provenance not folded: %+v", got.Actor)
	}
	if got.UpdatedAt.Before(base) {
		t.Errorf("updated_at not folded: %v", got.UpdatedAt)
	}
	if _, still := ses.KeyedInstructions["docs"]; still {
		t.Errorf("removed key must not survive the fold")
	}
}

func TestIssue5698SurvivesRevertAndCheckpointCompaction(t *testing.T) {
	store := newTestStore5698(t)
	user := InstructionActor{Kind: InstructionActorUser, Source: "test"}
	ses := &Session{ID: "sess-5698c"}

	if err := store.AppendMessage(ses, textMessage5698("user", "hello")); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if err := store.AppendInstructionEvent("sess-5698c", InstructionEvent{Key: "style", Value: "always cite issue numbers", Actor: user, At: time.Now().UTC()}); err != nil {
		t.Fatalf("AppendInstructionEvent: %v", err)
	}
	if err := store.AppendMessage(ses, textMessage5698("user", "second turn")); err != nil {
		t.Fatalf("AppendMessage 2: %v", err)
	}
	// Revert: drop the last user message (message_remove record path).
	if err := store.AppendUserMessageRemovalToDisk(ses); err != nil {
		t.Fatalf("AppendUserMessageRemovalToDisk: %v", err)
	}
	// Compaction: append a checkpoint record the way compaction does — the
	// instruction fold must be unaffected by the checkpoint replay path.
	if err := appendRecordLine(store.sessionPath("sess-5698c"), jsonlRecord{
		Type:                   "checkpoint",
		SessionID:              "sess-5698c",
		CheckpointSummaryMsgID: "sum-1",
		CheckpointLastMsgID:    "msg-1",
		CheckpointTokens:       10,
	}); err != nil {
		t.Fatalf("append checkpoint record: %v", err)
	}

	loaded, err := store.Load("sess-5698c")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entry, ok := loaded.KeyedInstructions["style"]
	if !ok || entry.Value != "always cite issue numbers" {
		t.Fatalf("keyed instruction must survive revert + checkpoint compaction, got %+v (ok=%v)", entry, ok)
	}
}

func TestIssue5698ForwardCompatOldBinaryRewriteSafe(t *testing.T) {
	store := newTestStore5698(t)

	// Newer binary writes an instruction record that also carries unknown
	// extra fields from a future schema revision.
	path := store.sessionPath("sess-5698f")
	raw := "{\"type\":\"instruction\",\"session_id\":\"sess-5698f\",\"instruction\":{\"key\":\"style\",\"value\":\"v1\",\"actor\":{\"kind\":\"user\"},\"at\":\"2026-11-16T00:00:00Z\",\"future_field\":{\"nested\":[1,2,3]}},\"another_unknown\":true}"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := f.WriteString(raw + "\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	f.Close()

	// Old-binary behavior: the line decodes cleanly (unknown fields ignored).
	var rec jsonlRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatalf("old binary must tolerate unknown fields, got: %v", err)
	}
	if rec.Instruction == nil || rec.Instruction.Key != "style" {
		t.Fatalf("instruction payload must decode for current binaries: %+v", rec.Instruction)
	}

	// Old binary keeps appending its own records; nothing rewrites lines.
	ses := &Session{ID: "sess-5698f"}
	if err := store.AppendMessage(ses, textMessage5698("user", "old binary turn")); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data), "future_field") {
		t.Errorf("append-only store must preserve unknown fields on old-binary rewrites; line lost")
	}

	loaded, err := store.Load("sess-5698f")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if entry, ok := loaded.KeyedInstructions["style"]; !ok || entry.Value != "v1" {
		t.Fatalf("instruction must survive old-binary traffic alongside it, got %+v (ok=%v)", entry, ok)
	}
}

func TestIssue5698ActorKindGatePins(t *testing.T) {
	allowed := map[InstructionActorKind]bool{
		InstructionActorUser:        true,
		InstructionActorParentAgent: true,
	}
	denied := []InstructionActorKind{
		InstructionActorSubagentOutput,
		InstructionActorMCPResult,
		InstructionActorToolResult,
		InstructionActorModel,
	}
	for k, want := range allowed {
		if got := k.AllowedToWriteInstructions(); got != want {
			t.Errorf("%s: allowed=%v, want %v", k, got, want)
		}
	}
	for _, k := range denied {
		if k.AllowedToWriteInstructions() {
			t.Errorf("%s must be denied by the write gate (persistent-injection-channel risk)", k)
		}
	}
}

func TestIssue5698InvalidSessionIDRejected(t *testing.T) {
	store := newTestStore5698(t)
	err := store.AppendInstructionEvent("../escape", InstructionEvent{Key: "k", Value: "v"})
	if err == nil {
		t.Fatalf("invalid session id must be rejected")
	}
}

// ---- from zz_issue656_test.go ----

func TestLoadSession_OverlongLineNotFatal(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
	ses.Title = "Blob Session"
	ses.Workspace = "/tmp/ws-656"
	ses.Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "before the blob"}}},
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "after the blob"}}},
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
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("unexpected seed file layout: %d lines", len(lines))
	}
	blob := `{"type":"message","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` +
		strings.Repeat("A", 11*1024*1024) + `"}}]}}`
	spliced := strings.Join(append([]string{lines[0], blob}, lines[1:]...), "\n") + "\n"
	if err := os.WriteFile(path, []byte(spliced), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatalf("Load must survive an over-long line instead of hard-failing (#656): %v", err)
	}
	var sawBefore, sawAfter bool
	for _, m := range loaded.Messages {
		for _, b := range m.Content {
			if strings.Contains(b.Text, "before the blob") {
				sawBefore = true
			}
			if strings.Contains(b.Text, "after the blob") {
				sawAfter = true
			}
		}
	}
	if !sawBefore || !sawAfter {
		t.Fatalf("messages around the poison line must both load, got before=%v after=%v", sawBefore, sawAfter)
	}
}

func TestLoadSession_OverlongTornTailLineNotFatal(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
	ses.Title = "Torn Blob"
	ses.Workspace = "/tmp/ws-656b"
	ses.Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "survivor"}}},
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

	if _, err := f.WriteString(`{"type":"message","junk":"` + strings.Repeat("B", 11*1024*1024)); err != nil {
		t.Fatal(err)
	}
	f.Close()

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatalf("Load must survive a torn over-long tail line (#656): %v", err)
	}
	if len(loaded.Messages) == 0 {
		t.Fatal("messages before the torn tail must still load")
	}
}

func TestReadLineLimitedCounted(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	big := strings.Repeat("x", 50)
	if err := os.WriteFile(p, []byte("one\n"+big+"\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	br := bufio.NewReader(f)
	l1, c1, e1 := readLineLimitedCounted(br, 10)
	if e1 != nil || strings.TrimSpace(string(l1)) != "one" || c1 != 4 {
		t.Fatalf("line1: %q consumed=%d err=%v", l1, c1, e1)
	}
	l2, c2, e2 := readLineLimitedCounted(br, 10)
	if e2 != errLineTooLong || len(l2) != 0 || c2 != 51 {
		t.Fatalf("oversized line must yield errLineTooLong with discarded=51, got %q consumed=%d err=%v", l2, c2, e2)
	}
	l3, c3, e3 := readLineLimitedCounted(br, 10)
	if e3 != nil || strings.TrimSpace(string(l3)) != "three" || c3 != 6 {
		t.Fatalf("line3 after skip: %q consumed=%d err=%v", l3, c3, e3)
	}

	l4, c4, _ := readLineLimitedCounted(br, 10)
	if len(l4) != 0 || c4 != 0 {
		t.Fatalf("post-EOF read must be empty, got %q consumed=%d", l4, c4)
	}
}

// ---- from zz_issue662_test.go ----

type errReader struct {
	lines []string
	pos   int
	done  bool
	err   error
}

func (r *errReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.lines) {
		r.done = true
		return 0, r.err
	}
	line := r.lines[r.pos] + "\n"
	r.pos++
	n := copy(p, line)
	return n, nil
}

func TestIssue662_ReadLineLimitedCountedPropagatesRealIOError(t *testing.T) {
	br := bufio.NewReader(&errReader{
		lines: []string{`{"type":"meta"}`, `{"type":"message"}`},
		err:   syscall.EIO,
	})
	l1, _, e1 := readLineLimitedCounted(br, 10*1024*1024)
	if e1 != nil || !strings.Contains(string(l1), "meta") {
		t.Fatalf("line1 must read cleanly, got %q err=%v", l1, e1)
	}
	l2, _, e2 := readLineLimitedCounted(br, 10*1024*1024)
	if e2 != nil || !strings.Contains(string(l2), "message") {
		t.Fatalf("line2 must read cleanly, got %q err=%v", l2, e2)
	}
	_, _, e3 := readLineLimitedCounted(br, 10*1024*1024)
	if e3 == nil {
		t.Fatal("a real I/O error (EIO) must be propagated, not swallowed (#662)")
	}
	if !errors.Is(e3, syscall.EIO) {
		t.Fatalf("expected the underlying EIO, got %v", e3)
	}
	if errors.Is(e3, io.EOF) {
		t.Fatal("EIO must never be classified as io.EOF (#662)")
	}
}

func TestIssue662_LoadSessionReturnsErrorOnRealIOError(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
	ses.Title = "EIO Session"
	ses.Workspace = "/tmp/ws-662"
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, ses.ID+".jsonl")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.loadSession(ses.ID, store.fullLoad)
	if err == nil {
		t.Fatalf("loadSession must return an error on a real I/O error instead of silently returning a truncated session (#662), got %v msgs", len(loaded.Messages))
	}
	if loaded != nil {
		t.Fatalf("no session may be returned alongside the I/O error (#662), got %d msgs", len(loaded.Messages))
	}
	if !strings.Contains(err.Error(), "I/O error") {
		t.Fatalf("the error must identify itself as an I/O read failure (#662), got: %v", err)
	}
}

func TestIssue662_LoadSessionCleanEOFStillSucceeds(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
	ses.Title = "Clean EOF"
	ses.Workspace = "/tmp/ws-662b"
	ses.Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "clean tail"}}},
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
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytesTrimLastNewline(data), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatalf("clean EOF (torn tail without newline) must still load successfully (#656 preserved by #662): %v", err)
	}
	if len(loaded.Messages) == 0 {
		t.Fatal("messages before the torn tail must still load (#656 preserved by #662)")
	}
}

func bytesTrimLastNewline(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		return b[:len(b)-1]
	}
	return b
}

func TestIssue662_WrappedEOFClassification(t *testing.T) {
	wrappedEOF := fmt.Errorf("read: %w", io.EOF)
	if !errors.Is(wrappedEOF, io.EOF) {
		t.Fatal("wrapped io.EOF must classify as EOF")
	}
	wrappedEIO := fmt.Errorf("read: %w", syscall.EIO)
	if errors.Is(wrappedEIO, io.EOF) {
		t.Fatal("wrapped EIO must NOT classify as EOF (#662)")
	}
	if errors.Is(syscall.ENOSPC, io.EOF) || errors.Is(syscall.EDQUOT, io.EOF) {
		t.Fatal("storage I/O errors must never classify as EOF (#662)")
	}
}

// ---- from zz_issue709_test.go ----

func TestTryAcquireSessionLock_BasicAcquireRelease(t *testing.T) {
	dir := t.TempDir()
	l, err := TryAcquireSessionLock(dir, "issue709")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if !l.Acquired() {
		t.Fatal("lock not acquired on a free file")
	}

	l2, err := TryAcquireSessionLock(dir, "issue709")
	if err != nil {
		t.Fatalf("second acquire attempt: %v", err)
	}
	if l2.Acquired() {
		t.Fatal("second acquire must fail while the first holder keeps the lock")
	}

	l.Release()
	l3, err := TryAcquireSessionLock(dir, "issue709")
	if err != nil {
		t.Fatalf("reacquire after release: %v", err)
	}
	if !l3.Acquired() {
		t.Fatal("lock must be acquirable after Release")
	}
	l3.Release()
}

func TestPruneInvalidIndexEntries_KeepsLoadErroredEntries(t *testing.T) {
	dir := t.TempDir()
	s, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	idx := []indexEntry{
		{ID: "load-error-session", Title: "t", CreatedAt: time.Now(), UpdatedAt: time.Now(), MsgCount: 5},
	}

	got, cleaned := s.pruneInvalidIndexEntries(idx)
	if cleaned {
		t.Fatal("load-errored entry must not trigger the cleaned flag (no file deletion expected)")
	}
	if len(got) != 1 || got[0].ID != "load-error-session" {
		t.Fatalf("load-errored entry must be retained in the index, got %+v", got)
	}
}

func TestFindMessageCutoff_ZeroTimestampTreatedConservatively(t *testing.T) {
	now := time.Now()
	var lines []byte
	for i := 0; i < 510; i++ {
		ts := now.Add(-1 * time.Hour)
		if i == 250 {

			lines = append(lines, []byte(fmt.Sprintf(`{"type":"message","message":{"role":"user","content":"m%d"}}`+"\n", i))...)
			continue
		}
		lines = append(lines, []byte(fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"user","content":"m%d"}}`+"\n", ts.Format(time.RFC3339Nano), i))...)
	}

	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, lines, 0600); err != nil {
		t.Fatal(err)
	}

	cutoff, total, _ := findMessageCutoff(path)
	if total != 510 {
		t.Fatalf("total = %d, want 510", total)
	}

	if cutoff != 0 {
		t.Fatalf("cutoff = %d, want 0: zero-timestamp record mid-file pushed the cutoff past newer messages", cutoff)
	}
}

// ---- from zz_live_audit_test.go ----

func TestLiveSessionContextAudit(t *testing.T) {
	if os.Getenv("GGCODE_LIVE_SESSION_AUDIT") != "1" {
		t.Skip("set GGCODE_LIVE_SESSION_AUDIT=1 to audit real session files")
	}
	srcDir := os.Getenv("GGCODE_SESSION_DIR")
	if srcDir == "" {
		home := util.HomeDir()
		if home == "" {
			t.Fatal("home directory unavailable")
		}
		srcDir = filepath.Join(home, ".ggcode", "sessions")
	}
	days := 7
	if d := os.Getenv("GGCODE_AUDIT_DAYS"); d != "" {
		fmt.Sscanf(d, "%d", &days)
	}

	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().AddDate(0, 0, -days)

	audited := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			continue
		}
		src := filepath.Join(srcDir, e.Name())
		if info.Size() > 60*1024*1024 {
			t.Logf("%s: SKIP (>60MB, %d MB)", e.Name(), info.Size()>>20)
			continue
		}
		audited++
		auditSessionFile(t, src)
	}
	t.Logf("audited %d session files (window=%dd, dir=%s)", audited, days, srcDir)
}

func auditSessionFile(t *testing.T, src string) {
	name := filepath.Base(src)
	id := strings.TrimSuffix(name, ".jsonl")

	f, err := os.Open(src)
	if err != nil {
		t.Logf("%s: OPEN ERR %v", name, err)
		return
	}
	var (
		diskMsgs     int
		diskMsgBytes int64
		checkpoints  []jsonlRecord
		msgLineIdx   = map[string]int{}
		emptyIDMsgs  int
		dupIDMsgs    int
		lineIdx      int
		lastMsgID    string
	)
	dec := func(line string) *jsonlRecord {
		var rec jsonlRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil
		}
		return &rec
	}

	buf, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		t.Logf("%s: READ ERR %v", name, err)
		return
	}
	for _, line := range strings.Split(string(buf), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rec := dec(line)
		if rec == nil {
			continue
		}
		switch rec.Type {
		case "message":
			diskMsgs++
			diskMsgBytes += int64(len(line))
			if rec.Message != nil {
				if rec.Message.ID == "" {
					emptyIDMsgs++
				} else {
					if _, dup := msgLineIdx[rec.Message.ID]; dup {
						dupIDMsgs++
					}
					msgLineIdx[rec.Message.ID] = lineIdx
					lastMsgID = rec.Message.ID
				}
			}
		case "checkpoint":
			checkpoints = append(checkpoints, *rec)
		}
		lineIdx++
	}

	tmp := t.TempDir()
	dst := filepath.Join(tmp, name)
	if err := copyFileForAudit(src, dst); err != nil {
		t.Logf("%s: COPY ERR %v", name, err)
		return
	}
	store, err := NewJSONLStore(tmp)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	ses, err := store.Load(id)
	if err != nil {
		t.Logf("%s: LOAD ERR %v", name, err)
		return
	}

	var ctxBytes int64
	var firstRole, firstSnippet string
	for i, m := range ses.ContextMessages {
		for _, b := range m.Content {
			if b.Type == "text" {
				ctxBytes += int64(len(b.Text))
			}
		}
		if i == 0 {
			firstRole = m.Role
			firstSnippet = firstTextSnippet(m, 100)
		}
	}

	path := "no-checkpoint"
	var cpInfo string
	if n := len(checkpoints); n > 0 {
		cp := checkpoints[n-1]
		cpInfo = fmt.Sprintf("cp#%d summary_msg_id=%q last_msg_id=%q tokens=%d",
			n, cp.CheckpointSummaryMsgID, cp.CheckpointLastMsgID, cp.CheckpointTokens)

		if cp.CheckpointSummaryMsgID == "" && len(cp.CheckpointMessages) > 0 {
			t.Errorf("%s: BUG last checkpoint is legacy-format — restore would use migration-era path", name)
		}
		if cp.CheckpointSummaryMsgID != "" {
			sumIdx, sumFound := msgLineIdx[cp.CheckpointSummaryMsgID]
			lastIdx, lastFound := msgLineIdx[cp.CheckpointLastMsgID]
			switch {
			case !sumFound:
				path = "SUMMARY-NOT-FOUND(fallback:MaxContextMessages)"
			case cp.CheckpointLastMsgID == "":
				path = "no-last_msg_id(post-summary)"
			case !lastFound:
				path = "LAST_MSG_NOT_FOUND(post-summary fallback)"
			case sumIdx < lastIdx:
				path = fmt.Sprintf("normal(summary@%d < last@%d, msgs after)", sumIdx, lastIdx)
			default:

				path = fmt.Sprintf("SUMMARY-AFTER-LAST(summary@%d > last@%d)→full-list search required", sumIdx, lastIdx)
			}
		} else if len(cp.CheckpointMessages) > 0 {
			path = "legacy-checkpoint"
		}
	}

	shrink := ""
	if diskMsgs > 50 && len(ses.ContextMessages) < 8 {
		shrink = " ⚠ SHRINKAGE (few-K symptom)"
	}
	t.Logf("%s: disk_msgs=%d disk_msg_bytes=%d last_disk_msg=%q ctx_msgs=%d ctx_text_bytes=%d cp=(%s) path=%s empty_id=%d dup_id=%d first=(%s|%s)%s",
		name, diskMsgs, diskMsgBytes, lastMsgID, len(ses.ContextMessages), ctxBytes, cpInfo, path, emptyIDMsgs, dupIDMsgs, firstRole, firstSnippet, shrink)
}

func firstTextSnippet(m provider.Message, n int) string {
	for _, b := range m.Content {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			s := strings.ReplaceAll(b.Text, "\n", " ")
			if len(s) > n {
				return s[:n]
			}
			return s
		}
	}
	return ""
}

func copyFileForAudit(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
