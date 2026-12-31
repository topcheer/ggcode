// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_branch_fork_test.go ----

func TestComputeBranchCutoff(t *testing.T) {
	msg := func(role, text string) provider.Message {
		return provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
	}
	msgs := []provider.Message{
		msg("user", "u1"),
		msg("assistant", "a1"),
		msg("user", "u2"),
		msg("assistant", "a2"),
		msg("user", "u3"),
		msg("assistant", "a3"),
	}

	t.Run("tail fork keeps everything", func(t *testing.T) {
		got, ok := ComputeBranchCutoff(msgs, 0)
		if !ok || got != len(msgs) {
			t.Fatalf("drop=0: got (%d, %v), want (%d, true)", got, ok, len(msgs))
		}
	})

	t.Run("negative treated as tail fork", func(t *testing.T) {
		got, ok := ComputeBranchCutoff(msgs, -3)
		if !ok || got != len(msgs) {
			t.Fatalf("drop<0: got (%d, %v), want (%d, true)", got, ok, len(msgs))
		}
	})

	t.Run("drop 1 round cuts at last user message", func(t *testing.T) {

		got, ok := ComputeBranchCutoff(msgs, 1)
		if !ok || got != 4 {
			t.Fatalf("drop=1: got (%d, %v), want (4, true)", got, ok)
		}
	})

	t.Run("drop 2 rounds cuts at second user message", func(t *testing.T) {
		got, ok := ComputeBranchCutoff(msgs, 2)
		if !ok || got != 2 {
			t.Fatalf("drop=2: got (%d, %v), want (2, true)", got, ok)
		}
	})

	t.Run("dropping every user turn is rejected", func(t *testing.T) {
		if _, ok := ComputeBranchCutoff(msgs, 3); ok {
			t.Fatal("drop=3 (== user turns): want ok=false")
		}
		if _, ok := ComputeBranchCutoff(msgs, 99); ok {
			t.Fatal("drop=99: want ok=false")
		}
	})

	t.Run("no user turns cannot fork back", func(t *testing.T) {
		sysOnly := []provider.Message{msg("system", "s"), msg("assistant", "a")}
		if _, ok := ComputeBranchCutoff(sysOnly, 1); ok {
			t.Fatal("no user turns + drop=1: want ok=false")
		}

		if got, ok := ComputeBranchCutoff(sysOnly, 0); !ok || got != len(sysOnly) {
			t.Fatalf("no user turns + drop=0: got (%d, %v), want (%d, true)", got, ok, len(sysOnly))
		}
	})

	t.Run("empty list tail fork", func(t *testing.T) {
		if got, ok := ComputeBranchCutoff(nil, 0); !ok || got != 0 {
			t.Fatalf("nil + drop=0: got (%d, %v), want (0, true)", got, ok)
		}
	})
}

// ---- from zz_issue2917_test.go ----

func appendRecorded(ses *Session, ev TunnelEvent) {
	ses.TunnelEventsMu.Lock()
	defer ses.TunnelEventsMu.Unlock()
	ses.TunnelEvents = append(ses.TunnelEvents, ev)
	if len(ses.TunnelEvents) > MaxTunnelEvents {
		pruneIdx := len(ses.TunnelEvents) - MaxTunnelEvents
		ses.TunnelEvents = ses.TunnelEvents[pruneIdx:]
	}
}

func TestIssue2917TunnelEventsConcurrentSnapshot(t *testing.T) {
	ses := &Session{ID: "race-2917"}
	var wg sync.WaitGroup

	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				appendRecorded(ses, TunnelEvent{EventID: "e", Type: "msg"})
			}
		}()
	}

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				evs := ses.SnapshotTunnelEvents()
				if len(evs) > MaxTunnelEvents {
					t.Errorf("snapshot len %d exceeds cap", len(evs))
					return
				}
				for _, ev := range evs {
					if ev.EventID != "e" || ev.Type != "msg" {
						t.Errorf("torn entry: %+v", ev)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if got := len(ses.SnapshotTunnelEvents()); got != 2000 {
		t.Fatalf("expected 2000 events, got %d", got)
	}
}

func TestIssue2917SnapshotNilAndEmptySafe(t *testing.T) {
	var nilSes *Session
	if evs := nilSes.SnapshotTunnelEvents(); evs != nil {
		t.Fatalf("nil session snapshot = %v, want nil", evs)
	}
	s := &Session{ID: "x"}
	if evs := s.SnapshotTunnelEvents(); evs != nil {
		t.Fatalf("empty snapshot = %v, want nil", evs)
	}
	appendRecorded(s, TunnelEvent{EventID: "a"})
	snap := s.SnapshotTunnelEvents()
	if len(snap) != 1 || snap[0].EventID != "a" {
		t.Fatalf("snapshot = %+v, want one event a", snap)
	}

	snap[0].EventID = "mutated"
	if s.SnapshotTunnelEvents()[0].EventID != "a" {
		t.Fatalf("snapshot is not an independent copy")
	}
}

// ---- from zz_issue3086_test.go ----

func TestIssue3086_UsageRebuildVsConcurrentAppend(t *testing.T) {
	s := &Session{Vendor: "v", Endpoint: "e"}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			s.AddUsageHistoryEntry(UsageEntry{
				Vendor:   "v",
				Endpoint: "e",
				Usage:    provider.TokenUsage{InputTokens: 1},
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = s.UsageForEndpoint("v", "e")
		}
	}()
	wg.Wait()

	s.RebuildEndpointStats()
	if got := s.UsageForEndpoint("v", "e"); got.InputTokens != 200 {
		t.Fatalf("aggregated usage = %d, want 200", got.InputTokens)
	}
}

func TestIssue3086_MetricsReadVsConcurrentAppend(t *testing.T) {
	s := &Session{Vendor: "v", Endpoint: "e"}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			s.AppendMetricEvent(metrics.MetricEvent{Vendor: "v", Endpoint: "e", TurnIndex: i})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = s.MetricsForEndpoint("v", "e")
		}
	}()
	wg.Wait()

	s.RebuildEndpointStats()
	if got := len(s.MetricsForEndpoint("v", "e")); got != 200 {
		t.Fatalf("metrics count = %d, want 200", got)
	}
}

func TestIssue3086_RebuildVsConcurrentAppend(t *testing.T) {
	s := &Session{Vendor: "v", Endpoint: "e"}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.AddUsageHistoryEntry(UsageEntry{Vendor: "v", Endpoint: "e", Usage: provider.TokenUsage{OutputTokens: 1}})
			s.AppendMetricEvent(metrics.MetricEvent{Vendor: "v", Endpoint: "e"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.RebuildEndpointStats()
		}
	}()
	wg.Wait()
	s.RebuildEndpointStats()
	if got := s.UsageForEndpoint("v", "e"); got.OutputTokens != 100 {
		t.Fatalf("aggregated output = %d, want 100", got.OutputTokens)
	}
}

func TestIssue3086_GuardedMethodsSemantics(t *testing.T) {
	s := &Session{}
	s.AddUsageHistoryEntry(UsageEntry{Vendor: "v", Endpoint: "e", Usage: provider.TokenUsage{InputTokens: 3}})
	s.AppendMetricEvent(metrics.MetricEvent{Vendor: "v", Endpoint: "e"})
	if len(s.UsageHistory) != 1 || len(s.Metrics) != 1 {
		t.Fatalf("guarded append counts: usage=%d metrics=%d, want 1/1", len(s.UsageHistory), len(s.Metrics))
	}
	if got := s.UsageForEndpoint("v", "e"); got.InputTokens != 3 {
		t.Fatalf("lazy rebuild after guarded append: %v", got)
	}

	var nilS *Session
	nilS.AddUsageHistoryEntry(UsageEntry{})
	nilS.AppendMetricEvent(metrics.MetricEvent{})
}

// ---- from zz_issue4357_test.go ----

func issue4357Store(t *testing.T) (*JSONLStore, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	body := `{"type":"message","role":"assistant","content":[{"type":"text","text":"orphan"}],"ts":"2026-10-22T10:00:00Z"}
`
	if err := os.WriteFile(filepath.Join(dir, "orphan4357.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { time.Sleep(300 * time.Millisecond) })
	return store, dir
}

func TestIssue4357OrphanRemoveFailureNotSwallowedNoInfiniteRescan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod-based unlink injection is not portable to Windows ACLs")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory mode bits; the unlink would succeed")
	}
	store, dir := issue4357Store(t)

	flockPath := store.indexPath() + ".flock"
	if err := os.WriteFile(flockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	idx, err := store.loadIndexFromDisk()
	if err != nil {
		t.Fatal(err)
	}
	changed, err := store.repairIndex(idx, store.fullLoad)
	if err != nil {
		t.Fatalf("repairIndex must not fail on orphan remove failure: %v", err)
	}
	if changed {
		t.Fatal("repairIndex reported changed=true with only a stuck orphan - remove error was swallowed and the rescan loop (#4357) is back")
	}

	if _, err := os.Stat(filepath.Join(dir, "orphan4357.jsonl")); err != nil {
		t.Fatalf("stuck orphan must remain on disk for the next repair pass: %v", err)
	}
	idx2, err := store.loadIndexFromDisk()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range idx2 {
		if e.ID == "orphan4357" {
			t.Fatal("stuck orphan was indexed; it must stay un-indexed for the next repair pass")
		}
	}
}

func TestIssue4357OrphanRemoveSuccessStillRepairs(t *testing.T) {
	store, dir := issue4357Store(t)

	idx, err := store.loadIndexFromDisk()
	if err != nil {
		t.Fatal(err)
	}
	changed, err := store.repairIndex(idx, store.fullLoad)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("successful orphan removal must still report changed=true (repair consumed the orphan)")
	}
	if _, err := os.Stat(filepath.Join(dir, "orphan4357.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("deletable orphan still on disk: %v", err)
	}
}

func TestIssue4357InteractedOrphanKept(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { time.Sleep(300 * time.Millisecond) })

	ses := &Session{ID: "keep4357", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	ses.Messages = []provider.Message{{
		ID:      "keep4357-m1",
		Role:    "user",
		Content: []provider.ContentBlock{{Type: "text", Text: "keep me"}},
	}}
	saveFullForTest(t, store, ses)

	if err := os.WriteFile(store.indexPath(), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := store.loadIndexFromDisk()
	if err != nil {
		t.Fatal(err)
	}
	changed, err := store.repairIndex(idx, store.fullLoad)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("indexing a kept orphan must report changed=true")
	}

	idx2, err := store.loadIndexFromDisk()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range idx2 {
		if e.ID == "keep4357" {
			found = true
		}
	}
	if !found {
		t.Fatal("interacted orphan was not indexed")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep4357.jsonl")); err != nil {
		t.Fatalf("interacted orphan must not be deleted: %v", err)
	}
}

// ---- from zz_issue4591_4536_test.go ----

func writeMixedCpSession(t *testing.T, lines []string) *Session {
	t.Helper()
	dir, _ := os.MkdirTemp("", "ggcode_mixed_cp_*")
	t.Cleanup(func() { os.RemoveAll(dir) })
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := NewSession("zai", "ep", "model")
	ses.Workspace = "/test"
	f, err := os.Create(filepath.Join(dir, ses.ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	all := append([]string{`{"type":"meta","session_id":"` + ses.ID + `","workspace":"/test"}`}, lines...)
	if _, err := f.Write([]byte(strings.Join(all, "\n") + "\n")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func ctxText(s *Session) string {
	var b strings.Builder
	for _, m := range s.ContextMessages {
		for _, c := range m.Content {
			b.WriteString(c.Text)
			b.WriteString("|")
		}
	}
	return b.String()
}

func TestIssue4591_LegacyCheckpointDropsStaleSummaryId(t *testing.T) {
	loaded := writeMixedCpSession(t, []string{
		`{"type":"checkpoint","checkpoint_summary_msg_id":"cp1sum","checkpoint_last_msg_id":"m1","checkpoint_tokens":100}`,
		`{"type":"message","message":{"id":"m1","role":"user","content":[{"type":"text","text":"pre-cp2 msg"}]}}`,
		`{"type":"checkpoint","checkpoint_messages":[{"role":"system","content":[{"type":"text","text":"CP2-SNAPSHOT"}]}],"checkpoint_tokens":200}`,

		`{"type":"message","message":{"id":"cp1sum","role":"system","content":[{"type":"text","text":"STALE-CP1-SUMMARY"}]}}`,
		`{"type":"message","message":{"id":"m2","role":"user","content":[{"type":"text","text":"after cp2"}]}}`,
	})
	got := ctxText(loaded)

	if !strings.HasPrefix(got, "CP2-SNAPSHOT|") {
		t.Fatalf("context must be rebuilt from the latest (legacy cp2) snapshot, got:\n%s", got)
	}
	if !strings.Contains(got, "after cp2") {
		t.Fatalf("post-checkpoint message missing from context:\n%s", got)
	}
}

func TestIssue4536_NewCheckpointDropsStaleLegacySnapshot(t *testing.T) {
	loaded := writeMixedCpSession(t, []string{
		`{"type":"checkpoint","checkpoint_messages":[{"role":"system","content":[{"type":"text","text":"STALE-LEGACY-SNAPSHOT"}]}],"checkpoint_tokens":100}`,
		`{"type":"message","message":{"id":"m1","role":"user","content":[{"type":"text","text":"before new cp"}]}}`,

		`{"type":"checkpoint","checkpoint_summary_msg_id":"lost","checkpoint_last_msg_id":"m1","checkpoint_tokens":200}`,
		`{"type":"message","message":{"id":"m2","role":"user","content":[{"type":"text","text":"after new cp"}]}}`,
	})
	got := ctxText(loaded)
	if strings.Contains(got, "STALE-LEGACY-SNAPSHOT") {
		t.Fatalf("lost new-format summary must not resurrect the stale legacy snapshot:\n%s", got)
	}
	if !strings.Contains(got, "after new cp") {
		t.Fatalf("recent messages must still be visible via the no-checkpoint path:\n%s", got)
	}
}

// ---- from zz_issue4893_test.go ----

func TestIssue4893_ExportMarkdownBypassesWindow(t *testing.T) {
	dir := t.TempDir()
	st, err := NewJSONLStore(filepath.Join(dir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	ses := NewSession("test", "test", "test")
	if err := st.Save(ses); err != nil {
		t.Fatal(err)
	}

	live := provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "LIVE-MESSAGE-4893"}}}
	if err := st.AppendMessageToDisk(ses, live); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-48 * time.Hour)
	oldMsg := provider.Message{ID: "msg_pre_window_4893", Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "PRE-WINDOW-MESSAGE-4893"}}}
	rec := jsonlRecord{Type: "message", SessionID: ses.ID, Message: &oldMsg, Timestamp: old}
	b, _ := json.Marshal(rec)
	f, err := os.OpenFile(st.sessionPath(ses.ID), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	f.Close()

	full, err := st.LoadWithOptions(ses.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Messages) != 2 {
		t.Fatalf("full load must carry both records, got %d", len(full.Messages))
	}

	md, err := st.ExportMarkdown(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "LIVE-MESSAGE-4893") {
		t.Fatal("ExportMarkdown must render the session's messages")
	}
	if !strings.Contains(md, "PRE-WINDOW-MESSAGE-4893") {
		t.Fatal("ExportMarkdown must render the PRE-WINDOW record (full-fidelity load)")
	}
}

// ---- from zz_sa243_hygiene_test.go ----

func TestDeleteRemovesFlockSidecar(t *testing.T) {
	dir := sa146TempDir(t)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := NewSession("wire-test", "http://ep", "gpt-test")
	ses.Title = "del-flock"
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	path := store.sessionPath(ses.ID)
	sidecar := path + ".flock"
	if err := os.WriteFile(sidecar, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := store.Delete(ses.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("session file must be gone, stat err=%v", err)
	}
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("flock sidecar must be removed with the session, stat err=%v", err)
	}
}

func TestDeleteToleratesMissingFlockSidecar(t *testing.T) {
	dir := sa146TempDir(t)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ses := NewSession("wire-test", "http://ep", "gpt-test")
	ses.Title = "del-noflock"
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ses.ID); err != nil {
		t.Fatalf("Delete without pre-existing sidecar must succeed: %v", err)
	}
}

func TestCleanupOlderThanKeepsPinnedAndFresh(t *testing.T) {

	dir := sa146TempDir(t)
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := NewSession("wire-test", "http://ep", "gpt-test")
	old.Title = "old"
	old.UpdatedAt = time.Now().AddDate(0, 0, -120)
	oldPinned := NewSession("wire-test", "http://ep", "gpt-test")
	oldPinned.Title = "old-pinned"
	oldPinned.UpdatedAt = time.Now().AddDate(0, 0, -120)
	oldPinned.Pinned = true
	fresh := NewSession("wire-test", "http://ep", "gpt-test")
	fresh.Title = "fresh"
	userMsg := provider.Message{ID: "sa243-msg-1", Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}}
	old.Messages = []provider.Message{userMsg}
	oldPinned.Messages = []provider.Message{func() provider.Message { m := userMsg; m.ID = "sa243-msg-2"; return m }()}
	fresh.Messages = []provider.Message{func() provider.Message { m := userMsg; m.ID = "sa243-msg-3"; return m }()}

	mkAge := func(s *Session, age time.Duration) {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
		s.UpdatedAt = time.Now().Add(-age)
		if err := store.AppendMetaToDisk(s); err != nil {
			t.Fatal(err)
		}
	}
	mkAge(old, 120*24*time.Hour)
	mkAge(oldPinned, 120*24*time.Hour)
	if err := store.SetPinned(oldPinned, true); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(fresh); err != nil {
		t.Fatal(err)
	}

	removed, err := store.CleanupOlderThan(time.Now().AddDate(0, 0, -90))
	if err != nil {
		t.Fatalf("CleanupOlderThan: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (only the unpinned expired one)", removed)
	}
	for id, want := range map[string]bool{oldPinned.ID: true, fresh.ID: true} {
		if _, err := os.Stat(filepath.Join(dir, id+".jsonl")); err != nil && want {
			t.Fatalf("session %s must survive: %v", id, err)
		}
	}
}
