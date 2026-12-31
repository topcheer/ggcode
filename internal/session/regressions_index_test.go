// index regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package session

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue3088_test.go ----

func TestIssue3088IndexFoldTextOffsetInOriginalTextSpace(t *testing.T) {

	text := "İİİsteam bug report"
	needle := strings.ToLower("STEAM")
	idx := indexFoldText(text, needle)
	if idx < 0 {
		t.Fatalf("expected match, got -1")
	}
	if want := 6; idx != want {
		t.Errorf("idx = %d, want %d (original-text offset)", idx, want)
	}
	if text[idx:idx+len(needle)] != "steam" {
		t.Errorf("offset does not point at the match in original text: %q", text[idx:idx+len(needle)])
	}
}

func TestIssue3088SnippetContainsMatchAfterLengtheningRunes(t *testing.T) {
	text := "prefix İİİ the steam engine broke down and needs attention now"
	needle := strings.ToLower("STEAM")
	snippet := makeSnippet(text, indexFoldText(text, needle), needle)
	if !strings.Contains(snippet, "steam") {
		t.Errorf("snippet does not contain the matched word: %q", snippet)
	}

	for _, r := range snippet {
		if r == 0xFFFD {
			t.Errorf("snippet contains replacement char (mid-rune slice): %q", snippet)
			break
		}
	}
}

func TestIssue3088IndexFoldTextBasics(t *testing.T) {
	cases := []struct {
		text, needle string
		want         int
	}{
		{"hello world", "world", 6},
		{"HELLO World", "world", 6},
		{"HELLO World", "missing", -1},
		{"İstanbul", "istanbul", 0},
		{"", "x", -1},
		{"abc", "", 0},
		{"ünïcode SEARCH here", "search", 10},
	}
	for _, c := range cases {
		needle := strings.ToLower(c.needle)
		if got := indexFoldText(c.text, needle); got != c.want {
			t.Errorf("indexFoldText(%q, %q) = %d, want %d", c.text, needle, got, c.want)
		}
	}
}

// ---- from zz_issue4353_test.go ----

const issue4353Body = `{"type":"message","role":"user","content":"hello","ts":"2026-10-22T10:00:00Z"}
{"type":"message","role":"assistant","content":"world","ts":"2026-10-22T10:00:01Z"}
`

func issue4353Store(t *testing.T) (*JSONLStore, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"a4353", "b4353"} {
		ws := "/ws/one"
		if id == "b4353" {
			ws = "/ws/two"
		}
		ses := &Session{ID: id, Title: "t-" + id, Workspace: ws, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if err := store.Save(ses); err != nil {
			t.Fatal(err)
		}

		if err := store.AppendMessage(ses, provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi " + id}}}); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { time.Sleep(300 * time.Millisecond) })
	return store, dir
}

func TestIssue4353ListRepairsOutsideLock(t *testing.T) {
	store, _ := issue4353Store(t)
	sessions, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("List after wiped index = %d sessions, want 2 (repair must still self-heal)", len(sessions))
	}
}

func TestIssue4353WorkspacePathsRepairOutsideLock(t *testing.T) {
	store, _ := issue4353Store(t)

	ws, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	one, err := store.ListForWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 2 {
		t.Fatalf("ListForWorkspace(cwd) = %d, want 2", len(one))
	}

	latest, err := store.LatestForWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil {
		t.Fatal("LatestForWorkspace(cwd) = nil, want the repaired session")
	}
}

func TestIssue4353StoreLockFreeDuringRepair(t *testing.T) {
	store, _ := issue4353Store(t)

	done := make(chan struct{})
	go func() {
		_, _ = store.List()
		close(done)
	}()

	saveDone := make(chan struct{})
	go func() {
		_ = store.Save(&Session{ID: "c4353", Title: "probe", UpdatedAt: time.Now(), CreatedAt: time.Now()})
		close(saveDone)
	}()

	select {
	case <-saveDone:
	case <-time.After(5 * time.Second):
		t.Fatal("#4353 regression: store lock unavailable during repair-triggering List")
	}
	<-done
}
func seedSessionsFor4353(t *testing.T, store *JSONLStore, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
		ses.Title = "seed"
		ses.Workspace = "/tmp/workspace-4353"
		ses.Messages = []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hello"}}},
		}
		saveFullForTest(t, store, ses)
	}
}

func deleteIndexFor4353(t *testing.T, store *JSONLStore) {
	t.Helper()
	if err := os.Remove(filepath.Join(store.dir, "index.json")); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove index: %v", err)
	}
}

func TestIssue4353ListRepairsEmptyIndex(t *testing.T) {
	dir, _ := os.MkdirTemp("", "ggcode_test_*")
	defer os.RemoveAll(dir)

	store, _ := NewJSONLStore(dir)
	seedSessionsFor4353(t, store, 3)
	deleteIndexFor4353(t, store)

	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("post-repair list count: want 3, got %d", len(list))
	}
}

func TestIssue4353WorkspaceListingsRepairOnMiss(t *testing.T) {
	dir, _ := os.MkdirTemp("", "ggcode_test_*")
	defer os.RemoveAll(dir)

	store, _ := NewJSONLStore(dir)
	seedSessionsFor4353(t, store, 2)
	deleteIndexFor4353(t, store)

	list, err := store.ListForWorkspace("/tmp/workspace-4353")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("workspace list count: want 2, got %d", len(list))
	}
	latest, err := store.LatestForWorkspace("/tmp/workspace-4353")
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.ID == "" {
		t.Fatal("latest for workspace: got nil/empty after repair")
	}
}

func TestIssue4353SaveProgressesDuringListRepair(t *testing.T) {
	dir, _ := os.MkdirTemp("", "ggcode_test_*")
	defer os.RemoveAll(dir)

	store, _ := NewJSONLStore(dir)
	seedSessionsFor4353(t, store, 1)
	deleteIndexFor4353(t, store)

	listDone := make(chan error, 1)
	go func() { _, err := store.List(); listDone <- err }()

	time.Sleep(20 * time.Millisecond)
	saved := make(chan error, 1)
	go func() {
		ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
		ses.Title = "racer"
		ses.Workspace = "/tmp/workspace-4353"
		ses.Messages = []provider.Message{
			{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "r"}}},
		}
		saved <- store.Save(ses)
	}()

	select {
	case err := <-saved:
		if err != nil {
			t.Fatalf("concurrent save failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Save blocked >5s while List repaired -- s.mu still held across repairIndex")
	}
	if err := <-listDone; err != nil {
		t.Fatalf("list failed: %v", err)
	}
}

func TestIssue4353ConcurrentStress(t *testing.T) {
	dir, _ := os.MkdirTemp("", "ggcode_test_*")
	defer os.RemoveAll(dir)

	store, _ := NewJSONLStore(dir)
	seedSessionsFor4353(t, store, 2)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				deleteIndexFor4353(t, store)
				if _, err := store.List(); err != nil {
					t.Errorf("list: %v", err)
					return
				}
			}
		}()
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
				ses.Title = "stress"
				ses.Workspace = "/tmp/workspace-4353"
				ses.Messages = []provider.Message{
					{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "s"}}},
				}
				if err := store.Save(ses); err != nil {
					t.Errorf("save: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

// ---- from zz_issue4769_test.go ----

func TestIssue4769_RemoveFromIndexFailureMarksDirty(t *testing.T) {
	b, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	anchor := regexp.MustCompile(`(?s)func \(s \*JSONLStore\) removeFromIndex.*?\n\}`)
	m := anchor.FindString(src)
	if m == "" {
		t.Fatal("removeFromIndex not found in store.go")
	}
	if strings.Contains(m, "return s.saveIndex(filtered)") {
		t.Fatal("removeFromIndex must check saveIndex's error, not return it bare (bare return skips the dirty flag on failure)")
	}
	if !strings.Contains(m, "saveIndex(filtered); err != nil") {
		t.Fatal("removeFromIndex must capture saveIndex's error")
	}
	if !strings.Contains(m, "setIndexDirty(true)") {
		t.Fatal("removeFromIndex saveIndex failure must setIndexDirty(true) for runMaintenance reconciliation")
	}
}

// ---- from zz_issue590_test.go ----

func drainStoreMaintenance(t *testing.T, store *JSONLStore) {
	t.Helper()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			store.mu.Lock()
			idle := !store.maintenanceRunning
			store.mu.Unlock()
			if idle {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func TestT1_RemoveFromIndex_CorruptGuard(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	store, err := NewJSONLStore(tmpDir)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	drainStoreMaintenance(t, store)

	sessions := make([]*Session, 5)
	for i := 0; i < 5; i++ {
		ses := &Session{
			ID:        generateID(),
			CreatedAt: now(),
			UpdatedAt: now(),
			Title:     "Test Session",
			Workspace: "/test",
			Vendor:    "test",
			Endpoint:  "test",
			Model:     "test",
			Messages: []provider.Message{
				{
					Role: "user",
					Content: []provider.ContentBlock{
						{Type: "text", Text: "test message"},
					},
				},
			},
		}
		sessions[i] = ses
		if err := store.Save(ses); err != nil {
			t.Fatalf("Save session %d: %v", i, err)
		}
		if err := store.AppendMessage(ses, ses.Messages[0]); err != nil {
			t.Fatalf("AppendMessage session %d: %v", i, err)
		}
	}

	list, err := store.List()
	if err != nil {
		t.Fatalf("List before corruption: %v", err)
	}
	if len(list) != 5 {
		t.Fatalf("Expected 5 sessions, got %d", len(list))
	}

	indexPath := store.indexPath()
	if err := os.WriteFile(indexPath, []byte("{invalid json"), 0600); err != nil {
		t.Fatalf("Corrupt index: %v", err)
	}

	targetID := sessions[0].ID
	if err := store.Delete(targetID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	list, err = store.List()
	if err != nil {
		t.Fatalf("List after delete: %v", err)
	}

	if len(list) != 4 {
		t.Errorf("Expected 4 sessions after delete and repair, got %d", len(list))
		for _, ses := range list {
			t.Logf("Session: %s", ses.ID)
		}
	}

	for _, ses := range list {
		if ses.ID == targetID {
			t.Error("Deleted session still in list")
		}
	}
}

func TestT3_AppendRecordLines_LockFailureAborts(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	sessionPath := filepath.Join(tmpDir, "test.jsonl")

	initialMsg := jsonlRecord{
		Type:      "message",
		SessionID: "test",
		Message: &provider.Message{
			Role: "user",
			Content: []provider.ContentBlock{
				{Type: "text", Text: "initial"},
			},
		},
		Timestamp: now(),
	}

	lockPath := sessionPath + ".flock"
	if err := os.WriteFile(lockPath, []byte("test"), 0000); err != nil {
		t.Fatalf("Create lock file: %v", err)
	}
	defer os.Chmod(lockPath, 0600)

	recs := []jsonlRecord{initialMsg}
	err := appendRecordLines(sessionPath, recs)

	if err == nil {
		t.Error("appendRecordLines should fail when lock acquisition fails, but succeeded (data loss risk)")
		t.Log("This is expected to fail after T3 fix is applied")
	}
}

func TestT2_RemoveFromIndex_RetryOnLockFailure(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	store, err := NewJSONLStore(tmpDir)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	drainStoreMaintenance(t, store)

	ses := &Session{
		ID:        generateID(),
		CreatedAt: now(),
		UpdatedAt: now(),
		Title:     "Test Session",
		Workspace: "/test",
		Vendor:    "test",
		Endpoint:  "test",
		Model:     "test",
		Messages: []provider.Message{
			{
				Role: "user",
				Content: []provider.ContentBlock{
					{Type: "text", Text: "test"},
				},
			},
		},
	}
	if err := store.Save(ses); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := store.AppendMessage(ses, ses.Messages[0]); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("Expected 1 session, got %d", len(list))
	}

	lockPath := store.indexPath() + ".flock"
	if err := os.Chmod(lockPath, 0000); err != nil {
		t.Fatalf("Make lock unreadable: %v", err)
	}
	defer os.Chmod(lockPath, 0600)

	err = store.Delete(ses.ID)
	if err != nil {

		t.Logf("Delete failed as expected due to lock: %v", err)
	}

	if err := os.Chmod(lockPath, 0600); err != nil {
		t.Fatalf("Restore lock permissions: %v", err)
	}

	if err := store.Delete(ses.ID); err != nil {
		t.Errorf("Delete after restoring lock: %v", err)
	}

	list, err = store.List()
	if err != nil {
		t.Fatalf("List after delete: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("Expected 0 sessions after delete, got %d", len(list))
	}
}

func now() time.Time {
	return time.Now()
}

// ---- from zz_issue669_test.go ----

func TestIssue669LastTurnIndexFullMaxScan(t *testing.T) {
	if got := LastTurnIndex(nil); got != 0 {
		t.Fatalf("nil session → 0, got %d", got)
	}

	ses := &Session{
		UsageHistory: []UsageEntry{
			{TurnIndex: 1},
			{TurnIndex: 2},
			{TurnIndex: 7},
			{TurnIndex: 3},
		},
	}
	if got := LastTurnIndex(ses); got != 7 {
		t.Fatalf("UsageHistory max = %d, want 7", got)
	}

	ses2 := &Session{
		Metrics: []metrics.MetricEvent{
			{TurnIndex: 2},
			{TurnIndex: 11},
			{TurnIndex: 4},
		},
	}
	if got := LastTurnIndex(ses2); got != 11 {
		t.Fatalf("Metrics max = %d, want 11", got)
	}

	ses3 := &Session{
		UsageHistory: []UsageEntry{{TurnIndex: 5}},
		Metrics:      []metrics.MetricEvent{{TurnIndex: 8}},
	}
	if got := LastTurnIndex(ses3); got != 8 {
		t.Fatalf("cross-source max = %d, want 8", got)
	}

	if got := LastTurnIndex(&Session{}); got != 0 {
		t.Fatalf("empty session → 0, got %d", got)
	}
}

// ---- from zz_r242_delete_order_test.go ----

func TestR242_DeleteIndexFirstNoGhost(t *testing.T) {
	dir, _ := os.MkdirTemp("", "ggcode_r242_*")
	defer os.RemoveAll(dir)

	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := NewSession("zai", "cn-coding-openai", "glm-5-turbo")
	msg := provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "r242 ghost guard"}}}
	if err := store.AppendMessageToDisk(ses, msg); err != nil {
		t.Fatal(err)
	}

	if err := store.Delete(ses.ID); err != nil {
		t.Fatal(err)
	}

	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range list {
		if l.ID == ses.ID {
			t.Fatal("index entry must be gone after Delete")
		}
	}

	if _, err := os.Stat(filepath.Join(dir, ses.ID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("session file must be removed, stat err=%v", err)
	}
}

// ---- from zz_startup_maintenance_test.go ----

func TestPruneInvalidIndexEntriesStreamingSemantics(t *testing.T) {
	dir := t.TempDir()
	s, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	withUser := NewSession("test", "ep", "m")
	withUser.Workspace = dir
	withUser.Messages = []provider.Message{
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "bot"}}},
		{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "real question"}}},
	}
	saveFullForTest(t, s, withUser)
	if err := s.updateIndex(withUser); err != nil {
		t.Fatalf("index withUser: %v", err)
	}

	noUser := NewSession("test", "ep", "m")
	noUser.Workspace = dir
	noUser.Messages = []provider.Message{
		{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "only assistant"}}},
	}
	saveFullForTest(t, s, noUser)
	if err := s.updateIndex(noUser); err != nil {
		t.Fatalf("index noUser: %v", err)
	}

	idx, err := s.loadIndex()
	if err != nil {
		t.Fatalf("loadIndex: %v", err)
	}
	if len(idx) < 2 {
		t.Fatalf("expected >=2 index entries, got %d", len(idx))
	}
	valid, cleaned := s.pruneInvalidIndexEntries(idx)
	if !cleaned {
		t.Fatal("expected cleaned=true for the no-user session")
	}
	ids := map[string]bool{}
	for _, e := range valid {
		ids[e.ID] = true
	}
	if !ids[withUser.ID] {
		t.Fatal("session with user interaction was pruned")
	}
	if ids[noUser.ID] {
		t.Fatal("session without user interaction survived prune")
	}
}
